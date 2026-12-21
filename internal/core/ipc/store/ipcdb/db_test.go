package ipcdb

import (
	"github.com/icedeng/VisionNexus/internal/data/dbtest"
	"testing"
)

// 禁止在关闭自动迁移的启动路径上查询或建表。
func TestDisabledMigrationDoesNotTouchDatabase(t *testing.T) {
	db, _ := dbtest.Open(t)
	if NewDB(db).AutoMigrate(false).db != db {
		t.Fatal("连接发生变化")
	}
}
