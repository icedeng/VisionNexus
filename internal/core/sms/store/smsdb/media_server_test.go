package smsdb

import (
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data/dbtest"
	"gorm.io/gorm"
)

func TestMediaServerGet(t *testing.T) {
	db, expect := dbtest.Open(t)
	result := dbtest.Lookup(t, expect, "media_servers", NewMediaServer(db).Get)
	if result.ID != "jack" {
		t.Errorf("返回的主键为 %q", result.ID)
	}
}

// 模拟旧库没有 disabled 列，升级不得清空配置或将现有节点停用。
func TestMediaServerDisabledMigrationPreservesExistingNode(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	NewDB(db).AutoMigrate(true)
	if err := db.Migrator().DropColumn(&sms.MediaServer{}, "disabled"); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO media_servers (id, ip, secret) VALUES (?, ?, ?)", "local", "192.0.2.20", "existing-secret").Error; err != nil {
		t.Fatal(err)
	}
	NewDB(db).AutoMigrate(true)
	var node sms.MediaServer
	if err := db.First(&node, "id = ?", "local").Error; err != nil {
		t.Fatal(err)
	}
	if node.Disabled || node.IP != "192.0.2.20" || node.Secret != "existing-secret" {
		t.Fatal("migration changed existing node configuration")
	}
}
