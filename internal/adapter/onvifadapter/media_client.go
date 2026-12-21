package onvifadapter

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"os/exec"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/headers"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/g711"
	"github.com/pion/rtp"
)

// 协议协商、认证和播放在进程内完成，不向浏览器或 FFmpeg 命令行传递设备口令。
func describeRTSP(ctx context.Context, raw string, back bool) (*gortsplib.Client, *description.Session, error) {
	u, err := base.ParseURL(raw)
	if err != nil {
		return nil, nil, errors.New("无效媒体地址")
	}
	tcp := gortsplib.ProtocolTCP
	client := &gortsplib.Client{Scheme: u.Scheme, Host: u.Host, Protocol: &tcp, RequestBackChannels: back, ReadTimeout: 8 * time.Second, WriteTimeout: 5 * time.Second}
	client.DialContext = func(dial context.Context, network, addr string) (net.Conn, error) {
		if addr != u.Host {
			return nil, errors.New("拒绝跨设备重定向")
		}
		d := net.Dialer{Timeout: 5 * time.Second}
		return d.DialContext(dial, network, addr)
	}
	if !back {
		client.OnRequest = func(r *base.Request) {
			if r.Method == base.Play || r.Method == base.Setup {
				r.Header["Require"] = base.HeaderValue{"onvif-replay"}
			}
		}
	}
	if err = client.Start(); err != nil {
		return nil, nil, errors.New("RTSP 初始化失败")
	}
	stop := context.AfterFunc(ctx, client.Close)
	defer stop()
	desc, _, err := client.Describe(u)
	if err != nil {
		client.Close()
		return nil, nil, errors.New("RTSP 服务未接受会话，请检查设备认证及能力")
	}
	return client, desc, nil
}

// Talk 以 20ms 帧推送 8kHz 单声道网络字节序 PCM16，按设备 SDP 选择 PCMA 或 PCMU。
func (a *Adapter) Talk(ctx context.Context, id, token string, pcm io.Reader) error {
	c, f, err := a.session(ctx, id)
	if err != nil {
		return err
	}
	for _, p := range f.Profiles {
		if p.Token == token && token != "" {
			return c.talk(ctx, token, pcm)
		}
	}
	return errors.New("无效的设备码流")
}
func (c *soapCamera) talk(ctx context.Context, token string, pcm io.Reader) error {
	uri, err := c.stream(ctx, token)
	if err != nil {
		return err
	}
	raw, err := c.mediaURL(uri)
	if err != nil {
		return err
	}
	client, desc, err := describeRTSP(ctx, raw, true)
	if err != nil {
		return err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, client.Close)
	defer stop()
	for _, m := range desc.Medias {
		if !m.IsBackChannel {
			continue
		}
		for _, codec := range m.Formats {
			g, ok := codec.(*format.G711)
			if !ok || g.SampleRate != 8000 || g.ChannelCount != 1 {
				continue
			}
			enc, err := g.CreateEncoder()
			if err != nil {
				return err
			}
			if _, err = client.Setup(desc.BaseURL, m, 0, 0); err != nil {
				return errors.New("设备拒绝对讲 SETUP")
			}
			if _, err = client.Play(nil); err != nil {
				return errors.New("设备拒绝对讲 PLAY")
			}
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			buf := make([]byte, 320)
			stamp := rand.Uint32()
			for {
				_, err = io.ReadFull(pcm, buf)
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				var samples []byte
				if g.MULaw {
					samples, err = g711.Mulaw(buf).Marshal()
				} else {
					samples, err = g711.Alaw(buf).Marshal()
				}
				if err != nil {
					return err
				}
				packets, err := enc.Encode(samples)
				if err != nil {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-tick.C:
				}
				for _, packet := range packets {
					packet.Timestamp += stamp
					if err = client.WritePacketRTP(m, packet); err != nil {
						return errors.New("对讲写入失败")
					}
				}
				stamp += 160
			}
		}
	}
	return errors.New("设备未提供 8 kHz G.711 音频反向通道")
}

func (a *Adapter) Replay(ctx context.Context, id, token string, start, end time.Time, out io.Writer) error {
	if start.IsZero() || !end.After(start) || end.Sub(start) > 30*time.Minute {
		return errors.New("回放时段须为 0 至 30 分钟")
	}
	ctx, cancel := context.WithTimeout(ctx, end.Sub(start)+20*time.Second)
	defer cancel()
	c, _, err := a.session(ctx, id)
	if err != nil {
		return err
	}
	uri, err := c.replayURL(ctx, token)
	if err != nil {
		return err
	}
	return replayVideo(ctx, uri, start.UTC(), end.UTC(), out)
}
func replayVideo(ctx context.Context, uri string, start, end time.Time, out io.Writer) error {
	client, desc, err := describeRTSP(ctx, uri, false)
	if err != nil {
		return err
	}
	defer client.Close()
	stop := context.AfterFunc(ctx, client.Close)
	defer stop()
	var avc *format.H264
	var hevc *format.H265
	var media *description.Media
	var codec format.Format
	var decode func(*rtp.Packet) ([][]byte, error)
	var init [][]byte
	kind := "h264"
	if media = desc.FindFormat(&avc); media != nil {
		d, err := avc.CreateDecoder()
		if err != nil {
			return err
		}
		codec, decode, init = avc, d.Decode, [][]byte{avc.SPS, avc.PPS}
	} else if media = desc.FindFormat(&hevc); media != nil {
		d, err := hevc.CreateDecoder()
		if err != nil {
			return err
		}
		kind = "hevc"
		codec, decode, init = hevc, d.Decode, [][]byte{hevc.VPS, hevc.SPS, hevc.PPS}
	} else {
		return errors.New("回放仅支持 H.264 或 H.265")
	}
	if _, err = client.Setup(desc.BaseURL, media, 0, 0); err != nil {
		return errors.New("录像 SETUP 失败")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-hide_banner", "-loglevel", "error", "-use_wallclock_as_timestamps", "1", "-f", kind, "-i", "pipe:0", "-an", "-c:v", "copy", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
	cmd.Stdout = out
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		_ = pipe.Close()
		return err
	}
	done := make(chan struct{})
	var writeErr error
	client.OnPacketRTP(media, codec, func(pkt *rtp.Packet) {
		if writeErr != nil {
			return
		}
		au, e := decode(pkt)
		if e != nil {
			return
		}
		if len(init) > 0 {
			au = append(init, au...)
			init = nil
		}
		for _, n := range au {
			if len(n) == 0 {
				continue
			}
			if _, writeErr = pipe.Write([]byte{0, 0, 0, 1}); writeErr == nil {
				_, writeErr = pipe.Write(n)
			}
			if writeErr != nil {
				close(done)
				return
			}
		}
	})
	_, playErr := client.Play(&headers.Range{Value: &headers.RangeUTC{Start: start, End: &end}})
	if playErr == nil {
		ended := make(chan struct{})
		go func() { client.Wait(); close(ended) }()
		select {
		case <-ended:
		case <-done:
		case <-ctx.Done():
		case <-time.After(end.Sub(start) + time.Second):
		}
	}
	client.Close()
	pipe.Close()
	err = cmd.Wait()
	if playErr != nil {
		return errors.New("设备拒绝指定时段回放")
	}
	if err != nil {
		return errors.New("录像转封装失败")
	}
	return ctx.Err()
}
