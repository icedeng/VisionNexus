package rtmpadapter

import (
	"context"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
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
	return a.ipcCore.AcceptRTMPPublish(ctx, app, stream, a.conf.Server.RTMPSecret, params)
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
