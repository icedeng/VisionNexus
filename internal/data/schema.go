package data

import (
	"errors"
	"fmt"
	"os"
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

const SchemaVersion = "0.0.41"
const SchemaRemark = "新增 ONVIF 后台事件订阅与报警预录策略及取证时长"

func coreModels() []any {
	return []any{
		new(version.Version), new(sms.MediaServer), new(ipc.Device), new(ipc.Channel),
		new(ipc.GBTaskStateRecord), new(ipc.GBCascadeTaskRouteRecord), new(ipc.DeviceHistoryRecord),
		new(uniqueid.UniqueID), new(recording.Recording),
		new(event.Event), new(event.Policy), new(event.Action), new(event.ONVIFSubscription),
		new(event.EvidenceTask), new(event.AlarmReport), new(event.MediaCleanupTask),
		new(config.Config), new(metadata.Metadata),
		new(capture.Record), new(capture.Schedule),
	}
}

// Models 是主结构检查与跨库复制共用的清单。独立初始化的模块由迁移工具追加。
func Models() []any {
	return slices.Concat(coreModels(), op.Models(), gateway.Models(), sightcore.Models())
}

// MigrateSchema 建表并执行配套数据转换，不初始化业务配置、密钥或版本记录。
func MigrateSchema(db *gorm.DB, extraModels ...any) error {
	if db.Name() == "mysql" {
		db = db.Set("gorm:table_options", "ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin").Session(&gorm.Session{})
	}
	if err := db.AutoMigrate(append(coreModels(), extraModels...)...); err != nil {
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

func VerifySchema(db *gorm.DB, extraModels ...any) error {
	for _, model := range append(Models(), extraModels...) {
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
	if guard := os.Getenv("VISIONNEXUS_SCHEMA_GUARD"); guard != "" && (guard != SchemaVersion || old != guard) {
		return core, fmt.Errorf("升级保护已阻止自动迁移，实际结构 %s，程序要求 %s", old, SchemaVersion)
	}
	if semver.Compare("v"+old, "v"+SchemaVersion) == 0 {
		return core, VerifySchema(db)
	}
	upgrade := func(tx *gorm.DB) error {
		if err := VerifySchema(tx); err != nil {
			return err
		}
		if semver.Compare("v"+old, "v0.0.20") < 0 {
			if err := MigrateStreamData(tx, uniqueid.NewCore(uniqueiddb.NewDB(tx), 5)); err != nil {
				return err
			}
		}
		// 仅虚拟设备由平台维护计数，国标和 ONVIF 的设备上报值不参与校正。
		const count = "(SELECT COUNT(*) FROM channels WHERE channels.did = devices.id)"
		if err := tx.Model(&ipc.Device{}).Where("type IN ? AND (channels IS NULL OR channels <> "+count+")",
			[]string{ipc.TypeRTMP, ipc.TypeRTSP}).UpdateColumn("channels", gorm.Expr(count)).Error; err != nil {
			return fmt.Errorf("校正虚拟设备通道数失败: %w", err)
		}
		if err := tx.Model(&capture.Record{}).Where("state IN ? AND request_url <> ''",
			[]string{"succeeded", "failed"}).UpdateColumn("request_url", "").Error; err != nil {
			return fmt.Errorf("清理已结束抓拍的临时地址失败: %w", err)
		}
		return nil
	}
	finish := func(tx *gorm.DB) error {
		tables, err := tx.Migrator().GetTables()
		if err != nil {
			return err
		}
		// 兼容接口已读写 channels。只移除当前库中的两张旧表，不级联删除依赖对象。
		for _, name := range LegacyStreamTables() {
			if slices.Contains(tables, name) {
				if err := tx.Exec("DROP TABLE " + name).Error; err != nil {
					return fmt.Errorf("删除旧推拉流表 %s 失败: %w", name, err)
				}
			}
		}
		return version.NewCore(versiondb.NewDB(tx)).RecordVersion(SchemaVersion, SchemaRemark)
	}
	// MySQL DDL 隐式提交。先提交数据转换，删表成功后再写版本，失败可重试。
	if db.Name() == "mysql" {
		if err := MigrateSchema(db); err != nil {
			return core, err
		}
		if err := db.Transaction(upgrade); err != nil {
			return core, err
		}
		return core, finish(db)
	}
	return core, db.Transaction(func(tx *gorm.DB) error {
		if err := MigrateSchema(tx); err != nil {
			return err
		}
		if err := upgrade(tx); err != nil {
			return err
		}
		return finish(tx)
	})
}
