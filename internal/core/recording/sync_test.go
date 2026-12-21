package recording

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icedeng/VisionNexus/internal/conf"
)

type mockIPC struct{ channels []ChannelInfo }

func (m mockIPC) ListOnlineChannels(context.Context) ([]ChannelInfo, error) { return m.channels, nil }

type syncRecorder struct {
	mu      sync.Mutex
	calls   []string
	streams map[string]bool
}

func (r *syncRecorder) log(action string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, action)
	return nil
}
func (r *syncRecorder) ListRecordingStreams(string) (map[string]bool, error) { return r.streams, nil }
func (r *syncRecorder) StartRecord(_, _, app, stream, _ string, _ int) error {
	return r.log("start " + app + "/" + stream)
}
func (r *syncRecorder) StopRecord(_, _, app, stream string) error {
	return r.log("stop " + app + "/" + stream)
}
func (r *syncRecorder) TriggerStream(_ context.Context, ch ChannelInfo) error {
	return r.log("pull " + ch.ID)
}

func TestRecordingDecisions(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		modes   []string
		streams map[string]bool
		want    []string
	}{
		{"未配置", []string{"", ""}, map[string]bool{"rtp/b": true}, []string{"stop rtp/b"}},
		{"开始", []string{"always"}, map[string]bool{"rtp/a": false}, []string{"start rtp/a"}},
		{"停止", []string{"none"}, map[string]bool{"rtp/a": true}, []string{"stop rtp/a"}},
		{"缺流", []string{"always"}, nil, []string{"pull a"}},
		{"已录制", []string{"always"}, map[string]bool{"rtp/a": true}, nil},
		{"空模式", []string{""}, map[string]bool{"rtp/a": false}, nil},
		{"混合", []string{"always", "always", "none", "always"}, map[string]bool{"rtp/a": true, "rtp/b": false, "rtp/c": true}, []string{"start rtp/b", "stop rtp/c", "pull d"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			source := mockIPC{}
			for i, mode := range scenario.modes {
				id := string(rune('a' + i))
				source.channels = append(source.channels, ChannelInfo{ID: id, App: "rtp", Stream: id, RecordMode: mode})
			}
			recorder := &syncRecorder{streams: scenario.streams}
			c := NewCore(nil, WithConfig(&conf.ServerRecording{StorageDir: t.TempDir()}), WithSMSProvider(recorder), WithIPCProvider(source), WithPlayProvider(recorder))
			c.syncRecordingTasks(t.Context())
			if !slices.Equal(recorder.calls, scenario.want) {
				t.Fatalf("同步调用 %v，期望 %v", recorder.calls, scenario.want)
			}
		})
	}
}
func TestStartRequestedRecordingPullsMissingStreamImmediately(t *testing.T) {
	recorder := new(syncRecorder)
	c := NewCore(nil, WithConfig(&conf.ServerRecording{StorageDir: t.TempDir()}), WithSMSProvider(recorder), WithPlayProvider(recorder))
	err := c.StartRequestedRecording(t.Context(), ChannelInfo{ID: "ch1", App: "rtp", Stream: "ch1"})
	if err != nil || !slices.Equal(recorder.calls, []string{"pull ch1", "start rtp/ch1"}) {
		t.Fatalf("手动录像调用 %v %v", recorder.calls, err)
	}
}

type delayedPull struct{ active, peak atomic.Int32 }

func (p *delayedPull) TriggerStream(ctx context.Context, info ChannelInfo) error {
	current := p.active.Add(1)
	defer p.active.Add(-1)
	for old := p.peak.Load(); old < current; old = p.peak.Load() {
		if p.peak.CompareAndSwap(old, current) {
			break
		}
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) != 30*time.Second {
		return fmt.Errorf("单路超时错误")
	}
	time.Sleep(time.Second)
	if info.ID == "offline" {
		return fmt.Errorf("offline")
	}
	return nil
}
func TestRecordingPullLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pull := new(delayedPull)
		c := NewCore(nil, WithPlayProvider(pull))
		jobs := make([]*ChannelInfo, 13)
		for i := range jobs {
			jobs[i] = &ChannelInfo{}
		}
		jobs[0].ID = "offline"
		if got := c.triggerStreamsBatch(t.Context(), jobs); got != 12 || pull.peak.Load() != 5 || pull.active.Load() != 0 {
			t.Fatalf("成功 %d 峰值 %d 仍在执行 %d", got, pull.peak.Load(), pull.active.Load())
		}
	})
}

type routedSMS struct {
	lists         map[string]map[string]bool
	starts, stops []string
}

func (m *routedSMS) ListRecordingStreams(id string) (map[string]bool, error) {
	if id == "broken" {
		return nil, fmt.Errorf("offline")
	}
	return m.lists[id], nil
}
func (m *routedSMS) StartRecord(id, vhost, app, stream, path string, seconds int) error {
	m.starts = append(m.starts, id+":"+StreamKey(vhost, app, stream)+":"+path)
	return nil
}
func (m *routedSMS) StopRecord(id, vhost, app, stream string) error {
	m.stops = append(m.stops, id+":"+StreamKey(vhost, app, stream))
	return nil
}
func (m *routedSMS) RecordingStorage(_ context.Context, id string) (NodeStorage, error) {
	return NodeStorage{Root: "/nodes/" + id}, nil
}

func TestRecordingSyncIsolatesNodesAndFailures(t *testing.T) {
	provider := &routedSMS{lists: map[string]map[string]bool{"local": {"rtp/same": false}, "edge": {"rtp/same": true}}}
	channels := &mockIPC{channels: []ChannelInfo{
		{ID: "a", App: "rtp", Stream: "same", RecordMode: "always"},
		{ID: "b", MediaServerID: "edge", App: "rtp", Stream: "same", RecordMode: "none"},
		{ID: "c", MediaServerID: "broken", App: "rtp", Stream: "same", RecordMode: "always"},
	}}
	c := NewCore(nil, WithConfig(&conf.ServerRecording{StorageDir: "/local"}), WithSMSProvider(provider), WithIPCProvider(channels))
	c.syncRecordingTasks(t.Context())
	if len(provider.starts) != 1 || provider.starts[0] != "local:rtp/same:/nodes/local" {
		t.Fatal("录制启动未按节点隔离", provider.starts)
	}
	if len(provider.stops) != 1 || provider.stops[0] != "edge:rtp/same" {
		t.Fatal("停止录制未按节点隔离", provider.stops)
	}
}
