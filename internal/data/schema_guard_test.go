package data

import (
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/ixugo/goddd/domain/version"
	"gorm.io/gorm"
)

func TestSchemaGuardRefusesBeforeMigration(t *testing.T) {
	t.Setenv("VISIONNEXUS_SCHEMA_GUARD", SchemaVersion)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err := NewVersionCore(db); err == nil || !strings.Contains(err.Error(), "阻止自动迁移") || db.Migrator().HasTable("versions") {
		t.Fatal("空库不应被初始化", err)
	}
	if err := db.AutoMigrate(&version.Version{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&version.Version{Version: "0.0.40"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := NewVersionCore(db); err == nil || !strings.Contains(err.Error(), "阻止自动迁移") {
		t.Fatal("未拒绝结构漂移", err)
	}
	if v, err := CheckVersion(db); err != nil || v != "0.0.40" || db.Migrator().HasTable("devices") {
		t.Fatal("保护模式下发生了数据库变更", v, err)
	}
}
