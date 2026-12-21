package ipcdb

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

var _ ipc.DeviceStorer = Device{}

type deviceRows = dbstore.Table[ipc.Device]
type Device struct{ deviceRows }

func NewDevice(db *gorm.DB) Device { return Device{deviceRows: dbstore.New[ipc.Device](db)} }

// 设备和通道的更新回调可返回错误，必须让 ORM 回滚。
func (d Device) Update(ctx context.Context, row *ipc.Device, apply func(*ipc.Device) error, filters ...orm.QueryOption) error {
	return orm.UpdateWithContext2(ctx, dbstore.Handle(d.deviceRows), row, apply, filters...)
}
