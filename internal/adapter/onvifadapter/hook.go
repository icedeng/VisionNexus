package onvifadapter

import (
	"context"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/pkg/orm"
)

var _ ipc.MediaServerAwareHooker = (*Adapter)(nil)

// 旧的进程内调用没有来源节点，按通道绑定取流。外部回调由鉴权层补齐节点。
func (a *Adapter) streamChannel(ctx context.Context, node, app, stream string) (*ipc.Channel, error) {
	if app != "live" || stream == "" {
		return nil, nil
	}
	ch := new(ipc.Channel)
	if err := a.adapter.Store().Channel().Get(ctx, ch, orm.Where("id=?", stream)); err != nil {
		return nil, err
	}
	if ch.GetType() != ipc.TypeOnvif || ch.ID != stream || node != "" && node != sms.ResolveMediaServerID(ch.Config.MediaServerID) {
		return nil, nil
	}
	return ch, nil
}

func (a *Adapter) OnStreamChanged(ctx context.Context, app, stream string) error {
	return a.OnStreamChangedOnMediaServer(ctx, "", app, stream)
}

func (a *Adapter) OnStreamChangedOnMediaServer(ctx context.Context, node, app, stream string) error {
	ch, err := a.streamChannel(ctx, node, app, stream)
	if err != nil || ch == nil {
		return err
	}
	return a.adapter.UpdateONVIFPlaying(ctx, ch, false)
}

func (a *Adapter) OnStreamNotFound(ctx context.Context, app, stream string) error {
	return a.OnStreamNotFoundOnMediaServer(ctx, "", app, stream)
}

func (a *Adapter) OnStreamNotFoundOnMediaServer(ctx context.Context, node, app, stream string) error {
	ch, err := a.streamChannel(ctx, node, app, stream)
	if err != nil || ch == nil {
		return err
	}
	release := a.lockDevice(ch.DID)
	defer release()
	uri, err := a.streamURILocked(ctx, ch.DID, ch.ChannelID)
	if err != nil {
		return err
	}
	// 等待设备锁和相机响应期间可能发生改绑，禁止用旧地址在新节点创建代理。
	current, err := a.streamChannel(ctx, node, app, stream)
	if err != nil || current == nil || !current.SameONVIFSource(ch) {
		return err
	}
	target, err := a.sms.GetMediaServer(ctx, sms.ResolveMediaServerID(ch.Config.MediaServerID))
	if err != nil {
		return err
	}
	if _, err = a.sms.CreateStreamProxy(target, sms.AddStreamProxyRequest{URL: uri, App: app, Stream: stream}); err != nil {
		return err
	}
	if err = a.adapter.UpdateONVIFPlaying(ctx, ch, true); err != nil {
		slog.ErrorContext(ctx, "编辑播放状态失败", "err", err)
	}
	return nil
}
