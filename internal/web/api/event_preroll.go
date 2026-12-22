package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
)

// 预录只保留内存中的近期视频帧，按平台接收时刻采样，不信任摄像机时钟。
const (
	preFPS    = 6
	preBytes  = 24 << 20
	preMaxGap = 750 * time.Millisecond
)

type preFrame struct {
	at   time.Time
	jpeg []byte
}

type preStream struct {
	did, node string
	cancel    context.CancelFunc
	done      chan struct{}
	mu        sync.Mutex
	frames    []preFrame
	bytes     int
}

func (s *preStream) appendFrame(frame preFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 断流后仅保留恢复段，避免在报警录像中拼接两个不连续的现场。
	if n := len(s.frames); n > 0 && frame.at.Sub(s.frames[n-1].at) > preMaxGap {
		s.frames, s.bytes = nil, 0
	}
	s.frames = append(s.frames, frame)
	s.bytes += cap(frame.jpeg)
	for s.bytes > preBytes || frame.at.Sub(s.frames[0].at) > 22*time.Second || len(s.frames) > 22*preFPS+2 {
		s.bytes -= cap(s.frames[0].jpeg)
		s.frames[0] = preFrame{}
		s.frames = s.frames[1:]
	}
}

func (s *preStream) frame(at time.Time) []byte {
	select {
	case <-s.done:
		return nil
	default:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := sort.Search(len(s.frames), func(i int) bool { return s.frames[i].at.After(at) })
	if i == 0 || at.Sub(s.frames[i-1].at) > preMaxGap {
		return nil
	}
	return s.frames[i-1].jpeg
}

type preBuffer struct {
	uc      *Usecase
	limit   int
	mu      sync.RWMutex
	streams map[string]*preStream
}

func (b *preBuffer) status(did string, seconds int) (int, int) {
	ready := 0
	now := time.Now()
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, s := range b.streams {
		if seconds > 0 && s.did == did && s.frame(now.Add(-time.Duration(seconds)*time.Second)) != nil && s.frame(now) != nil {
			ready++
		}
	}
	return ready, b.limit
}

func (b *preBuffer) candidates(ctx context.Context) ([]ipc.Channel, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var rows []ipc.Channel
	err := b.uc.DB.WithContext(ctx).Table("channels AS ch").
		Joins("JOIN event_policies AS p ON p.did = ch.did").
		Joins("JOIN devices AS d ON d.id = ch.did").
		Where("p.record = ? AND p.pre_seconds BETWEEN 5 AND 15 AND ch.is_online = ? AND d.type IN ? AND ch.type IN ?", true, true, []string{ipc.TypeGB28181, ""}, []string{ipc.TypeGB28181, ""}).
		Select("ch.id,ch.did,ch.config").Order("ch.id").Limit(b.limit).Find(&rows).Error
	return rows, err
}

func (b *preBuffer) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		// 使用已通过设备策略授权且在线的国标通道。查询失败时停止预录，避免沿用已撤回的授权。
		rows, err := b.candidates(ctx)
		eligible := make(map[string]ipc.Channel)
		if err == nil {
			for _, ch := range rows {
				eligible[ch.ID] = ch
			}
		} else if ctx.Err() == nil {
			slog.WarnContext(ctx, "加载报警预录配置失败，暂停预录")
		}
		b.mu.Lock()
		for id, s := range b.streams {
			select {
			case <-s.done:
				delete(b.streams, id)
				continue
			default:
			}
			ch, ok := eligible[id]
			if !ok || s.did != ch.DID || s.node != channelMediaServerID(&ch) {
				s.cancel()
			}
		}
		for _, ch := range rows {
			if b.streams[ch.ID] != nil || len(b.streams) >= b.limit || err != nil {
				continue
			}
			streamCtx, cancel := context.WithCancel(ctx)
			s := &preStream{did: ch.DID, node: channelMediaServerID(&ch), cancel: cancel, done: make(chan struct{})}
			b.streams[ch.ID] = s
			workers.Go(func() {
				defer close(s.done)
				defer cancel()
				if err := b.capture(streamCtx, ch.ID, s); err != nil && streamCtx.Err() == nil {
					slog.WarnContext(ctx, "报警预录中断，将重新连接", "channel", ch.ID)
				}
			})
		}
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (b *preBuffer) capture(ctx context.Context, cid string, s *preStream) error {
	a := b.uc.GB28181API
	ch, err := a.ipc.GetChannel(ctx, cid)
	if err != nil || ch.DID != s.did || !ch.IsOnline || !ch.IsGB28181() || s.node != channelMediaServerID(ch) {
		return fmt.Errorf("通道不可用")
	}
	source, err := a.evidenceSource(ctx, ch)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-rtsp_transport", "tcp", "-timeout", "10000000", "-threads", "1", "-i", source, "-map", "0:v:0", "-an", "-vf", "fps="+strconv.Itoa(preFPS)+",scale=w='min(960,iw)':h=-2", "-threads", "1", "-q:v", "6", "-f", "mpjpeg", "-flush_packets", "1", "pipe:1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		stdout.Close()
		return err
	}
	// 不采集 FFmpeg 诊断内容，防止媒体地址出现在业务日志中。
	err = s.readFrames(stdout)
	cancel()
	_ = cmd.Wait()
	return err
}

func (s *preStream) readFrames(r io.Reader) error {
	reader := multipart.NewReader(r, "ffmpeg")
	for {
		part, err := reader.NextPart()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(part, (1<<20)+1))
		if err != nil || len(data) < 4 || len(data) > 1<<20 || data[0] != 0xff || data[1] != 0xd8 || data[len(data)-2] != 0xff || data[len(data)-1] != 0xd9 {
			return fmt.Errorf("预录帧无效")
		}
		s.appendFrame(preFrame{time.Now(), data})
	}
}

func (b *preBuffer) available(ch *ipc.Channel, at time.Time, pre int) *preStream {
	if b == nil || pre < 5 || pre > 15 || at.IsZero() || at.After(time.Now()) {
		return nil
	}
	b.mu.RLock()
	s := b.streams[ch.ID]
	b.mu.RUnlock()
	if s == nil || s.did != ch.DID || s.node != channelMediaServerID(ch) || s.frame(time.Now()) == nil || s.frame(at.Add(-time.Duration(pre)*time.Second)) == nil {
		return nil
	}
	return s
}

// 从相同通道的同一连接取样，缺帧超过容忍窗口即失败，不用断线后的画面补齐。
func (s *preStream) export(ctx context.Context, anchor time.Time, pre, post int, part string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-threads", "1", "-f", "image2pipe", "-framerate", strconv.Itoa(preFPS), "-c:v", "mjpeg", "-i", "pipe:0", "-an", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-crf", "25", "-threads", "1", "-movflags", "+faststart", "-fs", "67108864", part)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			stdin.Close()
			cancel()
			_ = cmd.Wait()
		}
	}()
	for i := -pre * preFPS; i < post*preFPS; i++ {
		at := anchor.Add(time.Duration(i) * time.Second / preFPS)
		if delay := time.Until(at); delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.done:
				return io.ErrUnexpectedEOF
			case <-time.After(delay):
			}
		}
		frame := s.frame(at)
		if frame == nil {
			return io.ErrUnexpectedEOF
		}
		if _, err = stdin.Write(frame); err != nil {
			return err
		}
	}
	if err = stdin.Close(); err != nil {
		return err
	}
	return cmd.Wait()
}
