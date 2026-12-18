package data

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// NormalizeMySQLDSN 统一管理服务与维护工具的MySQL输入；错误不回显连接凭据。
func NormalizeMySQLDSN(raw string) (string, error) {
	if strings.HasPrefix(raw, "mysql://") {
		u, e := url.Parse(raw)
		if e != nil || u.Hostname() == "" || u.User == nil || u.User.Username() == "" || u.Fragment != "" || strings.ContainsAny(u.User.Username(), ":@") || strings.TrimPrefix(u.Path, "/") == "" {
			return "", fmt.Errorf("MySQL URL格式错误")
		}
		cfg := mysqldriver.NewConfig()
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
		cfg.Net = "tcp"
		port := u.Port()
		if port == "" {
			port = "3306"
		}
		cfg.Addr = net.JoinHostPort(u.Hostname(), port)
		cfg.DBName = strings.TrimPrefix(u.Path, "/")
		cfg.ParseTime = true
		q := u.Query()
		q.Del("parseTime")
		if mode := q.Get("sslmode"); mode != "" {
			if mode != "disable" {
				return "", fmt.Errorf("MySQL请使用tls参数配置TLS")
			}
			q.Del("sslmode")
			q.Set("tls", "false")
		}
		result := cfg.FormatDSN()
		if len(q) > 0 {
			result += "&" + q.Encode()
		}
		if _, e = mysqldriver.ParseDSN(result); e != nil {
			return "", fmt.Errorf("MySQL连接参数格式错误")
		}
		return result, nil
	}
	raw = strings.TrimPrefix(raw, "mysql:")
	cfg, e := mysqldriver.ParseDSN(raw)
	if e != nil || cfg.DBName == "" {
		return "", fmt.Errorf("MySQL DSN格式错误")
	}
	cfg.ParseTime = true
	return cfg.FormatDSN(), nil
}

// 旧模型使用 jsonb 和 CURRENT_TIMESTAMP。按 MySQL 方言生成 DDL，避免改动生成的模型或影响已有 SQLite/PG 表。
type visionNexusMySQL struct{ *mysql.Dialector }
type mysqlSchema struct{ mysql.Migrator }

func mysqlDialector(dsn string) gorm.Dialector {
	precision := 6
	return visionNexusMySQL{mysql.New(mysql.Config{DSN: dsn, DefaultDatetimePrecision: &precision}).(*mysql.Dialector)}
}
func (d visionNexusMySQL) Migrator(db *gorm.DB) gorm.Migrator {
	return mysqlSchema{d.Dialector.Migrator(db).(mysql.Migrator)}
}
func (m mysqlSchema) FullDataTypeOf(field *schema.Field) clause.Expr {
	f := *field
	switch {
	case f.DataType == schema.String && f.Size == 0 && (f.TagSettings["UNIQUEINDEX"] != "" || f.TagSettings["INDEX"] != "" || f.PrimaryKey):
		f.Size = 191
	case f.DataType == schema.String && f.Size == 0 && f.DefaultValueInterface == "":
		// 未声明长度的业务正文与文件路径不能被驱动隐式限制为 191 字符。
		f.DataType = "longtext"
		f.DefaultValueInterface = nil
		f.DefaultValue = "('')"
	case f.DataType == "jsonb":
		f.DataType = "json"
		if f.DefaultValue == "'{}'" {
			f.DefaultValue = "('{}')"
		}
	case f.DataType == "text" && f.HasDefaultValue && (f.DefaultValueInterface == "" || f.DefaultValue == "''"):
		f.DefaultValueInterface = nil
		f.DefaultValue = "('')"
	case f.DataType == schema.Time && f.DefaultValue == "CURRENT_TIMESTAMP":
		f.DefaultValue = "CURRENT_TIMESTAMP(6)"
	}
	return m.Migrator.FullDataTypeOf(&f)
}

// mysql.Migrator 内部直接调用自身的 FullDataTypeOf；升级时也必须使用上面的方言规则。
func (m mysqlSchema) AddColumn(value any, name string) error {
	return m.Migrator.Migrator.AddColumn(value, name)
}

func (m mysqlSchema) AlterColumn(value any, name string) error {
	return m.RunWithValue(value, func(stmt *gorm.Statement) error {
		field := stmt.Schema.LookUpField(name)
		if field == nil {
			return fmt.Errorf("无法识别字段 %s", name)
		}
		return m.DB.Exec("ALTER TABLE ? MODIFY COLUMN ? ?", m.CurrentTable(stmt), clause.Column{Name: field.DBName}, m.FullDataTypeOf(field)).Error
	})
}
