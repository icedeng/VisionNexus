package ipccache

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"github.com/ixugo/goddd/pkg/conc"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	_ gbs.MemoryStorer = &Cache{}
	_ ipc.Storer       = &Cache{}
)

type Cache struct {
	ipc.Storer

	devices       *conc.Map[string, *gbs.Device]
	ingressGuard  ipc.IngressGuard
	statusChanged ipc.DeviceStatusChangeHandler
}

// SetDeviceStatusHandler 在协议启动前装配，避免首批注册早于 HTTP 服务而丢通知。
func (c *Cache) SetDeviceStatusHandler(handler ipc.DeviceStatusChangeHandler) {
	c.statusChanged = handler
}

func (c *Cache) RecordDeviceStatusChange(tx *gorm.DB, before bool, device *ipc.Device, reason string) error {
	if c.statusChanged == nil || before == device.IsOnline || ipc.DeviceStatusNotificationSuppressed(tx.Statement.Context) {
		return nil
	}
	return c.statusChanged(tx, before, device, reason)
}

// SetIngressGuard 由启动装配在设备恢复之前调用。
func (c *Cache) SetIngressGuard(guard ipc.IngressGuard) { c.ingressGuard = guard }

func (c *Cache) SupportsIngressTransactions() bool { return c.ingressGuard != nil }

func (c *Cache) DeviceHistory() *ipc.DeviceHistoryStore {
	return c.Storer.DeviceHistory()
}

// LoadOrStore implements gbs.MemoryStorer.
func (c *Cache) LoadOrStore(deviceID string, value *gbs.Device) {
	if value == nil {
		return
	}
	for {
		current, loaded := c.devices.LoadOrStore(deviceID, value)
		if !loaded || current != nil {
			return
		}
		// 兼容旧流程遗留的空对象，原子替换以免覆盖并发注册已建立的运行态。
		if c.devices.CompareAndSwap(deviceID, current, value) {
			return
		}
	}
}

func (c *Cache) Device() ipc.DeviceStorer {
	return (*Device)(c)
}

func (c *Cache) Channel() ipc.ChannelStorer {
	return &Channel{ChannelStorer: c.Storer.Channel(), cache: c}
}

func NewCache(store ipc.Storer) *Cache {
	return &Cache{
		Storer:  store,
		devices: &conc.Map[string, *gbs.Device]{},
	}
}

// LoadDeviceToMemory implements gbs.MemoryStorer.
func (c *Cache) LoadDeviceToMemory(conn sip.Connection) error {
	return c.LoadDeviceToMemoryContext(context.Background(), conn)
}

// LoadDeviceToMemoryContext 恢复设备与通道，并允许应用启动取消数据库操作。
func (c *Cache) LoadDeviceToMemoryContext(ctx context.Context, conn sip.Connection) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = ipc.WithoutDeviceStatusNotification(ctx)
	devices, err := ipc.ListGBRestoreCandidates(ctx, c.Storer.Device())
	if err != nil {
		return fmt.Errorf("list GB28181 devices: %w", err)
	}

	for _, d := range devices {
		if d == nil {
			continue
		}
		// 空类型是历史 GB28181 记录；显式 RTSP/RTMP 等设备不得进入国标运行态，
		// 更不能因其传输字段为 TCP/TLS 而被国标恢复流程错误置离线。
		if deviceType := strings.TrimSpace(d.Type); deviceType != "" && !strings.EqualFold(deviceType, ipc.TypeGB28181) {
			continue
		}
		if gbs.NeedsRTPModeRepair(d) {
			var repaired ipc.Device
			if err := c.Device().Update(ctx, &repaired, func(current *ipc.Device) error {
				gbs.ApplyGBVersionProfile(current)
				return nil
			}, orm.Where("id = ?", d.ID)); err != nil {
				return fmt.Errorf("修复国标设备 %s 收流模式失败: %w", d.DeviceID, err)
			}
			d = &repaired
		}
		// 媒体会话不跨进程恢复；无论 UDP/TCP/TLS，启动时都不能保留旧进程的播放中标记。
		if err := c.Storer.Channel().BatchEdit(ctx, "is_playing", false, orm.Where("device_id = ?", d.GetGB28181DeviceID())); err != nil {
			return fmt.Errorf("clear restored GB28181 channel playing state for %s: %w", d.GetGB28181DeviceID(), err)
		}
		if c.ingressGuard != nil {
			allowed, err := c.ingressGuard.CanRestoreDirect(ctx, d.ID)
			if err != nil {
				return fmt.Errorf("check restored device ingress: %w", err)
			}
			if !allowed {
				if err := c.ChangeContext(ctx, d.GetGB28181DeviceID(), func(dev *ipc.Device) error {
					dev.IsOnline = false
					closed := true
					dev.Ext.GBRegistrationClosed = &closed
					return nil
				}, nil); err != nil {
					return err
				}
				continue
			}
		}
		if transport := strings.ToLower(d.Transport); transport == "tcp" || transport == "tls" {
			// 通知相关设备/通道离线
			if err := c.ChangeContext(ctx, d.GetGB28181DeviceID(), func(d *ipc.Device) error {
				d.IsOnline = false
				closed := true
				d.Ext.GBRegistrationClosed = &closed
				return nil
			}, func(d *gbs.Device) {
				d.IsOnline = false
			}); err != nil {
				return fmt.Errorf("mark restored TCP device %s offline: %w", d.GetGB28181DeviceID(), err)
			}
			continue
		}

		runtime := gbs.NewDevice(conn, d)
		if runtime == nil {
			continue
		}
		id := d.GetGB28181DeviceID()
		if err := runtime.CheckConnection(); err != nil {
			slog.Warn("检查设备连接失败", "err", err, "username", id, "to", runtime.To())
			continue
		}
		slog.Debug("load device to memory", "username", id, "to", runtime.To())
		if err := c.LoadDeviceChannelsContext(ctx, id, runtime); err != nil {
			return err
		}
		c.devices.Store(id, runtime)
	}
	return nil
}

// LoadDeviceChannelsContext 将持久化通道装载到尚未发布的设备运行态。
// 设备重新 REGISTER 时复用该能力，消除等待 Catalog 查询期间的播放空窗。
func (c *Cache) LoadDeviceChannelsContext(ctx context.Context, deviceID string, device *gbs.Device) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if device == nil {
		return fmt.Errorf("load GB28181 channels for %s: runtime device is nil", deviceID)
	}
	channels, err := ipc.ListStoredChannels(ctx, c.Storer.Channel(), deviceID)
	if err != nil {
		return fmt.Errorf("list GB28181 channels for %s: %w", deviceID, err)
	}
	device.LoadChannels(channels...)
	return nil
}

// RangeDevices implements gbs.MemoryStorer.
func (c *Cache) RangeDevices(fn func(key string, value *gbs.Device) bool) {
	c.devices.Range(func(key string, value *gbs.Device) bool {
		if value == nil {
			return true
		}
		return fn(key, value)
	})
}

// Change implements gbs.MemoryStorer.
func (c *Cache) Change(deviceID string, changeFn func(*ipc.Device) error, changeFn2 func(*gbs.Device)) error {
	return c.ChangeContext(context.Background(), deviceID, changeFn, changeFn2)
}

// ChangeContext 提交持久态和运行态，并允许服务关闭取消数据库事务。
func (c *Cache) ChangeContext(ctx context.Context, deviceID string, changeFn func(*ipc.Device) error, changeFn2 func(*gbs.Device)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runtime, hasRuntime := c.Load(deviceID)
	change := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var dev ipc.Device
		if err := c.Storer.Device().Session(
			ctx,
			func(tx *gorm.DB) error {
				db := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_id = ?", deviceID)
				if err := db.First(&dev).Error; err != nil {
					return err
				}
				before := dev.IsOnline
				if ingress, ok := ipc.RegistrationIngressFrom(ctx); ok && c.ingressGuard != nil {
					if err := c.ingressGuard.CommitRegistration(ctx, tx, &dev, ingress); err != nil {
						return err
					}
				}
				if err := changeFn(&dev); err != nil {
					return err
				}
				if err := tx.Save(&dev).Error; err != nil {
					return err
				}
				return c.RecordDeviceStatusChange(tx, before, &dev, ipc.DeviceStatusReason(ctx))
			},
			func(tx *gorm.DB) error {
				if dev.IsOnline {
					return nil
				}
				updates := map[string]any{"is_online": false}
				// REGISTER 注销/超时关闭了媒体恢复所依赖的绑定，清除播放状态；
				// 有效绑定内的 DeviceStatus OFFLINE 仍保留既有播放语义。
				if dev.Ext.GBRegistrationClosed != nil && *dev.Ext.GBRegistrationClosed {
					updates["is_playing"] = false
				}
				if err := tx.Model(new(ipc.Channel)).Where("did = ?", dev.ID).Updates(updates).Error; err != nil {
					return fmt.Errorf("mark channels offline: %w", err)
				}
				return nil
			},
		); err != nil {
			return err
		}

		if !hasRuntime {
			return nil
		}
		runtime.UpdateRuntime(func(current *gbs.Device) {
			gbs.SyncRegistrationBindingRuntime(current, &dev)
			if changeFn2 != nil {
				changeFn2(current)
			}
		})
		return nil
	}

	if hasRuntime {
		return runtime.SerializeRegistrationState(change)
	}
	return change()
}

// GetChannel implements gbs.MemoryStorer.
func (c *Cache) GetChannel(deviceID string, channelID string) (*gbs.Channel, bool) {
	dev, ok := c.Load(deviceID)
	if !ok {
		return nil, false
	}
	return dev.GetChannel(channelID)
}

// Load implements gbs.MemoryStorer.
func (c *Cache) Load(deviceID string) (*gbs.Device, bool) {
	device, loaded := c.devices.Load(deviceID)
	return device, loaded && device != nil
}

// Store implements gbs.MemoryStorer.
func (c *Cache) Store(deviceID string, value *gbs.Device) {
	if value != nil {
		c.devices.Store(deviceID, value)
	}
}
