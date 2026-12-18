// Package dbexpr 集中维护业务查询中不同数据库的 JSON 语法。
package dbexpr

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DeviceExtText 用于已将 devices 别名设为 d 的事件查询。
type DeviceExtText struct{}

func (DeviceExtText) GormValue(_ context.Context, db *gorm.DB) clause.Expr {
	if db.Name() == "mysql" {
		return gorm.Expr("CAST(d.ext AS CHAR CHARACTER SET utf8mb4)")
	}
	return gorm.Expr("CAST(d.ext AS TEXT)")
}

// ChannelMediaServer 将未设置节点的历史通道归属到 local。
func ChannelMediaServer(id string) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		field := "config ->> 'media_server_id'"
		if db.Name() == "mysql" {
			field = "config ->> '$.media_server_id'"
		}
		return db.Where("COALESCE(NULLIF(TRIM("+field+"), ''), 'local') = ?", id)
	}
}
