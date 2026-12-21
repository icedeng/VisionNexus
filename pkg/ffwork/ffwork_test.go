package ffwork

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCaptureContract(t *testing.T) {
	cfg := Config{Name: "example", Width: 2, Height: 2, FPS: 3, RTSPURL: "rtsp://example.invalid/test", UseWallClock: true, HWAccel: "auto"}
	for _, invalid := range []Config{{}, {Width: 2, Height: 2}, {Width: 2, Height: 2, FPS: 3}} {
		if _, err := NewFrameCapture(invalid); err == nil {
			t.Fatal("无效输入未拒绝")
		}
	}
	var seen uint64
	cfg.OnFrame = func(data *FrameData) {
		seen++
		if data.FrameNum != seen || len(data.Data) != 6 || data.Timestamp.IsZero() {
			t.Error("帧序号、长度或时间错误")
		}
	}
	capture, err := NewFrameCapture(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if capture.FrameSize() != 6 || cap(capture.Frames()) != 10 || cap(capture.Error()) != 1 {
		t.Fatal("帧大小或队列容量不符")
	}
	if got := strings.Join(capture.buildFFmpegArgs(), " "); got != "-hide_banner -loglevel warning -threads 2 -user_agent FFmpeg VisionNexus -avoid_negative_ts make_zero -fflags +genpts+discardcorrupt -rtsp_transport tcp -timeout 10000000 -use_wallclock_as_timestamps 1 -hwaccel auto -i rtsp://example.invalid/test -f rawvideo -pix_fmt yuv420p -r 3 -vf fps=3,scale=2:2 pipe:1" {
		t.Fatal(got)
	}
	if _, err := capture.GetFrame(time.Millisecond); err == nil || err.Error() != "timeout" {
		t.Fatal(err)
	}
	capture.captureLoop(bytes.NewReader(make([]byte, 73)))
	stats := capture.GetStats()
	if seen != 12 || stats.FrameCount != 12 || stats.SkipCount != 2 || stats.Name != cfg.Name || stats.FrameSize != 6 || stats.LastFrame.IsZero() {
		t.Fatalf("统计 %+v", stats)
	}
	if err := <-capture.Error(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	for i := range 10 {
		frame, err := capture.GetFrame(time.Second)
		if err != nil || frame.FrameNum != uint64(i+1) {
			t.Fatal(i, err)
		}
	}
	if _, err := capture.GetFrame(time.Second); err == nil || err.Error() != "frame channel closed" {
		t.Fatal(err)
	}
}

func TestCaptureProcess(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte("#!/bin/sh\necho sample-log >&2\nprintf abcdef\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	capture, err := NewFrameCapture(Config{Width: 2, Height: 2, FPS: 3, RTSPURL: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	if err := capture.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := capture.Start(); err != nil {
		t.Fatal(err)
	}
	if capture.Start() == nil {
		t.Fatal("重复启动未拒绝")
	}
	frame := <-capture.Frames()
	if frame == nil || string(frame.Data) != "abcdef" {
		t.Fatal(frame)
	}
	if err := <-capture.Error(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if err := capture.Stop(); err != nil {
		t.Fatal(err)
	}
	if !capture.GetStats().IsRunning || !strings.Contains(strings.Join(capture.Log(), " "), "sample-log") {
		t.Fatal("启动标志或日志变化")
	}
}
