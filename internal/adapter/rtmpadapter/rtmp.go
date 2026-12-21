package rtmpadapter

import (
	"context"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/orm"
)

var _ ipc.Protocoler = (*Adapter)(nil)

// Adapter 处理通道式 RTMP 推流。流由设备发起，设备管理操作无需额外下发命令。
type Adapter struct {
	ipcCore ipc.Core
	conf    *conf.Bootstrap
}

func NewAdapter(core ipc.Core, settings *conf.Bootstrap) *Adapter {
	return &Adapter{ipcCore: core, conf: settings}
}

func (a *Adapter) OnPublish(ctx context.Context, app, stream string, params map[string]string) (bool, error) {
	channel, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		return false, err
	}
	if !channel.Config.IsAuthDisabled && hook.MD5(a.conf.Server.RTMPSecret) != params["sign"] {
		return false, nil
	}
	if channel.GetType() != ipc.TypeRTMP || !channel.MatchesStream(params["media_server_id"], app, stream) {
		return true, nil
	}
	published := orm.Now()
	err = a.ipcCore.UpdateStreamState(ctx, channel, func(row *ipc.Channel) {
		row.IsOnline = true
		row.Config.Session, row.Config.PushedAt = params["session"], &published
	})
	// 已授权的推流沿用原策略，状态写入失败只记录错误。
	if err != nil {
		slog.ErrorContext(ctx, "更新 RTMP 通道推流状态失败", "err", err)
	}
	return true, nil
}

func (a *Adapter) OnStreamChanged(ctx context.Context, app, stream string) error {
	return a.OnStreamChangedOnMediaServer(ctx, "", app, stream)
}
func (a *Adapter) OnStreamChangedOnMediaServer(ctx context.Context, node, app, stream string) error {
	ch, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		slog.WarnContext(ctx, "RTMP 通道未找到", "app", app, "stream", stream, "err", err)
		return nil
	}
	if ch.GetType() != ipc.TypeRTMP || !ch.MatchesStream(node, app, stream) {
		return nil
	}
	return a.OnStreamStopped(ctx, ch)
}
func (a *Adapter) OnStreamStopped(ctx context.Context, ch *ipc.Channel) error {
	stopped := orm.Now()
	return a.ipcCore.UpdateStreamState(ctx, ch, func(row *ipc.Channel) {
		row.IsOnline, row.IsPlaying = false, false
		row.Config.StoppedAt = &stopped
	})
}
func (*Adapter) OnStreamNotFoundOnMediaServer(context.Context, string, string, string) error {
	return nil
}
func (*Adapter) OnStreamNotFound(context.Context, string, string) error { return nil }
func (*Adapter) ValidateDevice(context.Context, *ipc.Device) error      { return nil }
func (*Adapter) InitDevice(context.Context, *ipc.Device) error          { return nil }
func (*Adapter) QueryCatalog(context.Context, *ipc.Device) error        { return nil }
func (*Adapter) DeleteDevice(context.Context, *ipc.Device) error        { return nil }
func (*Adapter) StartPlay(context.Context, *ipc.Device, *ipc.Channel) (*ipc.PlayResponse, error) {
	return nil, nil
}
func (*Adapter) StopPlay(context.Context, *ipc.Device, *ipc.Channel) error { return nil }
