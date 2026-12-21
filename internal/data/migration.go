package data

import (
	"context"
	"errors"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/core/bz"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

// StreamPush 旧的推流模型（用于迁移）
type StreamPush struct {
	ID             string    `gorm:"primaryKey"`
	App            string    `gorm:"column:app"`
	Stream         string    `gorm:"column:stream"`
	IsAuthDisabled bool      `gorm:"column:is_auth_disabled"`
	Session        string    `gorm:"column:session"`
	Status         string    `gorm:"column:status"`
	PushedAt       *orm.Time `gorm:"column:pushed_at"`
	StoppedAt      *orm.Time `gorm:"column:stopped_at"`
	MediaServerID  string    `gorm:"column:media_server_id"`
	Name           string    `gorm:"column:name"`
	CreatedAt      orm.Time  `gorm:"column:created_at"`
	UpdatedAt      orm.Time  `gorm:"column:updated_at"`
}

func (*StreamPush) TableName() string {
	return "stream_pushs"
}

// StreamProxy 旧的代理模型（用于迁移）
type StreamProxy struct {
	ID                        string   `gorm:"primaryKey"`
	App                       string   `gorm:"column:app"`
	Stream                    string   `gorm:"column:stream"`
	Name                      string   `gorm:"column:name"`
	MediaServerID             string   `gorm:"column:media_server_id"`
	SourceURL                 string   `gorm:"column:source_url"`
	Transport                 int      `gorm:"column:transport"`
	TimeoutS                  int      `gorm:"column:timeout_s"`
	EnabledAudio              bool     `gorm:"column:enabled_audio"`
	EnabledRemoveNoneReader   bool     `gorm:"column:enabled_remove_none_reader"`
	EnabledDisabledNoneReader bool     `gorm:"column:enabled_disabled_none_reader"`
	StreamKey                 string   `gorm:"column:stream_key"`
	Pulling                   bool     `gorm:"column:pulling"`
	Enabled                   bool     `gorm:"column:enabled"`
	CreatedAt                 orm.Time `gorm:"column:created_at"`
	UpdatedAt                 orm.Time `gorm:"column:updated_at"`
}

func (*StreamProxy) TableName() string {
	return "stream_proxys"
}

// MigrateStreamData 在调用方的升级事务中执行。先建父设备，再按推流、拉流顺序导入。
func MigrateStreamData(db *gorm.DB, ids uniqueid.Core) error {
	tx := db.WithContext(context.Background())
	sources := []legacySource{
		{table: new(StreamPush), kind: ipc.TypeRTMP, prefix: bz.IDPrefixRTMP, load: loadLegacy[StreamPush]},
		{table: new(StreamProxy), kind: ipc.TypeRTSP, prefix: bz.IDPrefixRTSP, load: loadLegacy[StreamProxy]},
	}
	for i := range sources {
		sources[i].present = db.Migrator().HasTable(sources[i].table.TableName())
	}
	for i := range sources {
		s := &sources[i]
		if !s.present {
			continue
		}
		id := ids.UniqueID(s.prefix)
		parent := ipc.Device{ID: id, DeviceID: id, Type: s.kind, IsOnline: true, Name: s.kind + " 迁移设备"}
		if err := tx.FirstOrCreate(&parent, "device_id = ?", id).Error; err != nil {
			return err
		}
		s.parent = parent.ID
	}
	for _, s := range sources {
		if s.present {
			if err := s.load(tx, ids, s); err != nil {
				return err
			}
		}
	}
	return nil
}

type legacySource struct {
	table                interface{ TableName() string }
	kind, prefix, parent string
	present              bool
	load                 func(*gorm.DB, uniqueid.Core, legacySource) error
}

func loadLegacy[T interface{ channel() ipc.Channel }](tx *gorm.DB, ids uniqueid.Core, source legacySource) error {
	var rows []T
	if err := tx.Find(&rows).Error; err != nil {
		return err
	}
	written := 0
	for _, row := range rows {
		ch := row.channel()
		var found ipc.Channel
		err := tx.First(&found, "app = ? AND stream = ?", ch.App, ch.Stream).Error
		if err == nil {
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		id := ids.UniqueID(source.prefix)
		ch.ID, ch.ChannelID = id, id
		ch.DID, ch.DeviceID = source.parent, source.parent
		ch.Type, ch.UpdatedAt = source.kind, orm.Now()
		if err := tx.Create(&ch).Error; err != nil {
			return err
		}
		written++
	}
	// 同名流可能已被跳过，只累计本次成功写入的通道。计数和版本在同一事务提交。
	if written > 0 {
		result := tx.Model(&ipc.Device{}).Where("id = ?", source.parent).
			UpdateColumn("channels", gorm.Expr("channels + ?", written))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("旧流迁移未能更新父设备通道数")
		}
	}
	slog.Info("旧流数据迁移完成", "table", source.table.TableName(), "total", len(rows), "migrated", written)
	return nil
}

func (p StreamPush) channel() ipc.Channel {
	cfg := ipc.StreamConfig{Session: p.Session, MediaServerID: p.MediaServerID, IsAuthDisabled: p.IsAuthDisabled, PushedAt: p.PushedAt, StoppedAt: p.StoppedAt}
	return ipc.Channel{App: p.App, Stream: p.Stream, Name: p.Name, Config: cfg, CreatedAt: p.CreatedAt, IsOnline: p.Status == "PUSHING"}
}
func (p StreamProxy) channel() ipc.Channel {
	cfg := ipc.StreamConfig{MediaServerID: p.MediaServerID, Enabled: p.Enabled, StreamKey: p.StreamKey, SourceURL: p.SourceURL, Transport: p.Transport, TimeoutS: p.TimeoutS,
		EnabledAudio: p.EnabledAudio, EnabledRemoveNoneReader: p.EnabledRemoveNoneReader, EnabledDisabledNoneReader: p.EnabledDisabledNoneReader}
	return ipc.Channel{App: p.App, Stream: p.Stream, Name: p.Name, Config: cfg, CreatedAt: p.CreatedAt, IsOnline: p.Pulling}
}
