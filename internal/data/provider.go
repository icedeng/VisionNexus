package data

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	driver "github.com/go-sql-driver/mysql"
	"github.com/google/wire"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/system"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var ProviderSet = wire.NewSet(SetupDB)

func SetupDB(c *conf.Bootstrap) (*gorm.DB, error) {
	cfg := c.Data.Database
	dial, err := resolveDatabase(&cfg, false)
	if err != nil {
		return nil, err
	}
	if env("VISIONNEXUS_SCHEMA_GUARD") != "" {
		if d, ok := dial.(*sqlite.Dialector); ok {
			if info, e := os.Stat(d.DSN); e != nil || !info.Mode().IsRegular() {
				return nil, errors.New("升级保护要求已存在的 SQLite 数据库")
			}
		}
	}
	// 连接建立期间驱动错误可能带有 DSN，初始化成功后恢复应用日志。
	var appLogger logger.Interface
	db, err := orm.New(dial, orm.Config{
		MaxIdleConns: int(cfg.MaxIdleConns), MaxOpenConns: int(cfg.MaxOpenConns),
		ConnMaxLifetime: cfg.ConnMaxLifetime.Duration(), SlowThreshold: cfg.SlowThreshold.Duration(),
	}, func(c *gorm.Config) { appLogger = c.Logger; c.Logger = logger.Default.LogMode(logger.Silent) })
	if err != nil {
		return nil, fmt.Errorf("连接 %s 失败，请检查数据库地址、凭据和访问权限", dial.Name())
	}
	db.Logger = appLogger
	return db, nil
}

func env(key string) string { return strings.TrimSpace(os.Getenv(key)) }

// MaintenanceDialector 要求显式指定目标，工具不读取应用默认路径。
func MaintenanceDialector(existing bool) (gorm.Dialector, error) {
	dial, err := resolveDatabase(&conf.Database{}, true)
	if err != nil {
		return nil, err
	}
	if d, ok := dial.(*sqlite.Dialector); ok && existing {
		if info, e := os.Stat(d.DSN); e != nil || !info.Mode().IsRegular() {
			return nil, errors.New("请选择已存在的 SQLite 文件")
		}
		d.DSN = (&url.URL{Scheme: "file", Path: d.DSN, RawQuery: "mode=rw"}).String()
	}
	return dial, nil
}

// 只修改配置副本，凭据不会写回管理端配置。两种环境配置不能混用。
func resolveDatabase(cfg *conf.Database, maintenance bool) (gorm.Dialector, error) {
	kind, dsn := env("DB_DRIVER"), env("VISIONNEXUS_DATABASE_DSN")
	host, port, name, user, secret, zone := env("DB_HOST"), env("DB_PORT"), env("DB_NAME"), env("DB_USER"), env("DB_PASSWORD_FILE"), env("DB_TIMEZONE")
	if kind != "" && kind != "sqlite" && kind != "postgres" && kind != "mysql" {
		return nil, errors.New("DB_DRIVER 仅支持 sqlite、postgres、mysql")
	}
	fields := host != "" || port != "" || name != "" || user != "" || secret != "" || zone != ""
	switch {
	case dsn != "":
		if fields {
			return nil, errors.New("VISIONNEXUS_DATABASE_DSN 与分项连接配置不能同时使用")
		}
	case kind == "postgres" || kind == "mysql":
		if host == "" || user == "" || name == "" || strings.ContainsAny(host, "/?#@ \t\n") || strings.ContainsAny(name, "/\x00") {
			return nil, errors.New("请正确配置 DB_HOST、DB_NAME 和 DB_USER")
		}
		if port == "" {
			port = map[string]string{"mysql": "3306", "postgres": "5432"}[kind]
		}
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return nil, errors.New("DB_PORT 必须为 1 到 65535")
		}
		if zone == "" {
			zone = "UTC"
		}
		loc, e := time.LoadLocation(zone)
		if e != nil || zone == "Local" {
			return nil, errors.New("DB_TIMEZONE 需要有效的时区名称")
		}
		password := ""
		if secret != "" {
			b, e := os.ReadFile(secret)
			password = strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
			if e != nil || password == "" || strings.ContainsAny(password, "\x00\r\n") {
				return nil, errors.New("DB_PASSWORD_FILE 不可读或内容无效")
			}
		}
		addr := net.JoinHostPort(host, port)
		if kind == "postgres" {
			u := url.URL{Scheme: "postgres", Host: addr, User: url.User(user), Path: "/" + name, RawQuery: "connect_timeout=5&default_query_exec_mode=describe_exec&TimeZone=" + strings.ReplaceAll(url.QueryEscape(zone), "%2F", "/")}
			if password != "" {
				u.User = url.UserPassword(user, password)
			}
			dsn = u.String()
		} else {
			if strings.ContainsAny(user, ":@") {
				return nil, errors.New("MySQL DB_USER 不能包含 : 或 @")
			}
			c := driver.NewConfig()
			c.Net = "tcp"
			c.Addr = addr
			c.User = user
			c.Passwd = password
			c.DBName = name
			c.ParseTime = true
			c.Loc = loc
			c.Timeout = 5 * time.Second
			if zone == "UTC" {
				zone = "+00:00"
			}
			c.Params = map[string]string{"time_zone": "'" + zone + "'"}
			dsn = "mysql:" + c.FormatDSN()
		}
	default:
		if fields && (kind != "sqlite" || host != "" || port != "" || user != "" || secret != "" || zone != "") {
			return nil, errors.New("分项连接配置需要指定匹配的 DB_DRIVER，SQLite 仅接受 DB_NAME 文件路径")
		}
		dsn = strings.TrimSpace(cfg.Dsn)
		if name != "" {
			dsn = name
		}
	}
	dial, local, err := getDialector(dsn)
	if err != nil {
		return nil, err
	}
	if kind != "" && kind != dial.Name() {
		return nil, errors.New("DB_DRIVER 与数据库连接串不一致")
	}
	if maintenance && local && !filepath.IsAbs(dsn) {
		return nil, errors.New("维护工具需要 SQLite 绝对路径")
	}
	for key, target := range map[string]*int32{"DB_MAX_OPEN_CONNS": &cfg.MaxOpenConns, "DB_MAX_IDLE_CONNS": &cfg.MaxIdleConns} {
		if raw := env(key); raw != "" {
			n, e := strconv.ParseInt(raw, 10, 32)
			if e != nil || n < 0 || key == "DB_MAX_OPEN_CONNS" && n == 0 {
				return nil, fmt.Errorf("%s 连接数无效", key)
			}
			*target = int32(n)
		}
	}
	if local {
		cfg.MaxIdleConns = 1
		cfg.MaxOpenConns = 1
	} else if cfg.MaxOpenConns > 0 && cfg.MaxIdleConns > cfg.MaxOpenConns {
		if env("DB_MAX_IDLE_CONNS") != "" {
			return nil, errors.New("DB_MAX_IDLE_CONNS 不应超过 DB_MAX_OPEN_CONNS")
		}
		cfg.MaxIdleConns = cfg.MaxOpenConns
	}
	return dial, nil
}

// SourceDialector 仅允许外部数据库作为 DSN 源，SQLite 快照另走只读文件入口。
func SourceDialector(dsn string) (gorm.Dialector, error) {
	d, local, e := getDialector(dsn)
	if e != nil || local {
		return nil, errors.New("源连接串需要 PostgreSQL 或 MySQL")
	}
	return d, nil
}

func getDialector(dsn string) (gorm.Dialector, bool, error) {
	switch {
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		u, e := url.Parse(dsn)
		if e != nil || u.Fragment != "" || (u.Hostname() == "" && u.Query().Get("host") == "") || len(u.Path) < 2 {
			return nil, false, errors.New("PostgreSQL URL 格式错误")
		}
		return postgres.New(postgres.Config{DriverName: "pgx", DSN: dsn}), false, nil
	case strings.HasPrefix(dsn, "mysql:"):
		normalized, e := NormalizeMySQLDSN(dsn)
		if e != nil {
			return nil, false, e
		}
		return mysqlDialector(normalized), false, nil
	default:
		if dsn == "" || (!filepath.IsAbs(dsn) && (strings.ContainsAny(dsn, ":=@?") || (!strings.Contains(dsn, "/") && filepath.Ext(dsn) == ""))) {
			return nil, false, errors.New("数据库配置无效，请指定 SQLite 文件路径或 PostgreSQL、MySQL 连接串")
		}
		if !filepath.IsAbs(dsn) {
			dsn = filepath.Join(system.Getwd(), dsn)
		}
		return sqlite.Open(dsn), true, nil
	}
}
