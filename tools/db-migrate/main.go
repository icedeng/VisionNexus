// db-migrate 将停服后的业务库复制到不同引擎的独立空库，连接串仅从环境读取。
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/icedeng/VisionNexus/internal/transport"
	"golang.org/x/mod/semver"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	source := flag.String("source", "", "停服后的 SQLite 一致性快照绝对路径，服务端源改用 VISIONNEXUS_SOURCE_DATABASE_DSN")
	check := flag.Bool("check", false, "仅核对，不导入或修改目标数据库")
	flag.Parse()
	target, err := data.MaintenanceDialector(*check)
	if err == nil {
		err = run(context.Background(), *source, os.Getenv("VISIONNEXUS_SOURCE_DATABASE_DSN"), target, *check, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func open(ctx context.Context, d gorm.Dialector) (*gorm.DB, func(), error) {
	db, err := gorm.Open(d, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), SkipDefaultTransaction: true})
	if err != nil {
		return nil, nil, fmt.Errorf("连接 %s 失败，请检查配置、访问权限和数据库状态", d.Name())
	}
	pool, err := db.DB()
	if err != nil {
		return nil, nil, errors.New("无法获取数据库连接")
	}
	pool.SetMaxOpenConns(1)
	return db.WithContext(ctx), func() { pool.Close() }, nil
}

func run(ctx context.Context, path, sourceDSN string, target gorm.Dialector, check bool, out io.Writer) error {
	if (path == "") == (sourceDSN == "") {
		return errors.New("请在 -source 和 VISIONNEXUS_SOURCE_DATABASE_DSN 中选择一个源库")
	}
	var source gorm.Dialector
	if path != "" {
		if info, e := os.Stat(path); !filepath.IsAbs(path) || e != nil || !info.Mode().IsRegular() {
			return errors.New("源快照必须是已存在的 SQLite 文件绝对路径")
		}
		source = sqlite.Open((&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String())
	} else {
		d, err := data.SourceDialector(sourceDSN)
		if err != nil {
			return err
		}
		source = d
	}
	if source.Name() == target.Name() {
		return errors.New("源和目标需要使用不同的数据库引擎")
	}
	src, closeSource, err := open(ctx, source)
	if err != nil {
		return err
	}
	defer closeSource()
	opts := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if source.Name() == "sqlite" {
		opts = &sql.TxOptions{}
	}
	// 源端保持同一快照，始终回滚只读事务。
	snapshot := src.Begin(opts)
	if snapshot.Error != nil {
		return errors.New("无法开启源库只读快照")
	}
	defer snapshot.Rollback()
	if source.Name() == "sqlite" {
		var integrity string
		if e := snapshot.Raw("PRAGMA integrity_check").Row().Scan(&integrity); e != nil || integrity != "ok" {
			return errors.New("源快照完整性检查失败")
		}
	}
	tables, err := tableNames(snapshot)
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return errors.New("源库没有业务表")
	}
	known := map[string]bool{}
	// 部标表在应用启动时独立初始化，迁移时与主库共同建表、复制和校验。
	extraModels := transport.Models()
	models := append(data.Models(), extraModels...)
	for _, model := range models {
		known[model.(interface{ TableName() string }).TableName()] = true
	}
	sourceVersion, err := data.CheckVersion(snapshot)
	if err != nil {
		return err
	}
	retired := data.LegacyStreamTables()
	for _, name := range tables {
		if slices.Contains(retired, name) {
			// 旧版尚未导入统一通道的流不能直接跳过。源库始终保持只读。
			if semver.Compare("v"+sourceVersion, "v0.0.20") < 0 {
				var count int64
				if err := snapshot.Table(name).Count(&count).Error; err != nil || count != 0 {
					return fmt.Errorf("旧表 %s 尚未确认完成通道导入，请先在同引擎副本升级", name)
				}
			}
			fmt.Fprintf(out, "SKIPPED %s 已由统一通道替代\n", name)
			continue
		}
		if !known[name] {
			return fmt.Errorf("源库存在未适配表 %s，拒绝遗漏数据", name)
		}
	}
	dst, closeTarget, err := open(ctx, target)
	if err != nil {
		return err
	}
	defer closeTarget()
	copyAll := func(tx *gorm.DB) error {
		if check {
			names, err := tableNames(tx)
			if err != nil {
				return err
			}
			for _, name := range retired {
				if slices.Contains(names, name) {
					return fmt.Errorf("目标库仍有已停用的旧表 %s", name)
				}
			}
		}
		if err := data.VerifySchema(tx, extraModels...); err != nil {
			return errors.New("目标结构校验失败，请检查缺失的表、字段或索引")
		}
		// 按模型注册顺序先导入 events，再导入持有外键的操作、证据和报警明细。
		for _, model := range models {
			table := model.(interface{ TableName() string }).TableName()
			if !slices.Contains(tables, table) {
				if check {
					var count int64
					if err := tx.Table(table).Count(&count).Error; err != nil || count != 0 {
						return fmt.Errorf("目标表 %s 存在源库之外的数据或读取失败", table)
					}
				}
				continue
			}
			if err := copyTable(snapshot, tx, table, model, check, out); err != nil {
				return fmt.Errorf("表 %s: %w", table, err)
			}
		}
		return nil
	}
	if check {
		if target.Name() != "sqlite" {
			return dst.Transaction(copyAll, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		}
		return dst.Transaction(copyAll)
	}
	init := func(tx *gorm.DB) error {
		existing, err := tableNames(tx)
		if err != nil {
			return err
		}
		if len(existing) != 0 {
			return errors.New("目标数据库已有表，拒绝导入，请使用独立空数据库")
		}
		if err := data.MigrateSchema(tx, extraModels...); err != nil {
			return errors.New("目标建表失败，请检查数据库权限和引擎版本")
		}
		return nil
	}
	if target.Name() == "mysql" {
		// DDL 会隐式提交，使用连接级锁覆盖建表和数据事务。失败不删除任何已有对象。
		return dst.Connection(func(conn *gorm.DB) error {
			var locked int
			if e := conn.Raw("SELECT GET_LOCK(CONCAT('visionnexus:',MD5(DATABASE())), 0)").Row().Scan(&locked); e != nil || locked != 1 {
				return errors.New("无法获取目标库迁移锁")
			}
			defer conn.Exec("SELECT RELEASE_LOCK(CONCAT('visionnexus:',MD5(DATABASE())))")
			if err := init(conn); err != nil {
				return err
			}
			return conn.Transaction(copyAll)
		})
	}
	return dst.Transaction(func(tx *gorm.DB) error {
		if target.Name() == "postgres" {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(604280134)").Error; err != nil {
				return errors.New("无法获取目标库迁移锁")
			}
		}
		if err := init(tx); err != nil {
			return err
		}
		return copyAll(tx)
	})
}

func tableNames(db *gorm.DB) ([]string, error) {
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return nil, errors.New("无法读取数据库表清单")
	}
	if db.Name() == "sqlite" {
		tables = slices.DeleteFunc(tables, func(s string) bool { return strings.HasPrefix(s, "sqlite_") })
	}
	slices.Sort(tables)
	return tables, nil
}
