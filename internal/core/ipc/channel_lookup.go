package ipc

import (
	"context"

	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

// GetChannelByDeviceChannelID 通过设备国标ID+通道国标ID查询内部通道记录。
// 主要用于协议上报（如报警）向业务模型映射。
func (c Core) GetChannelByDeviceChannelID(ctx context.Context, deviceID, channelID string) (*Channel, error) {
	var out Channel
	if err := c.store.Channel().Get(ctx, &out, orm.Where("device_id=? AND channel_id=?", deviceID, channelID)); err != nil {
		if orm.IsErrRecordNotFound(err) {
			return nil, reason.ErrNotFound.Withf("channel not found device_id[%s] channel_id[%s]", deviceID, channelID)
		}
		return nil, reason.ErrDB.Withf("GetChannelByDeviceChannelID err[%s]", err.Error())
	}
	return &out, nil
}

type channelTarget struct {
	device   *Device
	channel  *Channel
	protocol Protocoler
}

// resolveChannelTarget 用内部通道编号定位父设备，按父设备协议分发。具体能力由各操作检查。
func (c Core) resolveChannelTarget(ctx context.Context, channelID string) (channelTarget, error) {
	ch, err := c.GetChannel(ctx, channelID)
	if err != nil {
		return channelTarget{}, err
	}
	dev, err := c.GetDevice(ctx, ch.DID)
	if err != nil {
		return channelTarget{}, err
	}
	protocol, ok := c.protocols[dev.GetType()]
	if !ok {
		return channelTarget{}, reason.ErrBadRequest.WithMsg("unsupported protocol")
	}
	return channelTarget{device: dev, channel: ch, protocol: protocol}, nil
}
