package api

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"gorm.io/gorm"
)

func TestEventPreBufferEligibilityAndGaps(t *testing.T) {
	now := time.Now()
	ch := &ipc.Channel{ID: "channel", DID: "device"}
	s := &preStream{did: ch.DID, node: channelMediaServerID(ch)}
	b := preBuffer{streams: map[string]*preStream{ch.ID: s}, limit: 4}
	if b.available(ch, now, 5) != nil {
		t.Fatal("空缓冲误报就绪")
	}
	for i := -30 * preFPS; i <= 0; i++ {
		s.appendFrame(preFrame{now.Add(time.Duration(i) * time.Second / preFPS), []byte{1}})
	}
	if s.frame(now.Add(-23*time.Second)) != nil || b.available(ch, now, 15) != s {
		t.Fatal("预录窗口错误")
	}
	if ready, capacity := b.status(ch.DID, 15); ready != 1 || capacity != 4 {
		t.Fatal(ready, capacity)
	}
	ch.DID = "replacement"
	if b.available(ch, now, 5) != nil {
		t.Fatal("通道变更归属后复用了旧画面")
	}
	s.appendFrame(preFrame{now.Add(time.Second), []byte{2}})
	if s.frame(now) != nil {
		t.Fatal("新连接仍包含断流前画面")
	}
}

func TestEventPreBufferFFmpegVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("本机缺少 FFmpeg")
	}
	// 使用真实 FFmpeg 生成两种画面。按平台采样时钟装入缓存，解码成品确认前后内容与时长。
	image := func(color string) []byte {
		t.Helper()
		data, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color="+color+":s=160x90:r=6:d=1", "-threads", "1", "-f", "mpjpeg", "pipe:1").Output()
		if err != nil {
			t.Fatal(err)
		}
		var capture preStream
		_ = capture.readFrames(bytes.NewReader(data))
		if len(capture.frames) == 0 {
			t.Fatal("无法读取预录画面")
		}
		return capture.frames[0].jpeg
	}
	red, blue := image("red"), image("blue")
	anchor := time.Now().Add(-5 * time.Second)
	s := &preStream{}
	for i := -5 * preFPS; i < 5*preFPS; i++ {
		data := red
		if i >= 0 {
			data = blue
		}
		s.appendFrame(preFrame{anchor.Add(time.Duration(i) * time.Second / preFPS), data})
	}
	out := filepath.Join(t.TempDir(), "event.mp4")
	if err := s.export(t.Context(), anchor, 5, 5, out); err != nil {
		t.Fatal(err)
	}
	data, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-i", out, "-vf", "scale=1:1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1").Output()
	if err != nil || len(data) != 10*preFPS*3 {
		t.Fatal("视频帧数不足", len(data), err)
	}
	for i := range 10 * preFPS {
		if (data[3*i] > data[3*i+2]) != (i < 5*preFPS) {
			t.Fatalf("第 %d 帧不符合报警前后画面", i)
		}
	}
}

func TestEventPreBufferCandidates(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	if err = db.AutoMigrate(&ipc.Device{}, &ipc.Channel{}, &event.Policy{}); err != nil {
		t.Fatal(err)
	}
	p := &event.Policy{DID: "gb", Record: true, PreSeconds: 5}
	for _, row := range []any{
		&ipc.Device{ID: "gb", Type: ipc.TypeGB28181}, p,
		&ipc.Channel{ID: "a", DID: "gb", IsOnline: false},
		&ipc.Channel{ID: "b", DID: "gb", IsOnline: true, Type: ipc.TypeOnvif},
		&ipc.Channel{ID: "c", DID: "gb", IsOnline: true, Config: ipc.StreamConfig{MediaServerID: "node"}},
		&ipc.Channel{ID: "d", DID: "gb", IsOnline: true},
	} {
		if err = db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	b := preBuffer{uc: &Usecase{DB: db}, limit: 1}
	rows, err := b.candidates(t.Context())
	if err != nil || len(rows) != 1 || rows[0].ID != "c" || rows[0].Config.MediaServerID != "node" {
		t.Fatal(rows, err)
	}
	if err = db.Model(p).Update("record", false).Error; err != nil {
		t.Fatal(err)
	}
	if rows, err = b.candidates(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal("策略关闭后仍会拉流", rows, err)
	}
}
