package ipccache

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
)

// 通道只有创建成功后才需要加入设备运行态，其他操作由原存储负责。
type Channel struct {
	ipc.ChannelStorer
	cache *Cache
}

var _ ipc.ChannelStorer = (*Channel)(nil)

func (c *Channel) Create(ctx context.Context, row *ipc.Channel) error {
	err := c.ChannelStorer.Create(ctx, row)
	if err == nil {
		if device, found := c.cache.devices.Load(row.DeviceID); found {
			device.LoadChannels(row)
		}
	}
	return err
}
