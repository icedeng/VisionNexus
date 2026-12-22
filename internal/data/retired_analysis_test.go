package data

import (
	"encoding/json"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/core/sightcore"
	"github.com/ixugo/goddd/domain/version"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRetiredAnalysisUpgrade(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(MigrateSchema(db))
	must(db.Create(&version.Version{Version: "0.0.37"}).Error)
	must(db.Exec("ALTER TABLE sightcore_bindings ADD COLUMN legacy_enabled numeric").Error)
	must(db.Exec("ALTER TABLE sightcore_bindings ADD COLUMN legacy_stopped numeric").Error)
	must(db.Create(&sightcore.Binding{ChannelID: "c", SourceID: "s", Mode: "sightcore", Fence: true, Revision: 7}).Error)
	must(db.Create(&sightcore.Binding{ChannelID: "old", SourceID: "other", Mode: "legacy_start_pending"}).Error)
	raw := `{"enabled_ai":true,"analysis_interval":2,"zones":[],"record_mode":"ai","gb_register_call_id":"private","vendor":{"zones":[9007199254740993]}}`
	must(db.Exec("INSERT INTO devices(id,ext,stream_mode) VALUES ('d',?,1)", []byte(raw)).Error)
	must(db.Exec("INSERT INTO channels(id,ext) VALUES ('c','invalid')").Error)
	if _, err := NewVersionCore(db); err == nil {
		t.Fatal("损坏的 JSON 应阻止升级")
	}
	v, err := CheckVersion(db)
	must(err)
	var got string
	must(db.Table("devices").Select("ext").Row().Scan(&got))
	if v != "0.0.37" || got != raw || !db.Migrator().HasColumn("sightcore_bindings", "legacy_enabled") {
		t.Fatal("升级失败后未回滚")
	}
	must(db.Exec("UPDATE channels SET ext = ? WHERE id='c'", raw).Error)
	_, err = NewVersionCore(db)
	must(err)
	must(migrateRetiredAnalysis(db))
	_, err = NewVersionCore(db)
	must(err)
	v, err = CheckVersion(db)
	must(err)
	if v != SchemaVersion || db.Migrator().HasColumn("sightcore_bindings", "legacy_enabled") || db.Migrator().HasColumn("sightcore_bindings", "legacy_stopped") {
		t.Fatal("旧列仍存在或结构版本未更新")
	}
	for _, table := range []string{"devices", "channels"} {
		must(db.Table(table).Select("ext").Row().Scan(&got))
		var fields map[string]json.RawMessage
		must(json.Unmarshal([]byte(got), &fields))
		if len(fields) != 3 || string(fields["vendor"]) != `{"zones":[9007199254740993]}` || string(fields["gb_register_call_id"]) != `"private"` || string(fields["record_mode"]) != `"always"` {
			t.Fatalf("%s: %s", table, got)
		}
	}
	var b sightcore.Binding
	must(db.First(&b, "channel_id = ?", "c").Error)
	if !b.Fence || b.Mode != "sightcore" || b.Revision != 7 || b.SourceID != "s" {
		t.Fatalf("绑定变化 %+v", b)
	}
	must(db.Table("sightcore_bindings").Select("mode").Where("channel_id = ?", "old").Row().Scan(&got))
	if got != "review_required" {
		t.Fatal(got)
	}
	if db.Create(&sightcore.Binding{ChannelID: "dup", SourceID: "s"}).Error == nil {
		t.Fatal("source_id 唯一索引丢失")
	}
}
