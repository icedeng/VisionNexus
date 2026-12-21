// Package ffwork 提供独立的 FFmpeg 原始帧读取器，保留旧调用方的帧队列和回调接口。
package ffwork

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ixugo/goddd/pkg/queue"
)

type Config struct {
	Width, Height, FPS int
	RTSPURL, Transport string
	UseWallClock       bool
	HWAccel            string
	OnFrame            func(*FrameData)
	Name               string
}
type FrameData struct {
	FrameNum  uint64
	Timestamp time.Time
	Data      []byte
}
type Stats struct {
	Name                  string
	FrameCount, SkipCount uint64
	LastFrame             time.Time
	FrameSize             int
	IsRunning             bool
}

type FrameCapture struct {
	Name            string
	FrameCh         chan *FrameData
	OnFrame         func(*FrameData)
	settings        Config
	failure         chan error
	lifetime        context.Context
	cancel          context.CancelFunc
	logs            *queue.CirQueue[string]
	lock            sync.Mutex
	command         *exec.Cmd
	last            time.Time
	readers         sync.WaitGroup
	frames, dropped atomic.Uint64
	stop            sync.Once
	stopErr         error
}

func NewFrameCapture(cfg Config) (*FrameCapture, error) {
	switch {
	case cfg.Width < 1 || cfg.Height < 1:
		return nil, fmt.Errorf("invalid resolution: %dx%d", cfg.Width, cfg.Height)
	case cfg.FPS < 1:
		return nil, fmt.Errorf("invalid fps: %d", cfg.FPS)
	case cfg.RTSPURL == "":
		return nil, fmt.Errorf("resp url is required")
	}
	cfg.Transport = cmp.Or(cfg.Transport, "tcp")
	ctx, cancel := context.WithCancel(context.Background())
	return &FrameCapture{settings: cfg, lifetime: ctx, cancel: cancel, OnFrame: cfg.OnFrame,
		FrameCh: make(chan *FrameData, 10), failure: make(chan error, 1), logs: queue.NewCirQueue[string](100)}, nil
}
func (c *FrameCapture) FrameSize() int            { return c.settings.Width * c.settings.Height * 3 / 2 }
func (c *FrameCapture) Frames() <-chan *FrameData { return c.FrameCh }
func (c *FrameCapture) Error() <-chan error       { return c.failure }
func (c *FrameCapture) Log() []string             { return c.logs.Range() }
func (c *FrameCapture) GetStats() Stats {
	c.lock.Lock()
	defer c.lock.Unlock()
	// 兼容原有的一次性启动标志，结束由帧通道关闭通知。
	return Stats{Name: c.settings.Name, FrameSize: c.FrameSize(), IsRunning: c.command != nil, LastFrame: c.last, FrameCount: c.frames.Load(), SkipCount: c.dropped.Load()}
}

func (c *FrameCapture) buildFFmpegArgs() []string {
	cfg := c.settings
	options := []string{"-hide_banner"}
	set := func(flag, value string) { options = append(options, "-"+flag, value) }
	set("loglevel", "warning")
	set("threads", "2")
	set("user_agent", "FFmpeg VisionNexus")
	set("avoid_negative_ts", "make_zero")
	set("fflags", "+genpts+discardcorrupt")
	set("rtsp_transport", cfg.Transport)
	set("timeout", "10000000")
	if cfg.UseWallClock {
		set("use_wallclock_as_timestamps", "1")
	}
	if cfg.HWAccel != "" {
		set("hwaccel", cfg.HWAccel)
	}
	set("i", cfg.RTSPURL)
	set("f", "rawvideo")
	set("pix_fmt", "yuv420p")
	set("r", strconv.Itoa(cfg.FPS))
	set("vf", fmt.Sprintf("fps=%d,scale=%d:%d", cfg.FPS, cfg.Width, cfg.Height))
	return append(options, "pipe:1")
}

func (c *FrameCapture) Start() error {
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.command != nil {
		return fmt.Errorf("frame capture already started")
	}
	process := exec.CommandContext(c.lifetime, "ffmpeg", c.buildFFmpegArgs()...)
	raw, err := process.StdoutPipe()
	if err != nil {
		return fmt.Errorf("failed to get stdout pipe: %w", err)
	}
	diagnostics, err := process.StderrPipe()
	if err != nil {
		raw.Close()
		return fmt.Errorf("failed to get stderr pipe: %w", err)
	}
	if err := process.Start(); err != nil {
		return fmt.Errorf("failed to start ffmpeg: %w", err)
	}
	c.command, c.last = process, time.Now()
	c.readers.Go(func() {
		lines := bufio.NewScanner(diagnostics)
		for lines.Scan() {
			c.logs.Push(lines.Text())
		}
	})
	c.readers.Go(func() { c.captureLoop(raw) })
	return nil
}

func (c *FrameCapture) captureLoop(source io.Reader) {
	defer close(c.FrameCh)
	size := c.FrameSize()
	stream := bufio.NewReaderSize(source, size*10)
	for c.lifetime.Err() == nil {
		pixels := make([]byte, size)
		if _, err := io.ReadFull(stream, pixels); err != nil {
			label := "failed to read frame"
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				label = "ffmpeg stream ended"
			}
			select {
			case c.failure <- fmt.Errorf("%s: %w", label, err):
			default:
			}
			return
		}
		frame := &FrameData{FrameNum: c.frames.Add(1), Timestamp: time.Now(), Data: pixels}
		c.lock.Lock()
		c.last = frame.Timestamp
		c.lock.Unlock()
		// 即使队列已满，回调也能收到完整帧。消费者慢时只丢弃本次入队。
		if c.OnFrame != nil {
			c.OnFrame(frame)
		}
		select {
		case <-c.lifetime.Done():
			return
		case c.FrameCh <- frame:
		default:
			c.dropped.Add(1)
		}
	}
}
func (c *FrameCapture) GetFrame(timeout time.Duration) (*FrameData, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil, fmt.Errorf("timeout")
	case <-c.lifetime.Done():
		return nil, c.lifetime.Err()
	case failure := <-c.failure:
		return nil, failure
	case item, open := <-c.FrameCh:
		if open {
			return item, nil
		}
		return nil, fmt.Errorf("frame channel closed")
	}
}
func (c *FrameCapture) Stop() error {
	c.lock.Lock()
	cmd := c.command
	c.lock.Unlock()
	if cmd == nil {
		return nil
	}
	c.stop.Do(func() {
		c.cancel()
		c.readers.Wait()
		exited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(exited) }()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			if err := cmd.Process.Kill(); err != nil {
				c.stopErr = fmt.Errorf("failed to kill ffmpeg: %w", err)
				return
			}
			<-exited
		}
	})
	return c.stopErr
}
