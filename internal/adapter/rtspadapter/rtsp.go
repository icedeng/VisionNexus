package rtspadapter

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

var _ ipc.Protocoler = (*Adapter)(nil)

// Adapter RTSP 协议适配器
// 处理 RTSP 拉流的状态管理
type Adapter struct {
	ipcCore ipc.Core
	smsCore sms.Core
}

func NewAdapter(channels ipc.Core, nodes sms.Core) *Adapter {
	return &Adapter{ipcCore: channels, smsCore: nodes}
}

// OnStreamChanged implements ipc.Protocoler.
// RTSP 拉流断开时更新通道状态（IsOnline=false, IsPlaying=false）
func (a *Adapter) OnStreamChanged(ctx context.Context, app, stream string) error {
	return a.OnStreamChangedOnMediaServer(ctx, "", app, stream)
}
func (a *Adapter) OnStreamChangedOnMediaServer(ctx context.Context, node, app, stream string) error {
	ch, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		return err
	}
	if !matches(ch, node, app, stream) {
		return fmt.Errorf("拉流通道不匹配")
	}
	return a.OnStreamStopped(ctx, ch)
}
func (a *Adapter) OnStreamStopped(ctx context.Context, ch *ipc.Channel) error {
	return a.ipcCore.UpdateStreamState(ctx, ch, func(row *ipc.Channel) {
		row.IsOnline, row.IsPlaying = false, false
		row.Config.StreamKey = ""
	})
}
func matches(ch *ipc.Channel, node, app, stream string) bool {
	if node == "" {
		node = ch.Config.MediaServerID
	}
	return ch.GetType() == ipc.TypeRTSP && ch.MatchesStream(node, app, stream)
}
func (a *Adapter) OnStreamNotFound(ctx context.Context, app, stream string) error {
	return a.OnStreamNotFoundOnMediaServer(ctx, "", app, stream)
}
func (a *Adapter) OnStreamNotFoundOnMediaServer(ctx context.Context, node, app, stream string) error {
	unlock := ipc.LockStreamChanges()
	defer unlock()
	ch, err := a.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if err != nil {
		return err
	}
	if !matches(ch, node, app, stream) || ch.Config.LegacyPull && !ch.Config.Enabled {
		return fmt.Errorf("拉流通道未启用或节点不匹配")
	}
	app, stream = ch.App, ch.Stream
	node = sms.ResolveMediaServerID(ch.Config.MediaServerID)
	svr, err := a.smsCore.GetMediaServer(ctx, node)
	if err != nil {
		return err
	}
	if svr.Disabled {
		return fmt.Errorf("节点已禁用")
	}
	resp, err := a.smsCore.CreateStreamProxy(svr, sms.AddStreamProxyRequest{App: app, Stream: stream, URL: ch.Config.SourceURL, RTPType: ch.Config.Transport, TimeoutSec: float32(ch.Config.TimeoutS)})
	if err != nil || resp == nil || resp.Data.Key == "" {
		return fmt.Errorf("媒体节点拉流失败")
	}
	err = a.ipcCore.UpdateStreamState(ctx, ch, func(row *ipc.Channel) {
		row.IsOnline = true
		row.Config.StreamKey = resp.Data.Key
	})
	if err != nil {
		if _, closeErr := a.smsCore.CloseStreams(svr, zlm.CloseStreamsRequest{App: app, Stream: stream, Vhost: "__defaultVhost__", Force: true}); closeErr != nil {
			slog.ErrorContext(ctx, "拉流失败后释放资源异常", "channel", ch.ID)
		}
	}
	return err
}

// 代理的启停由媒体回调负责。设备管理不直接对源地址发起请求。
func (*Adapter) ValidateDevice(context.Context, *ipc.Device) error { return nil }
func (*Adapter) InitDevice(context.Context, *ipc.Device) error     { return nil }
func (*Adapter) QueryCatalog(context.Context, *ipc.Device) error   { return nil }
func (*Adapter) DeleteDevice(context.Context, *ipc.Device) error   { return nil }
func (*Adapter) StartPlay(context.Context, *ipc.Device, *ipc.Channel) (*ipc.PlayResponse, error) {
	return nil, nil
}
func (*Adapter) StopPlay(context.Context, *ipc.Device, *ipc.Channel) error { return nil }
