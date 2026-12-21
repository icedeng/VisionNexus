package main

import (
	"io"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

func TestCopyRetiredAnalysis(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	openDB := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(":memory:"))
		must(err)
		pool, err := db.DB()
		must(err)
		t.Cleanup(func() { pool.Close() })
		must(db.AutoMigrate(&ipc.Channel{}, &sightcore.Binding{}))
		return db
	}
	src, dst := openDB(), openDB()
	must(src.Exec("ALTER TABLE sightcore_bindings ADD COLUMN legacy_enabled numeric").Error)
	must(src.Create(&sightcore.Binding{ChannelID: "c", SourceID: "s", Mode: "legacy"}).Error)
	must(src.Exec(`INSERT INTO channels(id,ext) VALUES ('c','{"enabled_ai":true,"zones":[],"name":"kept"}')`).Error)
	for _, check := range []bool{false, true} {
		must(copyTable(src, dst, "sightcore_bindings", &sightcore.Binding{}, check, io.Discard))
		must(copyTable(src, dst, "channels", &ipc.Channel{}, check, io.Discard))
	}
	var mode, ext string
	must(dst.Table("sightcore_bindings").Select("mode").Row().Scan(&mode))
	must(dst.Table("channels").Select("ext").Row().Scan(&ext))
	if mode != "review_required" || ext != `{"name":"kept"}` {
		t.Fatalf("%s %s", mode, ext)
	}
	must(src.Exec("ALTER TABLE sightcore_bindings ADD COLUMN unknown_column text").Error)
	if copyTable(src, dst, "sightcore_bindings", &sightcore.Binding{}, true, io.Discard) == nil {
		t.Fatal("不能静默丢弃未知列")
	}
}
