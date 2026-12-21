package ipc_test

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/adapter/rtmpadapter"
	"github.com/icedeng/VisionNexus/internal/adapter/rtspadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestChannelIdentityAndMediaCallbacks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	core := ipc.NewCore(ipcdb.NewDB(db).AutoMigrate(true), uniqueid.NewCore(uniqueiddb.NewDB(db).AutoMigrate(true), 5), nil)
	ctx := t.Context()
	if _, err := core.AddChannel(ctx, &ipc.AddChannelInput{Type: ipc.TypeRTMP, App: "RtP", Name: "blocked", DeviceName: "virtual"}); err == nil {
		t.Fatal("允许了保留应用名")
	}
	push, err := core.AddChannel(ctx, &ipc.AddChannelInput{Type: ipc.TypeRTMP, App: "live", Stream: "same", Name: "push", DeviceName: "virtual"})
	if err != nil {
		t.Fatal(err)
	}
	pull, err := core.AddChannel(ctx, &ipc.AddChannelInput{Type: ipc.TypeRTSP, App: "ignored", Stream: "ignored", Name: "pull", DeviceID: push.DID, Config: ipc.StreamConfig{MediaServerID: "east", StreamKey: "keep"}})
	if err != nil {
		t.Fatal(err)
	}
	if pull.Stream != pull.ID || pull.App != "pull" || push.App != "live" || push.Stream != "same" {
		t.Fatal("流标识不符")
	}
	checkCount := func(n int) {
		t.Helper()
		d, err := core.GetDevice(ctx, push.DID)
		if err != nil || int(d.Channels) != n {
			t.Fatalf("设备计数错误 %v %v", d, err)
		}
	}
	checkCount(2)
	rtmp := rtmpadapter.NewAdapter(core, &conf.Bootstrap{Server: conf.Server{RTMPSecret: "test"}})
	if ok, err := rtmp.OnPublish(ctx, "live", "same", nil); err != nil || ok {
		t.Fatal("缺少签名时未拒绝", err)
	}
	if ok, err := rtmp.OnPublish(ctx, "live", "same", map[string]string{"sign": hook.MD5("test"), "session": "new"}); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := core.EditChannelPlaying(ctx, push.ID, true); err != nil {
		t.Fatal(err)
	}
	rows, n, err := core.ListChannels(ctx, &ipc.FindChannelInput{PagerFilter: web.NewPagerFilterMaxSize(), DID: push.DID, DeviceID: "ignored", IsOnline: "true", IsPlaying: "true", Key: "ame"})
	if err != nil || n != 1 || len(rows) != 1 || rows[0].ID != push.ID || rows[0].Config.Session != "new" || rows[0].Config.PushedAt == nil {
		t.Fatal("推流筛选错误", n, err)
	}
	if err := rtmp.OnStreamChanged(ctx, "live", "same"); err != nil {
		t.Fatal(err)
	}
	row, err := core.GetChannelByStream(ctx, push.ID)
	if err != nil || row.IsOnline || row.IsPlaying || row.Config.StoppedAt == nil {
		t.Fatal("停流状态错误", err)
	}
	rtsp := rtspadapter.NewAdapter(core, sms.Core{})
	if err := rtsp.OnStreamChangedOnMediaServer(ctx, "west", pull.App, pull.ID); err == nil {
		t.Fatal("其他节点可停流")
	}
	row, err = core.GetChannel(ctx, pull.ID)
	if err != nil || row.Config.StreamKey != "keep" {
		t.Fatal("错误回调覆盖配置", err)
	}
	if err := rtsp.OnStreamChangedOnMediaServer(ctx, "east", pull.App, pull.ID); err != nil {
		t.Fatal(err)
	}
	row, err = core.GetChannel(ctx, pull.ID)
	if err != nil || row.Config.StreamKey != "" {
		t.Fatal("正确回调没有清除 key", err)
	}
	if _, err := core.DelChannel(ctx, pull.ID); err != nil {
		t.Fatal(err)
	}
	checkCount(1)
}

func TestStreamStateUsesOriginalChannelAndBinding(t *testing.T) {
	for _, kind := range []string{ipc.TypeRTMP, ipc.TypeRTSP} {
		t.Run(kind, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db, err := gorm.Open(sqlite.Open(":memory:"))
			check(err)
			pool, err := db.DB()
			check(err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			core := ipc.NewCore(ipcdb.NewDB(db).AutoMigrate(true), uniqueid.Core{}, nil)
			ctx := t.Context()
			west := &ipc.Channel{ID: "a", Type: kind, App: "west", Stream: "cam", IsOnline: true}
			east := &ipc.Channel{ID: "b", Type: kind, App: "east", Stream: "cam", IsOnline: true, Config: ipc.StreamConfig{LegacyPull: kind == ipc.TypeRTSP, MediaServerID: "edge", StreamKey: "active"}}
			check(db.Create(west).Error)
			check(db.Create(east).Error)
			assertState := func(playing, online bool) {
				t.Helper()
				a, err := core.GetChannel(ctx, west.ID)
				check(err)
				b, err := core.GetChannel(ctx, east.ID)
				check(err)
				if a.IsPlaying || !a.IsOnline || b.IsPlaying != playing || b.IsOnline != online {
					t.Fatalf("播放或在线状态错误 west=%t/%t east=%t/%t", a.IsPlaying, a.IsOnline, b.IsPlaying, b.IsOnline)
				}
				if !online && (kind == ipc.TypeRTSP && b.Config.StreamKey != "" || kind == ipc.TypeRTMP && b.Config.StoppedAt == nil) {
					t.Fatal("未保存停流状态")
				}
			}
			check(core.UpdateStreamPlaying(ctx, nil, "cam", true))
			assertState(false, true)
			check(core.UpdateStreamPlaying(ctx, east, "cam", true))
			assertState(true, true)
			var adapter ipc.MediaServerAwareHooker = rtspadapter.NewAdapter(core, sms.Core{})
			if kind == ipc.TypeRTMP {
				adapter = rtmpadapter.NewAdapter(core, new(conf.Bootstrap))
			}
			_ = adapter.OnStreamChangedOnMediaServer(ctx, "local", "east", "cam")
			assertState(true, true)
			for _, field := range []string{"app", "stream", "type", "node"} {
				stale := *east
				switch field {
				case "app":
					stale.App = "old"
				case "stream":
					stale.Stream = "old"
				case "type":
					if kind == ipc.TypeRTMP {
						stale.Type = ipc.TypeRTSP
					} else {
						stale.Type = ipc.TypeRTMP
					}
				case "node":
					stale.Config.MediaServerID = "old"
				}
				check(core.UpdateStreamPlaying(ctx, &stale, stale.Stream, false))
				assertState(true, true)
			}
			check(adapter.OnStreamChangedOnMediaServer(ctx, "edge", "east", "cam"))
			assertState(false, false)
		})
	}
}
