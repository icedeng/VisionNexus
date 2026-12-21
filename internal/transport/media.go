package transport

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/g711"
)

type packet struct {
	sim                     string
	channel, pt, kind, part byte
	seq                     uint16
	payload                 []byte
}

func readPacket(r io.Reader) (packet, error) {
	var h [30]byte
	if _, err := io.ReadFull(r, h[:16]); err != nil {
		return packet{}, err
	}
	if string(h[:4]) != "01cd" || h[4]>>6 != 2 || h[14] == 0 {
		return packet{}, invalid
	}
	sim, err := bcd(h[8:14])
	if err != nil {
		return packet{}, err
	}
	p := packet{sim: sim, channel: h[14], pt: h[5] & 127, kind: h[15] >> 4, part: h[15] & 15, seq: be.Uint16(h[6:])}
	n := 30
	if p.kind == 3 {
		n = 26
	} else if p.kind > 3 {
		return packet{}, invalid
	}
	if p.part > 3 {
		return packet{}, invalid
	}
	if _, err = io.ReadFull(r, h[16:n]); err != nil {
		return packet{}, err
	}
	length := int(be.Uint16(h[n-2:]))
	if length < 1 || length > 2048 {
		return packet{}, invalid
	}
	p.payload = make([]byte, length)
	_, err = io.ReadFull(r, p.payload)
	return p, err
}

type preview struct {
	session *session
	channel byte
	seq     uint16
	started bool
	audio   bool
	ctx     context.Context
	cancel  context.CancelFunc
	frames  chan frame
}
type frame struct {
	kind byte
	data []byte
}

func mediaKey(ip, sim string, ch byte) string {
	return fmt.Sprintf("%s/%s/%d", ip, sim[len(sim)-12:], ch)
}
func (s *Service) reject(v *session, seq, id uint16) {
	if id != 0x9101 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.previews {
		if p.session == v && p.seq == seq {
			p.cancel()
		}
	}
}

// 按终端来源、号码和通道绑定 TCP 媒体连接。只接受处于点播窗口内的上行流。
func (s *Service) receive(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
	r := bufio.NewReader(c)
	pkt, err := readPacket(r)
	if err != nil {
		return
	}
	ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	key := mediaKey(ip, pkt.sim, pkt.channel)
	s.mu.Lock()
	p := s.previews[key]
	if p == nil || p.started || p.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	p.started = true
	s.mu.Unlock()
	defer p.cancel()
	stop := context.AfterFunc(p.ctx, func() { c.Close() })
	defer stop()
	var pipe io.WriteCloser
	var cmd *exec.Cmd
	var codec byte
	var joined []byte
	var seq uint16
	var fragmentPT byte
	defer func() {
		if pipe != nil {
			pipe.Close()
			_ = cmd.Wait()
		}
	}()
	for {
		if mediaKey(ip, pkt.sim, pkt.channel) != key {
			return
		}
		if pkt.kind == 3 {
			if p.audio && pkt.part == 0 {
				var samples []byte
				switch pkt.pt {
				case 6:
					var a g711.Alaw
					a.Unmarshal(pkt.payload)
					samples = a
				case 7:
					var u g711.Mulaw
					u.Unmarshal(pkt.payload)
					samples = u
				}
				if samples != nil {
					select {
					case p.frames <- frame{2, samples}:
					case <-p.ctx.Done():
						return
					}
				}
			}
		} else {
			if pkt.pt != 98 && pkt.pt != 99 {
				return
			}
			if pipe == nil {
				codec = pkt.pt
				cmd, pipe, err = p.decoder(codec)
				if err != nil {
					return
				}
			}
			if pkt.pt != codec {
				return
			}
			// TCP 仍可能收到终端丢包后的半帧，不将跨帧或缺片数据交给解码器。
			switch pkt.part {
			case 0:
				joined = nil
				_, err = pipe.Write(pkt.payload)
			case 1:
				joined = pkt.payload
				fragmentPT = pkt.pt
			case 2, 3:
				if len(joined) == 0 || seq+1 != pkt.seq || fragmentPT != pkt.pt || len(joined)+len(pkt.payload) > 4<<20 {
					return
				}
				joined = append(joined, pkt.payload...)
				if pkt.part == 2 {
					_, err = pipe.Write(joined)
					joined = nil
				}
			}
			if err != nil {
				return
			}
		}
		seq = pkt.seq
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		pkt, err = readPacket(r)
		if err != nil {
			return
		}
	}
}

func (p *preview) decoder(pt byte) (*exec.Cmd, io.WriteCloser, error) {
	codec := "h264"
	if pt == 99 {
		codec = "hevc"
	}
	cmd := exec.CommandContext(p.ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-threads", "2", "-probesize", "32768", "-analyzeduration", "100000", "-f", codec, "-i", "pipe:0", "-vf", "fps=10,scale=w='min(iw,1280)':h=-2", "-threads", "2", "-q:v", "5", "-c:v", "mjpeg", "-f", "image2pipe", "pipe:1")
	// 让 os/exec 在 Wait 前排空输出，避免切换码流后仍向上一位观看者写入。
	cmd.Stdout = &jpegWriter{p: p}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		return nil, nil, err
	}
	return cmd, in, nil
}

type jpegWriter struct {
	p   *preview
	buf []byte
}

func (w *jpegWriter) Write(data []byte) (int, error) {
	start := max(0, len(w.buf)-1)
	w.buf = append(w.buf, data...)
	for {
		n := bytes.Index(w.buf[start:], []byte{0xff, 0xd9})
		if n < 0 {
			if len(w.buf) > 4<<20 {
				return 0, invalid
			}
			return len(data), nil
		}
		end := start + n + 2
		select {
		case w.p.frames <- frame{1, w.buf[:end]}:
		case <-w.p.ctx.Done():
			return 0, w.p.ctx.Err()
		}
		w.buf = w.buf[end:]
		start = 0
	}
}

func (s *Service) Preview(ctx context.Context, id string, ch, stream int, audio bool, emit func(byte, []byte) error) error {
	if len(s.listeners) != 2 {
		return errors.New("未启用 JT/T 1078 媒体端口")
	}
	if stream < 0 || stream > 1 || ch < 1 || ch > 64 {
		return errors.New("无效的通道或码流")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	s.mu.Lock()
	v := s.sessions[id]
	if v == nil {
		s.mu.Unlock()
		return errors.New("终端离线")
	}
	key := mediaKey(v.ip, id, byte(ch))
	for _, other := range s.sessions {
		if other != v && mediaKey(other.ip, other.sim, byte(ch)) == key {
			s.mu.Unlock()
			return errors.New("相同来源存在相同的 12 位媒体号码，无法区分终端")
		}
	}
	if len(s.previews) >= 4 || s.previews[key] != nil {
		s.mu.Unlock()
		return errors.New("通道正在预览或已达到并发上限")
	}
	var row Terminal
	if s.db.WithContext(ctx).Where("sim = ?", id).Take(&row).Error != nil || ch > row.Channels {
		s.mu.Unlock()
		return errors.New("通道未建档")
	}
	p := &preview{session: v, channel: byte(ch), ctx: ctx, cancel: cancel, audio: audio, frames: make(chan frame, 16)}
	ip := s.cfg.MediaIP
	req := append([]byte{byte(len(ip))}, ip...)
	req = be.AppendUint16(req, uint16(s.cfg.MediaPort))
	kind := byte(1)
	if audio {
		kind = 0
	}
	req = append(req, 0, 0, byte(ch), kind, byte(stream))
	s.previews[key] = p
	var err error
	p.seq, err = v.send(0x9101, req)
	s.mu.Unlock()
	defer func() {
		cancel()
		_, _ = v.send(0x9102, []byte{byte(ch), 0, 0, 0})
		s.mu.Lock()
		delete(s.previews, key)
		s.mu.Unlock()
	}()
	if err != nil {
		return errors.New("点播指令发送失败")
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return errors.New("终端拒绝点播、已断开或预览到期")
		case <-timer.C:
			return errors.New("未收到可解码的视频，请检查媒体地址、通道及编码")
		case f := <-p.frames:
			if f.kind == 1 {
				timer.Reset(15 * time.Second)
			}
			if err = emit(f.kind, f.data); err != nil {
				return err
			}
		}
	}
}
