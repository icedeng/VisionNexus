package data

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/migrations"
	gateway "github.com/icedeng/VisionNexus/extensions/accessgateway/platform/store"
	"github.com/icedeng/VisionNexus/internal/core/capture"
	"github.com/icedeng/VisionNexus/internal/core/config"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/metadata"
	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/sightcore"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
	"github.com/ixugo/goddd/domain/version"
	"github.com/ixugo/goddd/domain/version/store/versiondb"
	"golang.org/x/mod/semver"
	"gorm.io/gorm"
)

const SchemaVersion = "0.0.38"
const SchemaRemark = "清理旧分析配置和绑定状态，统一录像模式"

func coreModels() []any {
	return []any{
		new(version.Version), new(sms.MediaServer), new(ipc.Device), new(ipc.Channel),
		new(ipc.GBTaskStateRecord), new(ipc.GBCascadeTaskRouteRecord), new(ipc.DeviceHistoryRecord),
		new(uniqueid.UniqueID), new(recording.Recording),
		new(event.Event), new(event.Policy), new(event.Action),
		new(event.EvidenceTask), new(event.AlarmReport), new(event.MediaCleanupTask),
		new(config.Config), new(metadata.Metadata),
		new(capture.Record), new(capture.Schedule),
	}
}

// Models 是运行时结构检查与跨库复制共用的完整清单，包含未启用模块的数据。
func Models() []any {
	return slices.Concat(coreModels(), op.Models(), gateway.Models(), sightcore.Models())
}

// MigrateSchema 建表并执行配套数据转换，不初始化业务配置、密钥或版本记录。
func MigrateSchema(db *gorm.DB) error {
	if db.Name() == "mysql" {
		db = db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin").Session(&gorm.Session{})
	}
	if err := db.AutoMigrate(coreModels()...); err != nil {
		return fmt.Errorf("业务表迁移失败: %w", err)
	}
	if err := op.Migrate(db); err != nil {
		return fmt.Errorf("开放平台迁移失败: %w", err)
	}
	if err := migrations.Apply(db); err != nil {
		return fmt.Errorf("接入网关迁移失败: %w", err)
	}
	if err := db.AutoMigrate(sightcore.Models()...); err != nil {
		return fmt.Errorf("SightCore 迁移失败: %w", err)
	}
	return migrateRetiredAnalysis(db)
}

func VerifySchema(db *gorm.DB) error {
	for _, model := range Models() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return err
		}
		rows, err := db.Table(stmt.Table).Limit(0).Rows()
		if err != nil {
			return fmt.Errorf("检查表 %s 失败: %w", stmt.Table, err)
		}
		names, err := rows.Columns()
		rows.Close()
		if err != nil {
			return err
		}
		for _, name := range stmt.Schema.DBNames {
			if !slices.Contains(names, name) {
				return fmt.Errorf("数据库缺少列 %s.%s", stmt.Table, name)
			}
		}
	}
	if err := migrations.Verify(db); err != nil {
		return err
	}
	return op.CheckNotificationSchema(db)
}

// CheckVersion 读取现有结构版本，拒绝降级，不把读取失败当作空库。
func CheckVersion(db *gorm.DB) (string, error) {
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return "", err
	}
	if !slices.Contains(tables, "versions") {
		return "", nil
	}
	var record version.Version
	err = db.Order("id DESC").First(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	v := strings.TrimPrefix(record.Version, "v")
	if !semver.IsValid("v" + v) {
		return "", errors.New("无效的数据库结构版本")
	}
	if semver.Compare("v"+v, "v"+SchemaVersion) > 0 {
		return "", fmt.Errorf("数据库结构版本 %s 高于程序支持的 %s，拒绝降级", v, SchemaVersion)
	}
	return v, nil
}

// NewVersionCore 在设备恢复前完成升级，所有步骤成功后才写版本。
func NewVersionCore(db *gorm.DB) (version.Core, error) {
	core := version.NewCore(versiondb.NewDB(db))
	old, err := CheckVersion(db)
	if err != nil {
		return core, err
	}
	if semver.Compare("v"+old, "v"+SchemaVersion) == 0 {
		return core, VerifySchema(db)
	}
	finish := func(tx *gorm.DB) error {
		if err := VerifySchema(tx); err != nil {
			return err
		}
		if semver.Compare("v"+old, "v0.0.20") < 0 && (tx.Migrator().HasTable("stream_pushs") || tx.Migrator().HasTable("stream_proxys")) {
			if err := MigrateStreamData(tx, uniqueid.NewCore(uniqueiddb.NewDB(tx), 5)); err != nil {
				return err
			}
		}
		return version.NewCore(versiondb.NewDB(tx)).RecordVersion(SchemaVersion, SchemaRemark)
	}
	// MySQL DDL 隐式提交，数据和版本单独使用事务。
	if db.Name() == "mysql" {
		if err := MigrateSchema(db); err != nil {
			return core, err
		}
		return core, db.Transaction(finish)
	}
	return core, db.Transaction(func(tx *gorm.DB) error {
		if err := MigrateSchema(tx); err != nil {
			return err
		}
		return finish(tx)
	})
}
