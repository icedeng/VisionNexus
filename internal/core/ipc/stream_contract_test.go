package ipc_test

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/adapter/rtmpadapter"
	"github.com/icedeng/VisionNexus/internal/adapter/rtspadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipccache"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestChannelWritesRollBackParentAndStatus(t *testing.T) {
	db := openIPCTestDatabase(t)
	store := ipccache.NewCache(ipcdb.NewDB(db).AutoMigrate(true))
	core := ipc.NewCore(store, uniqueid.NewCore(uniqueiddb.NewDB(db).AutoMigrate(true), 5), nil)
	if err := db.Exec("CREATE TABLE notifications (device_id TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	store.SetDeviceStatusHandler(func(tx *gorm.DB, _ bool, device *ipc.Device, _ string) error {
		return tx.Exec("INSERT INTO notifications VALUES (?)", device.ID).Error
	})
	checkRows := func(table string, want int64) {
		t.Helper()
		var n int64
		if err := db.Table(table).Count(&n).Error; err != nil || n != want {
			t.Errorf("%s 行数为 %d，期望 %d，err=%v", table, n, want, err)
		}
	}
	if err := db.Exec(`CREATE TRIGGER reject_channel BEFORE INSERT ON channels WHEN NEW.name = 'reject'
		BEGIN SELECT RAISE(ABORT, 'channel rejected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	input := &ipc.AddChannelInput{Type: ipc.TypeRTMP, Name: "reject", DeviceName: "virtual"}
	if _, err := core.AddChannel(t.Context(), input); err == nil {
		t.Fatal("通道写入失败时不应返回成功")
	}
	checkRows("devices", 0)
	checkRows("notifications", 0)
	input.Name = "live"
	ch, err := core.AddChannel(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	checkRows("devices", 1)
	checkRows("notifications", 1)
	if err := db.Exec(`CREATE TRIGGER reject_count BEFORE UPDATE OF channels ON devices
		BEGIN SELECT RAISE(ABORT, 'count rejected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	input.DeviceID = ch.DID
	if _, err := core.AddChannel(t.Context(), input); err == nil {
		t.Error("计数失败时仍添加了通道")
	}
	checkRows("channels", 1)
	if _, err := core.DelChannel(t.Context(), ch.ID); err == nil {
		t.Error("计数失败时仍删除了通道")
	}
	if _, err := core.GetChannel(t.Context(), ch.ID); err != nil {
		t.Fatal("删除未回滚", err)
	}
}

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
	key := push.RTMPPublishKey("test")
	if key == "" {
		t.Fatal("缺少通道密钥")
	}
	other := *push
	other.ID = "another"
	for _, params := range []map[string]string{{"sign": hook.MD5("test")}, {"sign": other.RTMPPublishKey("test")}, {"sign": key, "media_server_id": "east"}} {
		if ok, err := rtmp.OnPublish(ctx, "live", "same", params); err != nil || ok {
			t.Fatal("错误的密钥或节点被放行", err)
		}
	}
	if _, err := core.ResetRTMPPublishKey(ctx, pull.ID); err == nil {
		t.Fatal("不应重置拉流通道")
	}
	updated, err := core.ResetRTMPPublishKey(ctx, push.ID)
	if err != nil || updated.RTMPPublishKey("test") == key {
		t.Fatal("重置失败", err)
	}
	if ok, err := rtmp.OnPublish(ctx, "live", "same", map[string]string{"sign": key}); err != nil || ok {
		t.Fatal("旧密钥未失效", err)
	}
	if ok, err := rtmp.OnPublish(ctx, "live", "same", map[string]string{"sign": updated.RTMPPublishKey("test"), "session": "new"}); err != nil || !ok {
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
			// 拉流端重试会先触发 on_play，使用断流前的快照也不能恢复离线推流的播放状态。
			check(core.UpdateStreamPlaying(ctx, east, "cam", true))
			assertState(kind == ipc.TypeRTSP, false)
			if kind == ipc.TypeRTMP {
				check(core.UpdateStreamState(ctx, east, func(row *ipc.Channel) { row.IsOnline = true }))
				check(core.UpdateStreamPlaying(ctx, east, "cam", true))
				assertState(true, true)
				check(core.BatchOfflineRTMPOnMediaServer(ctx, "edge"))
				assertState(false, false)
			}
		})
	}
}
