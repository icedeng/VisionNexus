package ipc

import (
	"context"
	"strings"

	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

// resolveDevice 按“内部 id -> device_id”顺序解析设备，兼容外部传入国标设备编号。
func (c Core) resolveDevice(ctx context.Context, id string) (*Device, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, reason.ErrBadRequest.WithMsg("device id is required")
	}

	store := c.store.Device()
	dev := new(Device)
	err := store.Get(ctx, dev, orm.Where("id=?", id))
	if orm.IsErrRecordNotFound(err) {
		err = store.Get(ctx, dev, orm.Where("device_id=?", id))
	}
	switch {
	case err == nil:
		return dev, nil
	case orm.IsErrRecordNotFound(err):
		return nil, reason.ErrNotFound.Withf("Get err[%s]", err.Error())
	default:
		return nil, reason.ErrDB.Withf("Get err[%s]", err.Error())
	}
}
