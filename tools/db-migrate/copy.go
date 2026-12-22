package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/data"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// 直接读取数据库列，避免模型的 JSON 序列化隐藏注册状态、密钥等字段。
func copyTable(source, tx *gorm.DB, table string, model any, check bool, out io.Writer) error {
	stmt := &gorm.Statement{DB: tx}
	if err := stmt.Parse(model); err != nil {
		return err
	}
	rows, err := source.Table(table).Rows()
	if err != nil {
		return errors.New("无法读取源表")
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return err
	}
	kinds := make(map[string]string, len(names))
	columns := make([]clause.Column, 0, len(names))
	var kept []string
	for _, name := range names {
		if table == "sightcore_bindings" && (name == "legacy_enabled" || name == "legacy_stopped") {
			continue
		}
		kept = append(kept, name)
		columns = append(columns, clause.Column{Name: name})
		field := stmt.Schema.FieldsByDBName[name]
		if field == nil {
			return fmt.Errorf("目标缺少列 %s，拒绝丢弃字段", name)
		}
		kinds[name] = string(field.DataType)
		if field.DataType == schema.Float && field.Size == 32 {
			kinds[name] = "float32"
		}
	}
	// 按摘要计数，重复行也必须一致。两侧均流式读取，避免保留整表内容。
	hashes := map[string]int{}
	count := 0
	localRecording := tx.Name() == "sqlite" && table == "recordings"
	for rows.Next() {
		record, hash, err := readRow(rows, names, kinds, table)
		if err != nil {
			return err
		}
		hashes[hash]++
		count++
		if !check {
			// SQLite 按文本比较录像时间，写入格式要与本地录制和查询参数一致。
			// 校验仍按 UTC 比较同一时刻。
			if localRecording {
				for _, name := range []string{"started_at", "ended_at"} {
					if at, ok := record[name].(time.Time); ok {
						record[name] = at.Local()
					}
				}
			}
			if err := tx.Table(table).Create(record).Error; err != nil {
				return fmt.Errorf("第 %d 行写入失败，请检查字段类型、长度和唯一性", count)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return errors.New("读取源表失败")
	}
	imported, err := tx.Table(table).Clauses(clause.Select{Columns: columns}).Rows()
	if err != nil {
		return errors.New("读取目标表失败")
	}
	defer imported.Close()
	actual := 0
	for imported.Next() {
		_, hash, err := readRow(imported, kept, kinds, "")
		if err != nil {
			return err
		}
		actual++
		if hashes[hash] <= 0 {
			return fmt.Errorf("逐行内容校验失败，目标第 %d 行无匹配记录", actual)
		}
		hashes[hash]--
	}
	if imported.Err() != nil || actual != count {
		return fmt.Errorf("逐行内容校验失败（源 %d 行，目标 %d 行）", count, actual)
	}
	if !check && tx.Name() == "postgres" {
		for _, field := range stmt.Schema.Fields {
			if !field.AutoIncrement || field.DBName == "" {
				continue
			}
			name := field.DBName
			var sequence sql.NullString
			if err := tx.Raw("SELECT pg_get_serial_sequence(?, ?)", stmt.Quote(table), name).Row().Scan(&sequence); err != nil {
				return err
			}
			if sequence.Valid {
				statement := "SELECT setval(?::regclass, GREATEST(COALESCE(MAX(" + stmt.Quote(name) + "), 0), 1), COUNT(*) > 0) FROM " + stmt.Quote(table)
				if err := tx.Exec(statement, sequence.String).Error; err != nil {
					return err
				}
			}
		}
	}
	fmt.Fprintf(out, "VERIFIED %s rows=%d\n", table, count)
	return nil
}

func readRow(rows *sql.Rows, names []string, kinds map[string]string, sourceTable string) (map[string]any, string, error) {
	values := make([]any, len(names))
	ptrs := make([]any, len(names))
	for i := range values {
		ptrs[i] = &values[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return nil, "", errors.New("无法读取行内容")
	}
	record := make(map[string]any, len(names))
	for i, name := range names {
		if _, keep := kinds[name]; !keep {
			continue
		}
		value, err := normalize(values[i], kinds[name])
		if err != nil {
			return nil, "", fmt.Errorf("列 %s: %w", name, err)
		}
		record[name] = value
	}
	// 只转换源行，目标行按实际存储内容核对，避免旧状态被重新带回。
	switch sourceTable {
	case "channel_captures":
		if url, ok := record["request_url"].(string); ok && url != "" && (record["state"] == "succeeded" || record["state"] == "failed") {
			record["request_url"] = ""
		}
	case "devices", "channels":
		if raw, ok := record["ext"].(string); ok {
			cleaned, err := data.CleanDeviceExt(raw)
			if err != nil {
				return nil, "", err
			}
			record["ext"] = cleaned
		}
	case "sightcore_bindings":
		if record["deleted_at"] == nil && (record["mode"] == "legacy" || record["mode"] == "legacy_start_pending") {
			record["mode"] = "review_required"
		}
	}
	hash, err := hashRecord(record, kinds)
	return record, hash, err
}

func normalize(value any, kind string) (any, error) {
	if value == nil {
		return nil, nil
	}
	if bytes, ok := value.([]byte); ok {
		value = string(bytes)
	}
	switch kind {
	case "float32", "float":
		if text, ok := value.(string); ok {
			n, e := strconv.ParseFloat(text, 64)
			if e != nil {
				return nil, errors.New("非法浮点数")
			}
			value = n
		}
		if v, ok := value.(float64); ok && kind == "float32" {
			return float32(v), nil
		}
	case "bool":
		switch v := value.(type) {
		case bool:
			return v, nil
		case int64:
			if v == 0 || v == 1 {
				return v == 1, nil
			}
		}
		return nil, fmt.Errorf("非法布尔值")
	case "time":
		if v, ok := value.(time.Time); ok {
			return v.UTC().Truncate(time.Microsecond), nil
		}
		if v, ok := value.(string); ok {
			for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999 -0700 MST", "2006-01-02 15:04:05.999999999"} {
				if parsed, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
					return parsed.UTC().Truncate(time.Microsecond), nil
				}
			}
		}
		return nil, fmt.Errorf("无法转换时间类型")
	}
	return value, nil
}

func hashRecord(record map[string]any, types map[string]string) (string, error) {
	canonical := make(map[string]any, len(record))
	for name, value := range record {
		v, err := normalize(value, types[name])
		if err != nil {
			return "", err
		}
		if types[name] == "jsonb" || types[name] == "json" {
			if text, ok := v.(string); ok {
				decoder := json.NewDecoder(strings.NewReader(text))
				decoder.UseNumber()
				if err := decoder.Decode(&v); err != nil || !json.Valid([]byte(text)) {
					return "", fmt.Errorf("非法 JSON 列 %s", name)
				}
			}
		}
		canonical[name] = v
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}
