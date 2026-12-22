package data_test

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/proxy"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/ixugo/goddd/domain/uniqueid"
)

func TestLegacyStreamUpgrade(t *testing.T) {
	db := isolatedStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&data.StreamPush{}, &data.StreamProxy{}))
	must(db.Create(&data.StreamPush{ID: "old1", App: "live", Stream: "same", Status: "PUSHING", Session: "sample", MediaServerID: "west", IsAuthDisabled: true}).Error)
	must(db.Create(&[]data.StreamProxy{{ID: "old2", App: "live", Stream: "same"}, {ID: "old3", App: "lab", Stream: "same", Pulling: true, SourceURL: "rtsp://example.invalid/stream", Transport: 1, TimeoutS: 7, Enabled: true, EnabledAudio: true, StreamKey: "key"}}).Error)
	// 部分旧表没有媒体节点列，仍应沿用默认节点。
	must(db.Exec("ALTER TABLE stream_proxys DROP COLUMN media_server_id").Error)
	must(data.MigrateSchema(db))
	must(db.Exec(`CREATE TRIGGER fail_proxy BEFORE INSERT ON channels WHEN NEW.app='lab' BEGIN SELECT RAISE(ABORT, 'reject lab'); END`).Error)
	if _, err := data.NewVersionCore(db); err == nil {
		t.Fatal("第二个通道写失败未中断升级")
	}
	count := func(model any, want int64) {
		t.Helper()
		var n int64
		must(db.Model(model).Count(&n).Error)
		if n != want {
			t.Fatalf("%T count=%d want %d", model, n, want)
		}
	}
	count(&ipc.Channel{}, 0)
	count(&ipc.Device{}, 0)
	count(&data.StreamPush{}, 1)
	count(&data.StreamProxy{}, 2)
	v, err := data.CheckVersion(db)
	must(err)
	if v != "" {
		t.Fatal(v)
	}
	must(db.Exec("DROP TRIGGER fail_proxy").Error)
	// 删表后的版本写入失败也要恢复原表和所有数据。
	must(db.Exec(`CREATE TRIGGER fail_version BEFORE INSERT ON versions BEGIN SELECT RAISE(ABORT, 'reject version'); END`).Error)
	if _, err := data.NewVersionCore(db); err == nil {
		t.Fatal("版本写入失败未中断升级")
	}
	count(&data.StreamPush{}, 1)
	count(&data.StreamProxy{}, 2)
	count(&ipc.Channel{}, 0)
	count(&ipc.Device{}, 0)
	must(db.Exec("DROP TRIGGER fail_version").Error)
	for range 2 {
		_, err = data.NewVersionCore(db)
		must(err)
	}
	v, err = data.CheckVersion(db)
	must(err)
	if v != data.SchemaVersion {
		t.Fatal(v)
	}
	count(&ipc.Channel{}, 2)
	count(&ipc.Device{}, 2)
	for _, name := range data.LegacyStreamTables() {
		if db.Migrator().HasTable(name) {
			t.Fatalf("已导入的旧表 %s 未移除", name)
		}
	}
	var channels []ipc.Channel
	must(db.Order("app").Find(&channels).Error)
	for _, c := range channels {
		var parent ipc.Device
		must(db.First(&parent, "id = ?", c.DID).Error)
		if parent.Channels != 1 {
			t.Errorf("%s 实际只迁入一条通道，父设备记录 %d 条", c.Type, parent.Channels)
		}
		if parent.Type != c.Type || !parent.IsOnline || !c.IsOnline || c.DID != c.DeviceID || c.ChannelID != c.ID || c.Stream != "same" {
			t.Fatal("通道归属或在线状态变化")
		}
	}
	a, b := channels[0], channels[1]
	if a.Config.MediaServerID != "" || a.Type != ipc.TypeRTSP || a.Config.SourceURL != "rtsp://example.invalid/stream" || a.Config.StreamKey != "key" || a.Config.Transport != 1 || a.Config.TimeoutS != 7 || !a.Config.EnabledAudio || !a.Config.Enabled {
		t.Fatal("拉流配置发生变化")
	}
	if b.Type != ipc.TypeRTMP || b.Config.MediaServerID != "west" || b.Config.Session != "sample" || !b.Config.IsAuthDisabled {
		t.Fatal("推流未优先或丢失会话")
	}
}

func TestLegacyStreamUpgradeMediaNodesAndCount(t *testing.T) {
	db := isolatedStore(t)
	if err := db.AutoMigrate(&proxy.StreamProxy{}); err != nil {
		t.Fatal(err)
	}
	for _, node := range []string{"east", "west"} {
		row := proxy.StreamProxy{ID: "old-" + node, App: node, Stream: "same", MediaServerID: "media-" + node}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := data.NewVersionCore(db); err != nil {
			t.Fatal(err)
		}
	}
	var channels []ipc.Channel
	if err := db.Order("app").Find(&channels).Error; err != nil {
		t.Fatal(err)
	}
	if len(channels) != 2 || channels[0].DID != channels[1].DID {
		t.Fatal("同一父设备应有两条拉流通道")
	}
	for _, ch := range channels {
		if ch.Config.MediaServerID != "media-"+ch.App {
			t.Errorf("拉流 %s 的节点变为 %q", ch.App, ch.Config.MediaServerID)
		}
	}
	core := ipc.NewCore(ipcdb.NewDB(db), uniqueid.Core{}, nil)
	for i, ch := range channels {
		if _, err := core.DeleteStream(t.Context(), ch.ID); err != nil {
			t.Fatal(err)
		}
		var parent ipc.Device
		if err := db.First(&parent, "id = ?", ch.DID).Error; err != nil {
			t.Fatal(err)
		}
		if parent.Channels != 1-i {
			t.Fatalf("删除第 %d 条后父设备记录 %d 条", i+1, parent.Channels)
		}
	}
}

func TestRTMPPublishMigration(t *testing.T) {
	db := isolatedStore(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err := data.NewVersionCore(db)
	must(err)
	must(db.Exec("UPDATE versions SET version = '0.0.38'").Error)
	must(db.Exec("ALTER TABLE channels DROP COLUMN rtmp_key_nonce").Error)
	for _, col := range []string{"rtmp_publish_host", "rtmp_publish_port", "rtmps_publish_enabled", "rtmps_publish_port"} {
		must(db.Exec("ALTER TABLE media_servers DROP COLUMN " + col).Error)
	}
	must(db.Exec("INSERT INTO media_servers (id,ip) VALUES ('local','zlm')").Error)
	must(db.Exec("INSERT INTO channels (id,type,app,stream) VALUES ('mp1','RTMP','push','old')").Error)
	for range 2 {
		_, err = data.NewVersionCore(db)
		must(err)
	}
	var node sms.MediaServer
	must(db.First(&node).Error)
	var ch ipc.Channel
	must(db.First(&ch).Error)
	if node.IP != "zlm" || node.PublishSettings != (sms.PublishSettings{}) || ch.Stream != "old" || ch.RTMPPublishKey("test") == "" {
		t.Fatal("升级改变了原有节点或通道")
	}
}
