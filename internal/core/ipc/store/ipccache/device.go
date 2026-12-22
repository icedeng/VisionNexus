package ipccache

import (
	"context"
	"log/slog"
	"strings"

	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ ipc.DeviceStorer = &Device{}

type Device = Cache

// Create implements ipc.DeviceStorer.
func (d *Device) Create(ctx context.Context, dev *ipc.Device) error {
	if err := d.Storer.Device().Session(ctx, func(tx *gorm.DB) error {
		if err := tx.Create(dev).Error; err != nil {
			return err
		}
		return d.RecordDeviceStatusChange(tx, false, dev, "device_created")
	}); err != nil {
		return err
	}
	// 首次 REGISTER 自动建档时尚未提交来源地址，由注册流程建立可用运行态。
	if strings.TrimSpace(dev.Address) != "" {
		if runtime := gbs.NewDevice(nil, dev); runtime != nil {
			d.LoadOrStore(dev.GetGB28181DeviceID(), runtime)
		}
	}
	return nil
}

// 删除依赖项时使用删除语句回填的 ID。历史库可能尚未包含任务表。
func (d *Device) Delete(ctx context.Context, dev *ipc.Device, opts ...orm.QueryOption) error {
	removeDevice := func(tx *gorm.DB) error {
		if guard, ok := d.ingressGuard.(interface {
			DeleteIngress(context.Context, *gorm.DB, *ipc.Device) error
		}); ok {
			if err := guard.DeleteIngress(ctx, tx, dev); err != nil {
				return err
			}
		}
		target := tx.Clauses(clause.Returning{})
		for _, scope := range opts {
			target = scope(target)
		}
		return target.Delete(dev).Error
	}
	removeChannels := func(tx *gorm.DB) error { return tx.Model(new(ipc.Channel)).Where("did=?", dev.ID).Delete(nil).Error }
	dependent := func(model any, condition string, optional bool) func(*gorm.DB) error {
		return func(tx *gorm.DB) error {
			if optional && !tx.Migrator().HasTable(model) {
				return nil
			}
			return tx.Where(condition, dev.DeviceID).Delete(model).Error
		}
	}
	removeMonitor := func(tx *gorm.DB) error {
		if !dev.IsOnvif() || !tx.Migrator().HasTable(&event.ONVIFSubscription{}) {
			return nil
		}
		return tx.Where("did = ?", dev.ID).Delete(&event.ONVIFSubscription{}).Error
	}
	err := d.Storer.Device().Session(ctx, removeDevice, removeChannels, removeMonitor,
		dependent(new(ipc.DeviceHistoryRecord), "device_id = ?", false),
		dependent(new(ipc.GBTaskStateRecord), "device_id = ?", true),
		dependent(new(ipc.GBCascadeTaskRouteRecord), "downstream_device_id = ?", true))
	if err == nil {
		d.devices.Delete(dev.GetGB28181DeviceID())
	}
	return err
}

// Update implements ipc.DeviceStorer.
func (d *Device) Update(ctx context.Context, dev *ipc.Device, changeFn func(*ipc.Device) error, opts ...orm.QueryOption) error {
	before := *dev
	if err := d.Storer.Device().Get(ctx, &before, opts...); err != nil {
		return err
	}
	runtime, hasRuntime := d.Load(before.GetGB28181DeviceID())

	update := func() error {
		passwordChanged := false
		if err := d.Storer.Device().Session(
			ctx,
			func(tx *gorm.DB) error {
				db := tx.Clauses(clause.Locking{Strength: "UPDATE"})
				for _, opt := range opts {
					db = opt(db)
				}
				if err := db.First(dev).Error; err != nil {
					return err
				}
				previousPassword := dev.Password
				previousOnline := dev.IsOnline
				if err := changeFn(dev); err != nil {
					return err
				}
				passwordChanged = dev.IsGB28181() && dev.Password != previousPassword
				if passwordChanged {
					dev.IsOnline = false
					closed := true
					dev.Ext.GBRegistrationClosed = &closed
				}
				if err := tx.Save(dev).Error; err != nil {
					return err
				}
				reason := ipc.DeviceStatusReason(tx.Statement.Context)
				if passwordChanged {
					reason = "credentials_changed"
				}
				return d.RecordDeviceStatusChange(tx, previousOnline, dev, reason)
			},
			func(tx *gorm.DB) error {
				if !passwordChanged {
					return nil
				}
				return tx.Model(new(ipc.Channel)).Where("did = ?", dev.ID).UpdateColumn("is_online", false).Error
			},
		); err != nil {
			return err
		}

		if passwordChanged && hasRuntime {
			runtime.UpdateRuntime(func(current *gbs.Device) {
				gbs.SyncRegistrationBindingRuntime(current, dev)
			})
			slog.InfoContext(ctx, "修改密码，设备离线")
		}
		return nil
	}

	if hasRuntime {
		return runtime.SerializeRegistrationState(update)
	}
	return update()
}

// List implements ipc.DeviceStorer.
func (d *Device) List(ctx context.Context, devs *[]*ipc.Device, pager orm.Pager, opts ...orm.QueryOption) (int64, error) {
	return d.Storer.Device().List(ctx, devs, pager, opts...)
}

// Get implements ipc.DeviceStorer.
func (d *Device) Get(ctx context.Context, dev *ipc.Device, opts ...orm.QueryOption) error {
	return d.Storer.Device().Get(ctx, dev, opts...)
}

// Session implements ipc.DeviceStorer.
func (d *Device) Session(ctx context.Context, changeFns ...func(*gorm.DB) error) error {
	return d.Storer.Device().Session(ctx, changeFns...)
}
