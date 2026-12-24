package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/g711"
	"github.com/google/uuid"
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
	live     *LiveStream
	session  *session
	channel  byte
	seq      uint16
	started  bool
	audio    bool
	ctx      context.Context
	cancel   context.CancelFunc
	frames   chan frame
	command  uint16
	udp      chan packet
	peerPort int
	talk     chan voicePeer
}

// 部标媒体直接进入本服务，仅展示已收到媒体包的实时视频，不含回放和对讲。
type LiveStream struct {
	SessionID string `json:"session_id"`
	SIM       string `json:"sim"`
	Name      string `json:"name"`
	Channel   int    `json:"channel"`
	Recording bool   `json:"recording"`
	Transport string `json:"transport"`
}

func (p *preview) streaming() bool {
	return p.live != nil && (p.started || p.peerPort != 0) && p.ctx.Err() == nil
}

func (s *Service) LiveStreams() []LiveStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]LiveStream, 0, len(s.previews))
	for _, p := range s.previews {
		if p.streaming() {
			items = append(items, *p.live)
		}
	}
	return items
}

// 仅取消列表中对应的会话，沿用 PlayMedia 的停流指令和录像收尾流程。
func (s *Service) StopLiveStream(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.previews {
		if p.streaming() && p.live.SessionID == sessionID {
			p.cancel()
			return true
		}
	}
	return false
}

type frame struct {
	kind byte
	data []byte
}

func mediaKey(ip, sim string, ch byte) string {
	return fmt.Sprintf("%s/%s/%d", ip, sim[len(sim)-12:], ch)
}
func (s *Service) reject(v *session, seq, id uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == 0x9205 && v.catalog != nil && seq == v.catalog.seq {
		s.endCatalogLocked(v)
	}
	for _, p := range s.previews {
		if p.session == v && p.seq == seq && p.command == id {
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
	if p == nil || p.udp != nil || p.started || p.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	p.started = true
	s.mu.Unlock()
	defer p.cancel()
	stop := context.AfterFunc(p.ctx, func() { c.Close() })
	defer stop()
	if p.talk != nil {
		if pkt.kind != 3 || (pkt.pt != 6 && pkt.pt != 7) {
			return
		}
		p.talk <- voicePeer{c, pkt.pt}
	}
	p.decode(pkt, func() (packet, error) {
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		next, err := readPacket(r)
		if err == nil && mediaKey(ip, next.sim, next.channel) != key {
			return packet{}, invalid
		}
		return next, err
	})
}

func (p *preview) decode(pkt packet, read func() (packet, error)) {
	var err error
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
			if p.talk != nil || (pkt.pt != 98 && pkt.pt != 99) {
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
					if p.udp == nil {
						return
					}
					// UDP 丢包后丢弃整帧，等待下一帧，避免拼接破损数据。
					joined = nil
					break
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
		pkt, err = read()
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
	return s.PlayMedia(ctx, id, MediaOptions{MediaRange: MediaRange{Channel: ch}, Stream: stream, Audio: audio}, nil, emit)
}

var ErrMediaEnded = errors.New("终端拒绝点播、已断开或预览到期")

type MediaOptions struct {
	MediaRange
	Record  bool `json:"record"`
	Stream  int  `json:"stream"`
	Audio   bool `json:"audio"`
	UDP     bool `json:"udp"`
	Storage int  `json:"storage"`
}

func (s *Service) PlayMedia(ctx context.Context, id string, in MediaOptions, mic <-chan []byte, emit func(byte, []byte) error) error {
	ch, stream, audio := in.Channel, in.Stream, in.Audio
	if len(s.listeners) != 2 {
		return errors.New("未启用 JT/T 1078 媒体端口")
	}
	if stream < 0 || stream > 1 || ch < 1 || ch > 64 {
		return errors.New("无效的通道或码流")
	}
	command, stopCommand := uint16(0x9101), uint16(0x9102)
	kind := byte(1)
	if audio {
		kind = 0
	}
	limit := 30 * time.Minute
	var times []byte
	if in.Start != 0 || in.End != 0 {
		var err error
		if times, err = in.MediaRange.times(limit); err != nil {
			return err
		}
		if in.Storage < 0 || in.Storage > 2 {
			return errors.New("无效的存储器类型")
		}
		command, stopCommand = 0x9201, 0x9202
		if !audio {
			kind = 2
		}
	} else if mic != nil {
		kind = 2
		audio = true
		limit = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	unlink := context.AfterFunc(s.ctx, cancel)
	defer unlink()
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
	p.command = command
	if command == 0x9101 && mic == nil {
		p.live = &LiveStream{SessionID: uuid.NewString(), SIM: id, Name: row.Name, Channel: ch, Recording: in.Record, Transport: "TCP"}
		if in.UDP {
			p.live.Transport = "UDP"
		}
	}
	ip := s.cfg.MediaIP
	req := append([]byte{byte(len(ip))}, ip...)
	tcp, udp := uint16(s.cfg.MediaPort), uint16(0)
	var workers sync.WaitGroup
	if ctx.Err() != nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		return ErrMediaEnded
	}
	if in.UDP {
		if mic != nil || s.openUDPLocked() != nil {
			s.mu.Unlock()
			return errors.New("UDP 媒体端口不可用")
		}
		tcp, udp = 0, tcp
		p.udp = make(chan packet, 256)
		workers.Go(p.decodeUDP)
	}
	if mic != nil {
		p.talk = make(chan voicePeer, 1)
		workers.Go(func() { p.speak(mic) })
	}
	req = be.AppendUint16(req, tcp)
	req = be.AppendUint16(req, udp)
	if command == 0x9201 {
		// 历史码流 1 主、2 子，正常回放模式与正常速率。
		req = append(req, byte(ch), kind, byte(stream+1), byte(in.Storage), 0, 0)
		req = append(req, times...)
	} else {
		req = append(req, byte(ch), kind, byte(stream))
	}
	s.previews[key] = p
	var err error
	p.seq, err = v.send(command, req)
	s.mu.Unlock()
	defer func() {
		cancel()
		stopBody := []byte{byte(ch), 0, 0, 0}
		if mic != nil {
			stopBody[1] = 4
		}
		if stopCommand == 0x9202 {
			stopBody = []byte{byte(ch), 2, 0, 0, 0, 0, 0, 0, 0}
		}
		_, _ = v.send(stopCommand, stopBody)
		s.mu.Lock()
		delete(s.previews, key)
		if p.udp != nil {
			s.releaseUDPLocked()
		}
		s.mu.Unlock()
		workers.Wait()
	}()
	if err != nil {
		return errors.New("点播指令发送失败")
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ErrMediaEnded
		case <-timer.C:
			return errors.New("未收到可解码的视频，请检查媒体地址、通道及编码")
		case f := <-p.frames:
			if f.kind == 1 || mic != nil {
				timer.Reset(15 * time.Second)
			}
			if err = emit(f.kind, f.data); err != nil {
				return err
			}
		}
	}
}

func (s *Service) openUDPLocked() error {
	if s.udp != nil {
		return nil
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: s.cfg.MediaPort})
	if err != nil {
		return err
	}
	s.udp = c
	s.wg.Go(func() {
		stop := context.AfterFunc(s.ctx, func() { c.Close() })
		defer stop()
		var buf [2080]byte
		for {
			n, peer, err := c.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			r := bytes.NewReader(buf[:n])
			pkt, err := readPacket(r)
			if err != nil || r.Len() != 0 {
				continue
			}
			key := mediaKey(peer.IP.String(), pkt.sim, pkt.channel)
			s.mu.Lock()
			p := s.previews[key]
			if c == s.udp && p != nil && p.udp != nil && (p.peerPort == 0 || p.peerPort == peer.Port) {
				p.peerPort = peer.Port
				select {
				case p.udp <- pkt:
				default:
				}
			}
			s.mu.Unlock()
		}
	})
	return nil
}
func (s *Service) releaseUDPLocked() {
	for _, p := range s.previews {
		if p.udp != nil {
			return
		}
	}
	if s.udp != nil {
		s.udp.Close()
		s.udp = nil
	}
}
func (p *preview) decodeUDP() {
	defer p.cancel()
	read := func() (packet, error) {
		select {
		case pkt := <-p.udp:
			return pkt, nil
		case <-p.ctx.Done():
			return packet{}, p.ctx.Err()
		}
	}
	first, err := read()
	if err == nil {
		p.decode(first, read)
	}
}

type voicePeer struct {
	conn net.Conn
	pt   byte
}

// 对讲沿用终端主动建立的媒体连接，回传与上行相同的 G.711 编码。
func (p *preview) speak(mic <-chan []byte) {
	defer p.cancel()
	var peer voicePeer
	select {
	case peer = <-p.talk:
	case <-p.ctx.Done():
		return
	}
	sim := p.session.sim
	number, _ := hex.DecodeString(sim[len(sim)-12:])
	var seq uint16
	for {
		select {
		case <-p.ctx.Done():
			return
		case pcm, ok := <-mic:
			if !ok || len(pcm) != 320 {
				return
			}
			var encoded []byte
			if peer.pt == 6 {
				encoded, _ = g711.Alaw(pcm).Marshal()
			} else {
				encoded, _ = g711.Mulaw(pcm).Marshal()
			}
			data := be.AppendUint16([]byte{'0', '1', 'c', 'd', 0x81, peer.pt | 0x80}, seq)
			seq++
			data = append(data, number...)
			data = append(data, p.channel, 0x30)
			data = be.AppendUint64(data, uint64(time.Now().UnixMilli()))
			data = be.AppendUint16(data, uint16(len(encoded)))
			_ = peer.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if _, err := peer.conn.Write(append(data, encoded...)); err != nil {
				return
			}
		}
	}
}
