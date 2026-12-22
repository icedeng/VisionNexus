package main

import (
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	driver "github.com/go-sql-driver/mysql"
	"github.com/icedeng/VisionNexus/internal/core/capture"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/event/store/eventdb"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/recording/store/recordingdb"
	"github.com/icedeng/VisionNexus/internal/core/sms/store/smsdb"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/icedeng/VisionNexus/internal/transport"
	"github.com/ixugo/goddd/domain/version"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 使用独立临时 schema，不连接生产库；真实验证 JSONB、时间、布尔值、序列和原子回滚。
func TestPostgresMigration(t *testing.T) {
	dsn := os.Getenv("VISIONNEXUS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("需要独立测试 PostgreSQL 的 VISIONNEXUS_TEST_POSTGRES_DSN")
	}
	options := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	db, err := gorm.Open(postgres.Open(dsn), options)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	schema := "migration_test_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := db.Exec("CREATE SCHEMA " + quote(schema)).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP SCHEMA " + quote(schema) + " CASCADE")
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// GORM 的 TimeZone 检测使用原始 URL，不对斜杠做额外百分号编码。
	originalQuery := u.RawQuery
	u.RawQuery = originalQuery + "&search_path=" + url.QueryEscape(schema)
	target := u.String()
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	src, err := gorm.Open(sqlite.Open(snapshot), options)
	if err != nil {
		t.Fatal(err)
	}
	sourceDB, _ := src.DB()
	defer sourceDB.Close()
	if err := src.AutoMigrate(new(ipc.Device), new(ipc.DeviceHistoryRecord)); err != nil {
		t.Fatal(err)
	}
	confirmed := false
	device := ipc.Device{ID: "test-device", DeviceID: "50010700001110000001", IsOnline: true,
		Ext: ipc.DeviceExt{GBRegisterCallID: "private-register-state", GBRegistrationClosed: &confirmed}}
	if err := src.Create(&device).Error; err != nil {
		t.Fatal(err)
	}
	record := ipc.DeviceHistoryRecord{ID: 41, DeviceID: device.DeviceID, Kind: ipc.DeviceHistoryHeartbeat,
		RecordedAt: orm.Time{Time: time.Now()}, Address: "udp://127.0.0.1:5060", Status: "OK"}
	if err := src.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), snapshot, target, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), snapshot, target, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), snapshot, target, false, io.Discard); err == nil || !strings.Contains(err.Error(), "已有表") {
		t.Fatalf("重复迁移未拒绝: %v", err)
	}
	dst, err := gorm.Open(postgres.Open(target), options)
	if err != nil {
		t.Fatal(err)
	}
	targetDB, _ := dst.DB()
	defer targetDB.Close()
	var actual ipc.Device
	if err := dst.First(&actual, "id=?", device.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !actual.IsOnline || actual.Ext.GBRegisterCallID != device.Ext.GBRegisterCallID {
		t.Fatal("注册私有状态或布尔字段丢失")
	}
	record.ID = 0
	if err := dst.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	if record.ID <= 41 {
		t.Fatal("序列未推进")
	}
	// 在另一个空 schema 中注入坏时间，确认表结构和已插入数据一起回滚。
	broken := schema + "_broken"
	if err := db.Exec("CREATE SCHEMA " + quote(broken)).Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP SCHEMA " + quote(broken) + " CASCADE")
	u.RawQuery = originalQuery + "&search_path=" + url.QueryEscape(broken)
	if err := src.Exec("UPDATE device_history_records SET recorded_at='invalid-time'").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrate(context.Background(), snapshot, u.String(), false, io.Discard); err == nil {
		t.Fatal("坏时间未拒绝")
	}
	var count int64
	db.Raw("SELECT count(*) FROM pg_tables WHERE schemaname=?", broken).Scan(&count)
	if count != 0 {
		t.Fatal("失败迁移留下了部分表")
	}
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func migrate(ctx context.Context, source, dsn string, check bool, out io.Writer) error {
	d, e := data.SourceDialector(dsn)
	if e != nil {
		return e
	}
	return run(ctx, source, "", d, check, out)
}

func testTarget(t *testing.T, kind string) (string, gorm.Dialector) {
	t.Helper()
	dsn := os.Getenv("VISIONNEXUS_TEST_" + strings.ToUpper(kind) + "_DSN")
	if kind == "sqlite" {
		dsn = filepath.Join(t.TempDir(), "visionnexus.db")
	} else if dsn == "" {
		t.Skip("需要隔离测试库")
	}
	openAdmin := func(raw string) *gorm.DB {
		t.Helper()
		d, e := data.SourceDialector(raw)
		if e != nil || d.Name() != kind {
			t.Fatal("invalid test driver")
		}
		db, close, e := open(context.Background(), d)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(close)
		return db
	}
	name := "visionnexus_schema_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if kind != "sqlite" {
		admin := openAdmin(dsn)
		if kind == "postgres" {
			if e := admin.Exec("CREATE SCHEMA " + name).Error; e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { admin.Exec("DROP SCHEMA " + name + " CASCADE") })
			u, _ := url.Parse(dsn)
			q := u.Query()
			q.Set("search_path", name)
			u.RawQuery = q.Encode()
			dsn = u.String()
		} else {
			if e := admin.Exec("CREATE DATABASE " + name).Error; e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { admin.Exec("DROP DATABASE " + name) })
			raw, _ := data.NormalizeMySQLDSN(dsn)
			c, _ := driver.ParseDSN(raw)
			c.DBName = name
			dsn = "mysql:" + c.FormatDSN()
		}
	}
	if kind == "sqlite" {
		return dsn, sqlite.Open(dsn)
	}
	d, e := data.SourceDialector(dsn)
	if e != nil {
		t.Fatal(e)
	}
	return dsn, d
}
func TestSchema(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			_, d := testTarget(t, kind)
			db, close, e := open(t.Context(), d)
			if e != nil {
				t.Fatal(e)
			}
			defer close()
			for i := 0; i < 2; i++ {
				if _, err := data.NewVersionCore(db); err != nil {
					t.Fatal(err)
				}
			}
			var n int64
			if err := db.Model(&version.Version{}).Count(&n).Error; err != nil || n != 1 {
				t.Fatal("version was not recorded exactly once", err)
			}
			if err := db.Model(&version.Version{}).Where("version = ?", data.SchemaVersion).Update("version", "0.0.36").Error; err != nil {
				t.Fatal(err)
			}
			if _, err := data.NewVersionCore(db); err != nil {
				t.Fatal("upgrade", err)
			}
			checkBusinessQueries(t, db)
			checkIPCRetention(t, db)
			if err := db.Create(&version.Version{Version: "99.0.0"}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := data.NewVersionCore(db); err == nil {
				t.Fatal("downgrade accepted")
			}
		})
	}
}

func TestCleanupUpgrade(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			_, d := testTarget(t, kind)
			db, closeDB, err := open(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			defer closeDB()
			checkCleanupUpgrade(t, db)
		})
	}
}

func checkCleanupUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(data.MigrateSchema(db))
	must(db.Create(&version.Version{Version: "0.0.39"}).Error)
	must(db.Exec("CREATE TABLE stream_pushs (id integer)").Error)
	must(db.Exec("CREATE TABLE stream_proxys (id integer)").Error)
	must(db.Exec("INSERT INTO stream_pushs VALUES (1)").Error)
	devices := []ipc.Device{
		{ID: "mp1", DeviceID: "mp1", Type: ipc.TypeRTMP, Channels: 99},
		{ID: "sp1", DeviceID: "sp1", Type: ipc.TypeRTSP, Channels: 4},
		{ID: "gb1", DeviceID: "gb1", Type: ipc.TypeGB28181, Channels: 7},
		{ID: "on1", DeviceID: "on1", Type: ipc.TypeOnvif, Channels: 8},
	}
	must(db.Create(&devices).Error)
	must(db.Create(&ipc.Channel{ID: "mp2", DID: "mp1", Type: ipc.TypeRTMP, App: "live", Stream: "keep"}).Error)
	states := []string{"succeeded", "failed", "queued", "running", "deleting"}
	for _, state := range states {
		must(db.Create(&capture.Record{ID: state, State: state, Name: "keep", RequestURL: "rtsp://example.invalid/stream"}).Error)
	}
	for range 2 {
		_, err := data.NewVersionCore(db)
		must(err)
	}
	for _, name := range data.LegacyStreamTables() {
		if db.Migrator().HasTable(name) {
			t.Fatalf("旧表 %s 残留", name)
		}
	}
	for i, want := range []int{1, 0, 7, 8} {
		var row ipc.Device
		must(db.First(&row, "id = ?", devices[i].ID).Error)
		if row.Channels != want {
			t.Fatalf("%s 通道数 %d，预期 %d", row.ID, row.Channels, want)
		}
	}
	for _, state := range states {
		var row capture.Record
		must(db.First(&row, "id = ?", state).Error)
		if row.State != state || row.Name != "keep" || (row.RequestURL == "") != (state == "succeeded" || state == "failed") {
			t.Fatalf("抓拍 %s 清理范围错误", state)
		}
	}
}

func TestRoundTrip(t *testing.T) {
	// 让 UTC 环境也能检出 SQLite 按本地日期查询时的跨年偏移。
	previousLocation := time.Local
	time.Local = time.FixedZone("CST", 8*3600)
	t.Cleanup(func() { time.Local = previousLocation })
	for _, chain := range [][]string{{"postgres", "sqlite"}, {"mysql", "sqlite"}, {"mysql", "postgres", "sqlite"}, {"postgres", "mysql", "sqlite"}} {
		t.Run(strings.Join(chain, "_"), func(t *testing.T) {
			for _, kind := range chain {
				if kind != "sqlite" && os.Getenv("VISIONNEXUS_TEST_"+strings.ToUpper(kind)+"_DSN") == "" {
					t.Skip("需要隔离测试库 " + kind)
				}
			}
			path, d := testTarget(t, "sqlite")
			db, close, err := open(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			defer close()
			if _, err := data.NewVersionCore(db); err != nil {
				t.Fatal(err)
			}
			when := time.Date(2026, 12, 18, 8, 7, 6, 123456000, time.FixedZone("CST", 8*3600))
			device := ipc.Device{ID: "caseA", DeviceID: "50010700001110000001", Name: "入口摄像机", IsOnline: true, Ext: ipc.DeviceExt{GBRegisterCallID: "private-state"}}
			if err := db.Create(&device).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&event.Event{ID: 41, DID: device.ID, StartedAt: orm.Time{Time: when}, Score: 0.85}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&event.Action{EventID: 41, Note: "关联记录"}).Error; err != nil {
				t.Fatal(err)
			}
			terminal := transport.Terminal{SIM: "013000000012", Name: "测试车辆", Serial: "JT001", Digest: strings.Repeat("a", 64),
				Channels: 4, ACC: true, Positioned: true, Latitude: 30.123456, Longitude: 104.123456, LastSeen: when.Unix()}
			request := transport.Registration{SIM: terminal.SIM, Serial: terminal.Serial, RequestID: "req1", State: "pending",
				Peer: "192.0.2.8", RequestedAt: when.Unix(), ExpiresAt: when.Add(10 * time.Minute).Unix()}
			access := transport.AccessEvent{ID: 71, SIM: "013000000013", At: when.Unix(), Stage: "register", Unknown: true, Reason: "未建档"}
			midnight := time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local)
			video := recording.Recording{CID: "cross", StartedAt: orm.Time{Time: midnight.Add(-time.Minute)}, EndedAt: orm.Time{Time: midnight.Add(time.Minute)}, Duration: 120}
			if err := db.AutoMigrate(transport.Models()...); err != nil {
				t.Fatal(err)
			}
			if err := db.Exec("CREATE TABLE stream_proxys (id integer)").Error; err != nil {
				t.Fatal(err)
			}
			snapshot := capture.Record{ID: "snap", State: "succeeded", RequestURL: "rtsp://example.invalid/camera"}
			point := transport.Position{ID: 91, SIM: terminal.SIM, Serial: terminal.Serial, PositionAt: when.Unix(), ReceivedAt: when.Unix(), Latitude: terminal.Latitude, Positioned: true, Alarm: "80000000", NewAlarm: 1 << 31, Pending: true}
			sub := event.ONVIFSubscription{DID: device.ID, Generation: "test-generation"}
			policy := event.Policy{DID: device.ID, Record: true, PreSeconds: 10}
			for _, row := range []any{&terminal, &request, &access, &video, &snapshot, &point, &sub, &policy} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			close()
			source := ""
			for _, kind := range chain {
				dsn, target := testTarget(t, kind)
				for _, check := range []bool{false, true} {
					if err := run(t.Context(), path, source, target, check, io.Discard); err != nil {
						t.Fatalf("target %s check=%v: %v", kind, check, err)
					}
				}
				dst, closeDst, err := open(t.Context(), target)
				if err != nil {
					t.Fatal(err)
				}
				defer closeDst()
				var gotSnapshot capture.Record
				if err := dst.First(&gotSnapshot, "id = ?", snapshot.ID).Error; err != nil || gotSnapshot.RequestURL != "" || gotSnapshot.State != snapshot.State {
					t.Fatalf("%s 已完成抓拍仍有临时地址或状态丢失: %v", kind, err)
				}
				var actual ipc.Device
				var ev event.Event
				if err := dst.First(&actual, "id=?", device.ID).Error; err != nil || actual.Name != device.Name || !actual.IsOnline || actual.Ext.GBRegisterCallID != device.Ext.GBRegisterCallID {
					t.Fatalf("%s device mismatch: %v", kind, err)
				}
				if err := dst.First(&ev, 41).Error; err != nil || !ev.StartedAt.Equal(when) || ev.Score != 0.85 {
					t.Fatalf("%s event mismatch: %v", kind, err)
				}
				var gotPoint transport.Position
				var gotSub event.ONVIFSubscription
				var gotPolicy event.Policy
				if err := dst.First(&gotPoint, point.ID).Error; err != nil || gotPoint != point {
					t.Fatalf("%s 轨迹或待投递报警不一致: %v", kind, err)
				}
				if err := dst.First(&gotSub, "did = ?", sub.DID).Error; err != nil || gotSub != sub {
					t.Fatalf("%s ONVIF 订阅不一致: %v", kind, err)
				}
				if err := dst.First(&gotPolicy, "did = ?", policy.DID).Error; err != nil || !gotPolicy.Record || gotPolicy.PreSeconds != policy.PreSeconds {
					t.Fatalf("%s 预录策略不一致: %v", kind, err)
				}
				var gotTerminal transport.Terminal
				var gotRequest transport.Registration
				var gotAccess transport.AccessEvent
				if err := dst.First(&gotTerminal, "sim = ?", terminal.SIM).Error; err != nil || gotTerminal != terminal {
					t.Fatalf("%s 终端档案或鉴权摘要不一致: %v", kind, err)
				}
				if err := dst.First(&gotRequest, "sim = ?", request.SIM).Error; err != nil || gotRequest != request {
					t.Fatalf("%s 申请状态或到期时间不一致: %v", kind, err)
				}
				if err := dst.First(&gotAccess, access.ID).Error; err != nil || gotAccess != access {
					t.Fatalf("%s 接入日志不一致: %v", kind, err)
				}
				stats, err := recording.NewCore(recordingdb.NewDB(dst)).GetMonthlyStats(t.Context(), &recording.MonthlyStatsInput{CID: video.CID, Year: 2027, Month: 1})
				if err != nil || stats.HasVideo != "1"+strings.Repeat("0", 30) {
					t.Fatalf("%s 迁移后跨年录像月历不一致: %v %v", kind, stats, err)
				}
				if kind == "sqlite" {
					if err := dst.Model(&gotTerminal).Update("digest", "").Error; err != nil {
						t.Fatal(err)
					}
					if err := run(t.Context(), path, source, target, true, io.Discard); err == nil || !strings.Contains(err.Error(), "jt_terminals") {
						t.Fatalf("只读核对未识别终端档案差异: %v", err)
					}
				}
				newAccess := transport.AccessEvent{Stage: "review", SIM: terminal.SIM}
				if err := dst.Create(&newAccess).Error; err != nil || newAccess.ID <= access.ID {
					t.Fatalf("%s 部标日志自增主键未推进: %v", kind, err)
				}
				next := event.Event{DID: device.ID}
				if err := dst.Create(&next).Error; err != nil || next.ID <= 41 {
					t.Fatalf("%s auto ID: %v", kind, err)
				}
				closeDst()
				path = ""
				source = dsn
			}
		})
	}
}

func checkBusinessQueries(t *testing.T, db *gorm.DB) {
	t.Helper()
	dev := ipc.Device{ID: "a", Name: "入口", DeviceID: "device-a"}
	if e := db.Create(&dev).Error; e != nil {
		t.Fatal(e)
	}
	ev := event.Event{DID: dev.ID}
	if e := db.Create(&ev).Error; e != nil {
		t.Fatal(e)
	}
	items, n, err := event.NewCore(eventdb.NewDB(db), nil).ListEvents(t.Context(), &event.FindEventInput{Key: "入口"})
	if err != nil || n != 1 || len(items) != 1 {
		t.Fatalf("event search: %v count %d", err, n)
	}
	if err := event.NewWorkflow(db).FillNames(t.Context(), items); err != nil || items[0].DeviceName != "入口" {
		t.Fatal("event names", err)
	}
	if err := db.Create(&ipc.Channel{ID: "ch", Config: ipc.StreamConfig{MediaServerID: "zlm"}}).Error; err != nil {
		t.Fatal(err)
	}
	if n, _, err := smsdb.NewMediaServer(db).MediaServerUsage(t.Context(), "zlm"); err != nil || n != 1 {
		t.Fatal("media server", n, err)
	}
	s := op.Service{DB: db}
	p := op.Principal{App: op.App{ID: "example"}}
	if _, err := s.Begin(p, "read", "test", "fingerprint"); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(p, "read", "test", "example-id"); err != nil {
		t.Fatal(err)
	}
	if id, err := s.Begin(p, "read", "test", "fingerprint"); err != nil || id != "example-id" {
		t.Fatal("idempotency", id, err)
	}
}

// 用实际数据库执行容量裁剪，覆盖只带 OFFSET 的查询在 MySQL 上无法执行的情况。
func checkIPCRetention(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-time.Minute)
	t.Run("task_state", func(t *testing.T) {
		store := ipc.NewGBTaskStateStore(db)
		for _, r := range []ipc.GBTaskStateRecord{
			{Kind: "rtp_download", DeviceID: "a", SessionID: "older", UpdatedAt: orm.Time{Time: old}},
			{Kind: "rtp_download", DeviceID: "a", SessionID: "newer", UpdatedAt: orm.Time{Time: now}},
			{Kind: "snapshot", DeviceID: "a", SessionID: "other", UpdatedAt: orm.Time{Time: old}},
		} {
			if err := store.Save(ctx, &r); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Cleanup(ctx, "rtp_download", time.Time{}, 1); err != nil {
			t.Fatal(err)
		}
		rows, err := store.List(ctx, "rtp_download", 2)
		if err != nil || len(rows) != 1 || rows[0].SessionID != "newer" {
			t.Fatalf("任务裁剪错误 %v %v", rows, err)
		}
		if _, ok, err := store.Load(ctx, "snapshot", "a", "other"); err != nil || !ok {
			t.Fatalf("其他任务丢失 %v", err)
		}
	})
	t.Run("cascade_route", func(t *testing.T) {
		store := ipc.NewGBCascadeTaskRouteStore(db)
		for _, id := range []string{"first", "second"} {
			r := &ipc.GBCascadeTaskRouteRecord{
				Kind: "upgrade", PlatformName: "test", DownstreamDeviceID: "a", DownstreamSessionID: id,
				ExposedID: "b", UpstreamSessionID: id, UpdatedAt: orm.Time{Time: now},
			}
			if err := store.Save(ctx, r); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Cleanup(ctx, time.Time{}, 1); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := store.LoadDownstream(ctx, "upgrade", "a", "first"); err != nil || ok {
			t.Fatalf("旧路由未裁剪 %v", err)
		}
		if _, ok, err := store.LoadUpstream(ctx, "upgrade", "test", "b", "second"); err != nil || !ok {
			t.Fatalf("新路由丢失 %v", err)
		}
	})
	t.Run("device_history", func(t *testing.T) {
		store := ipc.NewDeviceHistoryStore(db, ipc.DeviceHistoryConfig{MaxRecords: 1}, false)
		for _, r := range []struct {
			device, kind string
			at           time.Time
		}{
			{"a", ipc.DeviceHistoryRegister, old}, {"b", ipc.DeviceHistoryHeartbeat, old},
			{"a", ipc.DeviceHistoryHeartbeat, old}, {"a", ipc.DeviceHistoryHeartbeat, now},
		} {
			if err := store.Record(ctx, r.device, r.kind, "", "OK", r.at); err != nil {
				t.Fatal(err)
			}
		}
		var rows []ipc.DeviceHistoryRecord
		if err := db.Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 3 || rows[0].Kind != ipc.DeviceHistoryRegister || rows[1].DeviceID != "b" || !rows[2].RecordedAt.Time.Equal(now) || rows[2].IntervalSeconds != 60 {
			t.Fatalf("历史归属或时间错误 %+v", rows)
		}
	})
}

func TestFailedImport(t *testing.T) {
	for _, kind := range []string{"sqlite", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			sourceKind := "sqlite"
			if kind == "sqlite" {
				sourceKind = "postgres"
			}
			raw, d := testTarget(t, sourceKind)
			src, close, err := open(t.Context(), d)
			if err != nil {
				t.Fatal(err)
			}
			defer close()
			if err := src.AutoMigrate(&ipc.Device{}, &ipc.Channel{}); err != nil {
				t.Fatal(err)
			}
			if err := src.Create(&ipc.Device{ID: "a", DeviceID: "a"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := src.Exec("ALTER TABLE channels ADD COLUMN unknown_field TEXT").Error; err != nil {
				t.Fatal(err)
			}
			path, dsn := "", raw
			if sourceKind == "sqlite" {
				path, dsn = raw, ""
			}
			_, target := testTarget(t, kind)
			if err := run(t.Context(), path, dsn, target, false, io.Discard); err == nil || !strings.Contains(err.Error(), "unknown_field") {
				t.Fatalf("missing field: %v", err)
			}
			dst, stop, err := open(t.Context(), target)
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			if kind == "sqlite" {
				if tables, err := tableNames(dst); err != nil || len(tables) != 0 {
					t.Fatal("SQLite DDL rollback", err)
				}
			} else {
				var count int64
				if err := dst.Model(&ipc.Device{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatal("MySQL rollback", err)
				}
			}
			if err := src.Exec("CREATE TABLE unregistered (id integer)").Error; err != nil {
				t.Fatal(err)
			}
			if err := run(t.Context(), path, dsn, target, false, io.Discard); err == nil || !strings.Contains(err.Error(), "unregistered") {
				t.Fatal("unknown table", err)
			}
		})
	}
}
