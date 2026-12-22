package onvifserver

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/core/sms/store/smsdb"
	"github.com/ixugo/goddd/domain/uniqueid"
	"gorm.io/gorm"
)

func TestProfileName(t *testing.T) {
	for _, sample := range []struct {
		did, parent, name, code string
		parentOnline, online    bool
		want                    string
	}{
		{"dev1", "NVR一楼", "前门", "", true, true, "前门-NVR一楼"},
		{"dev2", "", "", "34010000001320000001", true, true, "34010000001320000001-dev2"},
		{"gb-dev-1", "门口摄像机", "通道1", "", true, true, "通道1-门口摄像机"},
		{"gb-dev-1", "门口摄像机", "后门", "", true, false, "后门-门口摄像机 (离线)"},
		{"gb-dev-1", "门口摄像机", "侧门", "", false, true, "侧门-门口摄像机 (离线)"},
	} {
		p := profileDirectory{devices: map[string]deviceMeta{sample.did: {name: sample.parent, online: sample.parentOnline}}}
		ch := ipc.Channel{ID: "profile", DID: sample.did, Name: sample.name, ChannelID: sample.code, IsOnline: sample.online}
		if sample.name == "通道1" {
			ch.DeviceID = "34020000001320000333"
		}
		if got := p.profileName(&ch); got != sample.want {
			t.Fatalf("got %q want %q", got, sample.want)
		}
	}
}
func TestProfileTokenUniquePerChannel(t *testing.T) {
	p := profileDirectory{devices: map[string]deviceMeta{"dev1": {name: "NVR一楼", online: true}}}
	for _, id := range []string{"ch-online", "ch-offline", "ch-other", ""} {
		ch := &ipc.Channel{DID: "dev1", ID: id, Name: "前门", IsOnline: id == "ch-online"}
		if id == "ch-other" {
			ch.Name = "后门"
		}
		p.channels = append(p.channels, ch)
	}
	views := p.snapshot()
	if len(views) != 3 {
		t.Fatal(views)
	}
	want := map[string]string{"ch-online": "前门-NVR一楼", "ch-offline": "前门-NVR一楼 (离线)", "ch-other": "后门-NVR一楼 (离线)"}
	for _, row := range views {
		if want[row.Token] != row.Name || row.Online != (row.Token == "ch-online") {
			t.Fatal(row)
		}
		delete(want, row.Token)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}

func TestSOAPCatalogAndDiagnosticPage(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must(err)
	conn, err := db.DB()
	must(err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	devices := ipc.NewCore(ipcdb.NewDB(db).AutoMigrate(true), uniqueid.Core{}, nil)
	nodes := sms.NewCore(smsdb.NewDB(db).AutoMigrate(true))
	t.Cleanup(nodes.Close)
	must(db.Create(&sms.MediaServer{ID: "local", IP: "192.0.2.1", Ports: sms.MediaServerPorts{RTSP: 8554}}).Error)

	// 通道同名，父设备排在设备页外。排障页既不能增加通道，也不能补出父设备信息。
	const seq = `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<10001) `
	must(db.Exec(seq + `INSERT INTO devices(id,device_id,name,is_online,stream_mode,created_at)
		SELECT printf('d%05d',n),printf('d%05d',n),'NVR',1,1,
		CASE WHEN n=10001 THEN '2020-01-01 00:00:00' ELSE '2025-01-01 00:00:00' END FROM seq`).Error)
	must(db.Exec(seq + `INSERT INTO channels(id,did,channel_id,type,name,is_online)
		SELECT printf('pr%05d',n),'d10001',printf('p%05d',n),'ONVIF','前门',1 FROM seq`).Error)
	cfg := conf.DefaultConfig()
	p := NewStreamProvider(devices, nodes, &cfg)
	check := func() {
		t.Helper()
		profiles := p.ListStreamProfiles()
		if len(profiles) != 10001 || profiles[0].Name != "前门-NVR" || profiles[10000].Token != "pr10001" {
			t.Fatalf("SOAP 目录或父设备不完整，共 %d 条", len(profiles))
		}
		snapshot := p.ProfileSnapshot()
		if len(snapshot) != 10000 || snapshot[9999].Token != "pr10000" || snapshot[0].Online || snapshot[0].Name != "前门-d10001 (离线)" {
			t.Fatalf("排障页范围或状态变化，共 %d 条", len(snapshot))
		}
		if uri := p.GetStreamURI("pr10001", ""); uri != "rtsp://192.0.2.1:8554/live/pr10001" {
			t.Fatalf("排障后末项取流地址 %q", uri)
		}
	}
	check()
	// 通道查询失败时，两个入口只能回退到各自的目录。
	must(db.Callback().Query().Before("gorm:query").Register("test:channel_error", func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" {
			tx.AddError(errors.New("channel query failed"))
		}
	}))
	check()
}

func TestSOAPFallbackAfterDiagnosticRefresh(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must(err)
	conn, err := db.DB()
	must(err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	devices := ipc.NewCore(ipcdb.NewDB(db).AutoMigrate(true), uniqueid.Core{}, nil)
	nodes := sms.NewCore(smsdb.NewDB(db).AutoMigrate(true))
	t.Cleanup(nodes.Close)
	must(db.Create(&sms.MediaServer{ID: "local", IP: "192.0.2.1", Ports: sms.MediaServerPorts{RTSP: 8554}}).Error)
	must(db.Create(&sms.MediaServer{ID: "edge", IP: "192.0.2.2", Ports: sms.MediaServerPorts{RTSP: 9554}}).Error)
	must(db.Create(&ipc.Device{ID: "dev", DeviceID: "dev", Type: ipc.TypeOnvif, IsOnline: true}).Error)
	must(db.Create(&ipc.Channel{ID: "cam", DID: "dev", ChannelID: "p1", Type: ipc.TypeOnvif, IsOnline: true}).Error)
	cfg := conf.DefaultConfig()
	p := NewStreamProvider(devices, nodes, &cfg)
	fail := false
	must(db.Callback().Query().Before("gorm:query").Register("test:read_error", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "channels" {
			tx.AddError(errors.New("channel query failed"))
		}
	}))
	check := func(count int, want string) {
		t.Helper()
		profiles := p.ListStreamProfiles()
		uri := p.GetStreamURI("cam", "")
		if len(profiles) != count || uri != want {
			t.Errorf("SOAP 目录 %d 项，地址 %q，期望 %d 项，地址 %q", len(profiles), uri, count, want)
		}
	}
	const local = "rtsp://192.0.2.1:8554/live/cam"
	const edge = "rtsp://192.0.2.2:9554/live/cam"
	check(1, local)
	_, err = devices.EditChannelConfig(t.Context(), "cam", func(c *ipc.StreamConfig) { c.MediaServerID = "edge" })
	must(err)
	if len(p.ProfileSnapshot()) != 1 {
		t.Fatal("排障目录未读到通道")
	}
	fail = true
	check(1, edge)
	fail = false
	check(1, edge)
	must(db.Where("id=?", "cam").Delete(&ipc.Channel{}).Error)
	if len(p.ProfileSnapshot()) != 0 {
		t.Fatal("排障目录未移除通道")
	}
	fail = true
	check(0, "")
	fail = false
	check(0, "")
}

// 首页删除后，原第二页的首项前移。不能重复列出或把页外设备状态带回排障页。
func TestSOAPFallbackPageBoundary(t *testing.T) {
	a := &ipc.Channel{ID: "A", DID: "dev"}
	b := &ipc.Channel{ID: "B", DID: "dev"}
	c := &ipc.Channel{ID: "C", DID: "other"}
	d := &ipc.Channel{ID: "D", DID: "other"}
	p := StreamProvider{channelCount: 3, moreDevices: true,
		recovery:   profileDirectory{channels: []*ipc.Channel{a, b, c, d}, devices: map[string]deviceMeta{"dev": {online: true}, "other": {online: true}}},
		diagnostic: profileDirectory{channels: []*ipc.Channel{b, c}, devices: map[string]deviceMeta{"dev": {online: false}}},
	}
	next := p.fallbackDirectory()
	if len(next.channels) != 3 || next.channels[0] != b || next.channels[1] != c || next.channels[2] != d {
		t.Fatal("回退后通道缺失或重复")
	}
	if next.devices["dev"].online || !next.devices["other"].online || len(p.diagnostic.devices) != 1 || !p.recovery.devices["dev"].online {
		t.Fatal("父设备状态或原目录被改写")
	}
}

func TestSOAPFallbackMixedChanges(t *testing.T) {
	a := &ipc.Channel{ID: "A", ChannelID: "01"}
	b := &ipc.Channel{ID: "B", ChannelID: "02"}
	c := &ipc.Channel{ID: "C", ChannelID: "03"}
	d := &ipc.Channel{ID: "D", ChannelID: "04"}
	old := []*ipc.Channel{a, b, c, d}
	// 删除 A，同时在页外新增未知通道。不能把已删除的 A 补回旧页尾。
	got := mergeChannelPage([]*ipc.Channel{b, c}, old, 4)
	if len(got) != 3 || got[0] != b || got[1] != c || got[2] != d {
		t.Fatal("首页删除与页外新增同时发生时回退不正确")
	}
	// B、C 排序字段相同，查询返回顺序互换，B 仍需保留一次。
	c.ChannelID = b.ChannelID
	got = mergeChannelPage([]*ipc.Channel{a, c}, old, 4)
	if len(got) != 4 || got[0] != a || got[1] != c || got[2] != b || got[3] != d {
		t.Fatal("排序相同时页尾缺失或重复")
	}
}

func TestSOAPFallbackPageGrowth(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must(err)
	conn, err := db.DB()
	must(err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	devices := ipc.NewCore(ipcdb.NewDB(db).AutoMigrate(true), uniqueid.Core{}, nil)
	nodes := sms.NewCore(smsdb.NewDB(db).AutoMigrate(true))
	t.Cleanup(nodes.Close)
	must(db.Create(&sms.MediaServer{ID: "local", IP: "192.0.2.1", Ports: sms.MediaServerPorts{RTSP: 8554}}).Error)
	must(db.Create(&ipc.Device{ID: "dev", DeviceID: "dev", Type: ipc.TypeOnvif, IsOnline: true}).Error)
	const seed = `WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<10001)
		INSERT INTO channels(id,did,channel_id,type,name,is_online)
		SELECT ? || printf('%05d',n),'dev',printf('ch%05d',n),'ONVIF','前门',1 FROM seq`
	must(db.Exec(seed, "old").Error)
	cfg := conf.DefaultConfig()
	p := NewStreamProvider(devices, nodes, &cfg)
	fail := false
	must(db.Callback().Query().Before("gorm:query").Register("test:page_error", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "channels" {
			tx.AddError(errors.New("channel query failed"))
		}
	}))
	if len(p.ListStreamProfiles()) != 10001 {
		t.Fatal("首次目录不完整")
	}
	// 新通道插入页首，原来的第 10000 项移出排障页。
	must(db.Create(&ipc.Channel{ID: "first", DID: "dev", ChannelID: "ch00000", Type: ipc.TypeOnvif, IsOnline: true}).Error)
	if page := p.ProfileSnapshot(); len(page) != 10000 || page[0].Token != "first" || page[9999].Token != "old09999" {
		t.Fatal("排障页范围不符")
	}
	fail = true
	profiles := p.ListStreamProfiles()
	if len(profiles) != 10002 || profiles[10000].Token != "old10000" || profiles[10001].Token != "old10001" || p.GetStreamURI("old10000", "") == "" {
		t.Errorf("页首插入后遗漏页外通道，共 %d 项", len(profiles))
	}
	fail = false
	if len(p.ListStreamProfiles()) != 10002 {
		t.Fatal("恢复读取后目录不完整")
	}
	// 先成功读到空目录，再建立一批完全不同的通道。旧页尾不得复活。
	must(db.Exec("DELETE FROM channels").Error)
	if len(p.ProfileSnapshot()) != 0 {
		t.Fatal("排障页未清空")
	}
	must(db.Exec(seed, "new").Error)
	if page := p.ProfileSnapshot(); len(page) != 10000 || page[9999].Token != "new10000" {
		t.Fatal("新目录排障页范围不符")
	}
	fail = true
	profiles = p.ListStreamProfiles()
	if len(profiles) != 10000 || p.GetStreamURI("old10001", "") != "" {
		t.Errorf("已确认清空的旧目录复现，共 %d 项", len(profiles))
	}
	fail = false
	if profiles = p.ListStreamProfiles(); len(profiles) != 10001 || profiles[10000].Token != "new10001" {
		t.Fatal("新目录恢复失败")
	}
}
