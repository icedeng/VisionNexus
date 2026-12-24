package api

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
)

type WebHookAPI struct {
	smsCore       mediaServerHeartbeater
	ipcCore       ipc.Core
	recordingCore recording.Core
	eventCore     event.Core
	conf          *conf.Bootstrap
	log           *slog.Logger
	gbs           gbMediaLifecycle
	uc            *Usecase

	protocols map[string]ipc.Protocoler
}

type mediaServerHeartbeater interface {
	Keepalive(serverID string)
}

type gbMediaLifecycle interface {
	OnMediaServerStreamChanged(ctx context.Context, mediaServerID, streamID string, active bool, reason string) error
}

func NewWebHookAPI(core sms.Core, conf *conf.Bootstrap, gbs *gbs.Server, ipcBundle IPCBundle, recordingCore recording.Core, eventCore event.Core) WebHookAPI {
	return WebHookAPI{conf: conf, gbs: gbs, smsCore: core, ipcCore: ipcBundle.Core, protocols: ipcBundle.Protocols, log: slog.With("hook", "zlm"), eventCore: eventCore, recordingCore: recordingCore}
}
func registerZLMWebhookAPI(r gin.IRouter, api WebHookAPI, handler ...gin.HandlerFunc) {
	hooks := r.Group("/webhook", handler...)
	media := hooks.Group("", api.mediaServerWebhookAuth())
	for _, route := range []struct {
		path   string
		handle gin.HandlerFunc
	}{
		{"on_server_started", web.WrapH(api.onServerStarted)}, {"on_server_keepalive", web.WrapH(api.onServerKeepalive)},
		{"on_stream_changed", web.WrapH(api.onStreamChanged)}, {"on_publish", web.WrapH(api.onPublish)}, {"on_play", web.WrapH(api.onPlay)},
		{"on_flow_report", web.WrapH(api.onFlowReport)},
		{"on_stream_none_reader", web.WrapH(api.onStreamNoneReader)}, {"on_rtp_server_timeout", web.WrapH(api.onRTPServerTimeout)},
		{"on_stream_not_found", web.WrapH(api.onStreamNotFound)}, {"on_record_mp4", web.WrapH(api.onRecordMP4)},
	} {
		media.POST("/"+route.path, route.handle)
	}
	receive := sharedSecretAuth(func() string { return api.conf.Server.Webhook.RecvSecret })
	hooks.POST("/events", receive, api.onWebhookEvents)
}
func hookChannelType(ch *ipc.Channel, stream string) string {
	if ch == nil {
		return ipc.GetType(stream)
	}
	return ch.GetType()
}

// 节点已通过鉴权仍可能上报同名流。录像和播放状态变更前先核对通道归属。
func ignoreChannelHook(ch *ipc.Channel, node, app, stream string) bool {
	switch hookChannelType(ch, stream) {
	case ipc.TypeOnvif:
		return ch == nil || app != "live" || stream != ch.ID || sms.ResolveMediaServerID(node) != channelMediaServerID(ch)
	case ipc.TypeRTSP, ipc.TypeRTMP:
		return !ch.MatchesStream(node, app, stream)
	}
	return false
}

// onServerStarted godoc
// @Summary ZLM 服务启动回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_server_started [post]
func (w WebHookAPI) onServerStarted(c *gin.Context, _ *struct{}) (DefaultOutput, error) {
	w.log.InfoContext(c.Request.Context(), "webhook onServerStarted")
	if gb, ok := w.gbs.(interface{ OnMediaServerRestarted(string) }); ok {
		gb.OnMediaServerRestarted(c.GetString("webhook_media_server_id"))
	}
	// 仅当前节点的 RTMP 通道离线
	if err := w.ipcCore.BatchOfflineRTMPOnMediaServer(c.Request.Context(), c.GetString("webhook_media_server_id")); err != nil {
		w.log.ErrorContext(c.Request.Context(), "webhook onServerStarted", "err", err)
	}

	return newDefaultOutputOK(), nil
}

// onServerKeepalive 服务器定时上报时间，上报间隔可配置，默认 10s 上报一次
// https://docs.zlmediakit.com/zh/guide/media_server/web_hook_api.html#_16%E3%80%81on-server-keepalive
// onServerKeepalive godoc
// @Summary ZLM 服务心跳回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onServerKeepaliveInput true "ZLM 心跳数据"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_server_keepalive [post]
func (w WebHookAPI) onServerKeepalive(_ *gin.Context, in *onServerKeepaliveInput) (DefaultOutput, error) {
	serverID := ""
	if in != nil {
		serverID = strings.TrimSpace(in.MediaServerID)
	}
	if serverID == "" {
		serverID = sms.DefaultMediaServerID
	}
	w.smsCore.Keepalive(serverID)
	return newDefaultOutputOK(), nil
}

// onPublish rtsp/rtmp/rtp 推流鉴权事件。
// https://docs.zlmediakit.com/zh/guide/media_server/web_hook_api.html#_7%E3%80%81on-publish
// onPublish godoc
// @Summary ZLM 推流鉴权回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onPublishInput true "推流信息"
// @Success 200 {object} onPublishOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_publish [post]
func (w WebHookAPI) onPublish(c *gin.Context, in *onPublishInput) (*onPublishOutput, error) {
	ctx := c.Request.Context()
	w.log.Info("webhook onPublish", "app", in.App, "stream", in.Stream, "schema", in.Schema, "mediaServerID", in.MediaServerID)

	result := &onPublishOutput{DefaultOutput: newDefaultOutputOK()}
	ch, _ := w.ipcCore.GetChannelByAppStreamOrID(ctx, in.App, in.Stream)
	driver := w.protocols[hookChannelType(ch, in.Stream)]
	publisher, ok := driver.(ipc.OnPublisher)
	// 编码器只能发布已建档的 RTMP 通道，其他协议的内部收流仍由原驱动处理。
	if (strings.EqualFold(in.Schema, "rtmp") || strings.EqualFold(in.Schema, "rtmps")) && (ch == nil || ch.GetType() != ipc.TypeRTMP || !ok) {
		result.DefaultOutput = DefaultOutput{Code: 1, Msg: "推流通道不存在或不可用"}
		return result, nil
	}
	if !ok {
		return result, nil
	}
	values, err := url.ParseQuery(in.Params)
	if err == nil {
		attrs := make(map[string]string, len(values)+1)
		for key := range values {
			attrs[key] = values.Get(key)
		}
		attrs["media_server_id"] = in.MediaServerID
		var allowed bool
		allowed, err = publisher.OnPublish(ctx, in.App, in.Stream, attrs)
		if !allowed && err == nil {
			err = fmt.Errorf("鉴权失败")
		}
	}
	if err != nil {
		result.DefaultOutput = DefaultOutput{Code: 1, Msg: err.Error()}
	}
	return result, nil
}

// Lalmax 使用成对的 app_name 和 stream_name，不能混用两套字段。
func hookStream(app, stream, appName, streamName string) (string, string) {
	if streamName != "" {
		return appName, streamName
	}
	return app, stream
}

// onStreamChanged 由流注册和注销通知驱动录像与通道状态。
// onStreamChanged godoc
// @Summary ZLM 流注册变更回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onStreamChangedInput true "流变更信息"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_stream_changed [post]
func (w WebHookAPI) onStreamChanged(c *gin.Context, in *onStreamChangedInput) (DefaultOutput, error) {
	ctx := c.Request.Context()
	w.log.InfoContext(ctx, "webhook onStreamChanged", "app", in.App, "stream", in.Stream, "schema", in.Schema, "mediaServerID", in.MediaServerID, "regist", in.Regist)

	app, stream := hookStream(in.App, in.Stream, in.AppName, in.StreamName)
	if w.uc != nil && in.StreamName == "" {
		w.uc.SMSAPI.smsCore.ObserveStreamIdle(in.MediaServerID, in.Vhost, app, stream, in.Regist && in.TotalReaderCount == 0 && in.ReaderCount == 0)
	}
	// 通过 app+stream 查询通道获取类型，支持自定义 app/stream
	ch, lookupErr := w.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if ignoreChannelHook(ch, in.MediaServerID, app, stream) {
		return newDefaultOutputOK(), nil
	}
	channelType := hookChannelType(ch, stream)
	// 指定路径级联和语音级联使用独立的 cascade-* 流 ID，不对应持久化通道，
	// 因此不能依赖 channelType 才把媒体生命周期事件交给 GB28181 会话层。
	if channelType != ipc.TypeGB28181 && w.gbs != nil {
		reason := "stream_unregistered"
		if in.Regist {
			reason = "stream_registered"
		}
		if err := w.gbs.OnMediaServerStreamChanged(ctx, in.MediaServerID, stream, in.Regist, reason); err != nil {
			w.log.WarnContext(ctx, "handle unpersisted GB28181 media lifecycle", "stream", stream, "active", in.Regist, "reason", reason, "err", err)
		}
	}

	if in.Regist {
		if channelType == ipc.TypeGB28181 && w.gbs != nil {
			if err := w.gbs.OnMediaServerStreamChanged(ctx, in.MediaServerID, stream, true, "stream_registered"); err != nil {
				w.log.WarnContext(ctx, "handle GB28181 media registration", "stream", stream, "err", err)
			}
		}
		// 流注册时根据录像模式决定是否启动录制
		if lookupErr != nil {
			w.log.WarnContext(ctx, "获取通道信息失败，不自动启动录制", "stream", stream, "err", lookupErr)
			return newDefaultOutputOK(), nil
		}

		if !ch.Ext.IsNoneRecord() {
			// 保持既有行为：always 在流注册时启动录制，none 不录制。
			if err := w.recordingCore.StartRecordingOnNode(ctx, recording.ChannelInfo{MediaServerID: in.MediaServerID, Vhost: in.Vhost, Type: channelType, App: app, Stream: stream}); err != nil {
				w.log.WarnContext(ctx, "启动录制失败", "stream", stream, "err", err)
			}
			w.log.InfoContext(ctx, "自动启动录制（always模式）", "stream", stream)
		}
		return newDefaultOutputOK(), nil
	}

	// ZLM 按输出协议分别通知注销，源释放时会自行封装 MP4 并回调 on_record_mp4。
	// 此时再按流名停录会重复请求已释放的源，也可能误停刚重连的流。保留 Lalmax 的显式停录。
	if in.StreamName != "" {
		if err := w.recordingCore.StopRecordingOnNode(ctx, recording.ChannelInfo{MediaServerID: in.MediaServerID, Vhost: in.Vhost, App: app, Stream: stream}); err != nil {
			w.log.WarnContext(ctx, "停止录制失败", "stream", stream, "err", err)
		}
	}

	// 注销时由各协议适配器更新状态。
	protocol, ok := w.protocols[channelType]
	if ok {
		var err error
		// 录像停止期间通道可能已经改绑，应使用回调开始时的通道快照。
		if stopped, ok := protocol.(interface {
			OnStreamStopped(context.Context, *ipc.Channel) error
		}); ok && ch != nil {
			err = stopped.OnStreamStopped(ctx, ch)
		} else if aware, supported := protocol.(ipc.MediaServerAwareHooker); supported {
			err = aware.OnStreamChangedOnMediaServer(ctx, in.MediaServerID, app, stream)
		} else {
			err = protocol.OnStreamChanged(ctx, app, stream)
		}
		if err != nil {
			slog.ErrorContext(ctx, "webhook onStreamChanged", "err", err)
		}
	}
	return newDefaultOutputOK(), nil
}

// onPlay rtsp/rtmp/http-flv/ws-flv/hls 播放触发播放器身份验证事件。
// 播放流时会触发此事件。如果流不存在，则首先触发 on_play 事件，然后触发 on_stream_not_found 事件。
// 播放rtsp流时，如果该流开启了rtsp专用认证（on_rtsp_realm），则不会触发on_play事件。
// https://docs.zlmediakit.com/guide/media_server/web_hook_api.html#_6-on-play
// onPlay godoc
// @Summary ZLM 播放鉴权回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onPublishInput true "播放信息"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_play [post]
func (w WebHookAPI) onPlay(c *gin.Context, in *onPublishInput) (DefaultOutput, error) {
	ctx := c.Request.Context()
	if w.uc != nil {
		w.uc.SMSAPI.smsCore.ObserveStreamIdle(in.MediaServerID, in.Vhost, in.App, in.Stream, false)
	}
	w.log.InfoContext(ctx, "webhook onPlay", "app", in.App, "stream", in.Stream, "schema", in.Schema)

	ch, _ := w.ipcCore.GetChannelByAppStreamOrID(ctx, in.App, in.Stream)
	// on_play 可能先于缺流请求，国标播放状态由已收到媒体的会话提交。
	if hookChannelType(ch, in.Stream) != ipc.TypeGB28181 && !ignoreChannelHook(ch, in.MediaServerID, in.App, in.Stream) {
		w.playing(ctx, ch, in.Stream, true)
	}
	return newDefaultOutputOK(), nil
}

func (w WebHookAPI) onFlowReport(_ *gin.Context, in *onFlowReportInput) (DefaultOutput, error) {
	if in.Player && w.uc != nil {
		w.uc.SMSAPI.smsCore.ObserveStreamIdle(in.MediaServerID, in.Vhost, in.App, in.Stream, true)
	}
	return newDefaultOutputOK(), nil
}

func (w WebHookAPI) playing(ctx context.Context, ch *ipc.Channel, stream string, active bool) {
	if err := w.ipcCore.UpdateStreamPlaying(ctx, ch, stream, active); err != nil {
		w.log.WarnContext(ctx, "更新播放状态失败", "stream", stream, "err", err)
	}
}

// onStreamNoneReader godoc
// @Summary ZLM 无人观看回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onStreamNoneReaderInput true "流信息"
// @Success 200 {object} onStreamNoneReaderOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_stream_none_reader [post]
func (w WebHookAPI) onStreamNoneReader(c *gin.Context, in *onStreamNoneReaderInput) (onStreamNoneReaderOutput, error) {
	ctx := c.Request.Context()
	if w.uc != nil {
		w.uc.SMSAPI.smsCore.ObserveStreamIdle(in.MediaServerID, in.Vhost, in.App, in.Stream, false)
	}
	w.log.InfoContext(ctx, "webhook onStreamNoneReader", "app", in.App, "stream", in.Stream, "mediaServerID", in.MediaServerID)

	ch, err := w.ipcCore.GetChannelByAppStreamOrID(ctx, in.App, in.Stream)
	if ignoreChannelHook(ch, in.MediaServerID, in.App, in.Stream) {
		return onStreamNoneReaderOutput{}, nil
	}
	closeStream := w.uc.Conf.Server.Recording.Disabled
	if !closeStream {
		if err != nil {
			w.log.WarnContext(ctx, "获取通道失败，默认关闭流", "stream", in.Stream, "err", err)
			return onStreamNoneReaderOutput{Close: true}, nil
		}
		closeStream = ch.Ext.IsNoneRecord()
	}
	if closeStream && hookChannelType(ch, in.Stream) != ipc.TypeGB28181 {
		w.playing(ctx, ch, in.Stream, false)
	}
	return onStreamNoneReaderOutput{Close: closeStream}, nil
}

// onRTPServerTimeout godoc
// @Summary ZLM RTP 服务器超时回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onRTPServerTimeoutInput true "RTP 超时信息"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_rtp_server_timeout [post]
func (w WebHookAPI) onRTPServerTimeout(c *gin.Context, in *onRTPServerTimeoutInput) (DefaultOutput, error) {
	w.log.InfoContext(c.Request.Context(), "webhook onRTPServerTimeout", "local_port", in.LocalPort, "ssrc", in.SSRC, "stream_id", in.StreamID, "mediaServerID", in.MediaServerID)
	if w.gbs != nil {
		if err := w.gbs.OnMediaServerStreamChanged(c.Request.Context(), in.MediaServerID, in.StreamID, false, "rtp_server_timeout"); err != nil {
			w.log.WarnContext(c.Request.Context(), "handle GB28181 RTP server timeout", "stream", in.StreamID, "err", err)
		}
	}
	return newDefaultOutputOK(), nil
}

// onStreamNotFound 流不存在事件
// onStreamNotFound godoc
// @Summary ZLM 流不存在回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onStreamNotFoundInput true "流不存在信息"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_stream_not_found [post]
func (w WebHookAPI) onStreamNotFound(c *gin.Context, in *onStreamNotFoundInput) (DefaultOutput, error) {
	ctx := c.Request.Context()
	w.log.InfoContext(ctx, "webhook onStreamNotFound", "app", in.App, "stream", in.Stream, "schema", in.Schema, "mediaServerID", in.MediaServerID)

	if in.StreamName == "" && in.Schema != "rtmp" && in.Schema != "rtsp" {
		return newDefaultOutputOK(), nil
	}
	app, stream := hookStream(in.App, in.Stream, in.AppName, in.StreamName)
	ch, _ := w.ipcCore.GetChannelByAppStreamOrID(ctx, app, stream)
	if ignoreChannelHook(ch, in.MediaServerID, app, stream) {
		return newDefaultOutputOK(), nil
	}
	if driver, ok := w.protocols[hookChannelType(ch, stream)]; ok {
		var failure error
		switch d := driver.(type) {
		case ipc.MediaServerAwareHooker:
			failure = d.OnStreamNotFoundOnMediaServer(ctx, in.MediaServerID, app, stream)
		default:
			failure = driver.OnStreamNotFound(ctx, app, stream)
		}
		if failure != nil {
			slog.InfoContext(ctx, "webhook onStreamNotFound", "err", failure)
		}
	}
	return newDefaultOutputOK(), nil
}

// onRecordMP4 录制 mp4 完成后通知事件
// ZLM 在 MP4 切片完成时会触发此回调，将录像信息入库
// https://docs.zlmediakit.com/zh/guide/media_server/web_hook_api.html#_8%E3%80%81on-record-mp4
// onRecordMP4 godoc
// @Summary ZLM MP4 录像完成回调
// @Tags ZLMWebhook
// @Accept json
// @Produce json
// @Param body body onRecordMP4Input true "录像完成信息"
// @Success 200 {object} DefaultOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /webhook/on_record_mp4 [post]
func (w WebHookAPI) onRecordMP4(c *gin.Context, in *onRecordMP4Input) (DefaultOutput, error) {
	ctx := c.Request.Context()
	w.log.InfoContext(ctx, "webhook onRecordMP4",
		"app", in.App,
		"stream", in.Stream,
		"file_path", in.FilePath,
		"file_size", in.FileSize,
		"time_len", in.TimeLen,
		"start_time", in.StartTime,
	)

	if in.FileSize <= 0 || in.TimeLen <= 0 || math.IsNaN(in.TimeLen) || math.IsInf(in.TimeLen, 0) || in.StartTime <= 0 {
		return DefaultOutput{}, fmt.Errorf("invalid recording metadata")
	}

	// 来源节点由 middleware 独立密钥校验，不能信任请求体自行指定归属。
	source := c.GetString("webhook_media_server_id")
	if source == "" {
		return DefaultOutput{}, fmt.Errorf("recording webhook source is not authenticated")
	}
	if locker, ok := w.smsCore.(interface{ LockMediaServerAssignment() func() }); ok {
		unlock := locker.LockMediaServerAssignment()
		defer unlock()
	}
	location, err := w.recordingCore.DescribeFile(ctx, source, in.Vhost, in.FilePath, in.FileSize)
	if err != nil {
		return DefaultOutput{}, err
	}

	startTime := time.Unix(in.StartTime, 0)
	endTime := startTime.Add(time.Duration(float64(time.Second) * in.TimeLen))
	cid := in.Stream
	if channel, lookupErr := w.ipcCore.GetChannelByAppStreamOrID(ctx, in.App, in.Stream); lookupErr == nil {
		cid = channel.ID
	} else {
		w.log.WarnContext(ctx, "未找到对应通道，使用 stream 作为 CID", "app", in.App, "stream", in.Stream)
	}

	location.CID, location.App, location.Stream = cid, in.App, in.Stream
	location.StartedAt, location.EndedAt = orm.Time{Time: startTime}, orm.Time{Time: endTime}
	location.Duration = in.TimeLen
	if _, err = w.recordingCore.CreateRecording(ctx, &location); err != nil {
		w.log.ErrorContext(ctx, "录像入库失败", "node", source, "err", err)
		return DefaultOutput{}, err
	}

	return newDefaultOutputOK(), nil
}
