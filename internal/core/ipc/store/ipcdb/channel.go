package ipcdb

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

var _ ipc.ChannelStorer = Channel{}

type channelRows = dbstore.Table[ipc.Channel]
type Channel struct{ channelRows }

func NewChannel(db *gorm.DB) Channel { return Channel{channelRows: dbstore.New[ipc.Channel](db)} }

// 设备和通道的更新回调可返回错误，必须让 ORM 回滚。
func (d Channel) Update(ctx context.Context, row *ipc.Channel, apply func(*ipc.Channel) error, filters ...orm.QueryOption) error {
	return orm.UpdateWithContext2(ctx, dbstore.Handle(d.channelRows), row, apply, filters...)
}

// BatchEdit implements ipc.ChannelStorer.
func (d Channel) BatchEdit(ctx context.Context, column string, value any, args ...orm.QueryOption) error {
	if len(args) == 0 {
		return gorm.ErrMissingWhereClause
	}
	db := dbstore.Handle(d.channelRows).WithContext(ctx).Model(new(ipc.Channel))
	for _, fn := range args {
		db = fn(db)
	}
	return db.UpdateColumn(column, value).Error
}

// EditGB28181Config 直接更新 GB28181 上报的字段（name/is_online/ptztype/ext），跳过 SELECT FOR UPDATE，因为调用方已持有 existing 对象。
func (d Channel) EditGB28181Config(ctx context.Context, model *ipc.Channel) error {
	return dbstore.Handle(d.channelRows).WithContext(ctx).
		Model(model).
		Select("name", "is_online", "ptztype", "ext").
		Updates(model).Error
}
