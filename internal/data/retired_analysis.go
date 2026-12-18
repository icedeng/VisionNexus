package data

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// CleanDeviceExt 只转换设备和通道顶层配置。不能用公开模型重编码，否则会遗漏注册状态和厂商扩展。
func CleanDeviceExt(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return "", errors.New("无法解析设备或通道属性，请检查 ext 后重试")
	}
	before := len(fields)
	for _, key := range []string{"enabled_ai", "analysis_interval", "zones"} {
		delete(fields, key)
	}
	if string(fields["record_mode"]) == `"ai"` {
		// 旧版两种模式均在流上线时录制，不改变既有通道的录制开关。
		fields["record_mode"] = json.RawMessage(`"always"`)
	} else if before == len(fields) {
		return raw, nil
	}
	updated, err := json.Marshal(fields)
	return string(updated), err
}

func cleanExtRows(db *gorm.DB, table string) error {
	const limit = 200
	var after string
	for {
		var rows []struct {
			ID  string
			Ext *string
		}
		q := db.Table(table).Select("id, ext").Order("id").Limit(limit)
		if db.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if after != "" {
			q = q.Where("id > ?", after)
		}
		if err := q.Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if row.Ext == nil {
				continue
			}
			updated, err := CleanDeviceExt(*row.Ext)
			if err != nil {
				return fmt.Errorf("%s id=%s: %w", table, row.ID, err)
			}
			if updated == *row.Ext {
				continue
			}
			if err := db.Table(table).Where("id = ?", row.ID).UpdateColumn("ext", updated).Error; err != nil {
				return err
			}
		}
		if len(rows) < limit {
			return nil
		}
		after = rows[len(rows)-1].ID
	}
}

func migrateRetiredAnalysis(db *gorm.DB) error {
	// MySQL 的 DDL 会隐式提交。先原子完成数据转换，再按现存列执行可重试的 DDL。
	clean := func(tx *gorm.DB) error {
		for _, table := range []string{"devices", "channels"} {
			if err := cleanExtRows(tx, table); err != nil {
				return err
			}
		}
		return tx.Table("sightcore_bindings").Where("mode IN ? AND deleted_at IS NULL", []string{"legacy", "legacy_start_pending"}).UpdateColumn("mode", "review_required").Error
	}
	if db.Name() == "mysql" {
		if err := db.Transaction(clean); err != nil {
			return err
		}
	} else if err := clean(db); err != nil {
		return err
	}

	rows, err := db.Table("sightcore_bindings").Limit(0).Rows()
	if err != nil {
		return err
	}
	names, err := rows.Columns()
	rows.Close()
	if err != nil {
		return err
	}
	// 使用原生 DROP COLUMN，避免 SQLite 重建表时丢失索引。列名只取下方固定清单。
	for _, name := range []string{"legacy_enabled", "legacy_stopped"} {
		if slices.Contains(names, name) {
			if err := db.Exec("ALTER TABLE sightcore_bindings DROP COLUMN " + name).Error; err != nil {
				return fmt.Errorf("移除旧分析列 %s 失败: %w", name, err)
			}
		}
	}
	return nil
}
