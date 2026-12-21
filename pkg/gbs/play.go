package gbs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/gbs/m"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

type PlayInput struct {
	Channel            *ipc.Channel
	SMS                *sms.MediaServer
	ResolveMediaServer MediaServerResolver
	StreamMode         int8
	// WaitMedia 在返回播放成功前确认媒体节点已收到流。
	WaitMedia bool
	// 下列字段仅供 2022 多路径级联创建相互隔离的下级媒体会话。
	sessionKey    string
	streamID      string
	audioOnly     bool
	preferredPath string
	routeResponse *sip.Response
}

// MediaServerResolver 在取得通道媒体锁后解析实际节点，避免使用锁外旧快照。
type MediaServerResolver func(context.Context) (*sms.MediaServer, error)

func resolveMediaServerAfterLock(ctx context.Context, current *sms.MediaServer, resolver MediaServerResolver) (*sms.MediaServer, error) {
	if resolver == nil {
		return current, nil
	}
	server, err := resolver(ctx)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, fmt.Errorf("media server is unavailable")
	}
	return server, nil
}

type StopPlayInput struct {
	Channel *ipc.Channel
	// sessionKey 为空时使用普通实时点播兼容键。
	sessionKey string
	// skipLinkedVoice 由 Broadcast 主清理流程设置，避免标准 Talk 两条链路互相递归停止。
	skipLinkedVoice bool
}

func resolvePlaySessionKey(deviceID, channelID, sessionKey string) string {
	if key := strings.TrimSpace(sessionKey); key != "" {
		return key
	}
	return "play:" + deviceID + ":" + channelID
}

// stopPlay 不加锁的
func (g *GB28181API) stopPlay(ch *Channel, in *StopPlayInput) error {
	return g.stopPlayContext(context.Background(), ch, in)
}

func (g *GB28181API) stopPlayContext(ctx context.Context, _ *Channel, in *StopPlayInput) error {
	if in == nil || in.Channel == nil {
		return fmt.Errorf("invalid stop play input")
	}
	key := resolvePlaySessionKey(in.Channel.DeviceID, in.Channel.ChannelID, in.sessionKey)
	stream, ok := g.streams.Load(key)
	if !ok {
		return nil
	}
	if stream == nil {
		g.streams.CompareAndDelete(key, nil)
		return nil
	}
	g.markMediaStreamStopped(stream, "stopped_by_user", false)
	complete, cleanupErr := g.cleanupMediaStreamContext(ctx, key, stream)
	if cleanupErr != nil {
		return cleanupErr
	}
	if !complete {
		return fmt.Errorf("media cleanup remains pending")
	}
	if !in.skipLinkedVoice {
		g.stopStandardTalkForPlayKey(key)
	}
	return nil
}

// StopPlay 加锁的停止播放
func (g *GB28181API) StopPlay(ctx context.Context, in *StopPlayInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if in == nil || in.Channel == nil {
		return fmt.Errorf("invalid stop play input")
	}
	ch, ok := g.svr.memoryStorer.GetChannel(in.Channel.DeviceID, in.Channel.ChannelID)
	if !ok {
		return ErrDeviceNotExist
	}

	unlock, err := ch.device.lockMediaContext(ctx, ch.ChannelID)
	if err != nil {
		return err
	}
	defer unlock()

	err = g.stopPlayContext(ctx, ch, in)
	persistErr := g.persistChannelIdleIfNoActive(ctx, in.Channel.DeviceID, in.Channel.ChannelID)
	return errors.Join(err, persistErr)
}

func (g *GB28181API) Play(in *PlayInput) error {
	return g.PlayContext(context.Background(), in)
}

// PlayContext 启动实时点播并允许调用方取消 SIP INVITE 等待。
func (g *GB28181API) PlayContext(ctx context.Context, in *PlayInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if in == nil || in.Channel == nil {
		return fmt.Errorf("invalid play input")
	}
	log := slog.With("deviceID", in.Channel.DeviceID, "channelID", in.Channel.ChannelID)
	log.Info("开始播放流程")
	ch, ok := g.svr.memoryStorer.GetChannel(in.Channel.DeviceID, in.Channel.ChannelID)
	if !ok {
		log.Error("通道不存在")
		return ErrChannelNotExist
	}
	if err := ValidateRTPStreamMode(in.StreamMode); err != nil {
		return err
	}

	unlock, err := ch.device.lockMediaContext(ctx, ch.ChannelID)
	if err != nil {
		return err
	}
	defer unlock()
	in.SMS, err = resolveMediaServerAfterLock(ctx, in.SMS, in.ResolveMediaServer)
	if err != nil {
		return err
	}
	return g.playNoLock(ctx, ch, in)
}

func (g *GB28181API) playNoLock(ctx context.Context, ch *Channel, in *PlayInput) error {
	log := slog.With("deviceID", in.Channel.DeviceID, "channelID", in.Channel.ChannelID)
	operation, releaseOperation := g.trackPendingDeviceRequest(ctx, in.Channel.DeviceID, in.Channel.ChannelID)
	defer releaseOperation()
	requestCtx := operation.Context(ctx)
	if !ch.device.IsOnlineNow() {
		return ErrDeviceOffline
	}
	if err := g.requireMediaTransport(in.Channel.DeviceID, in.StreamMode, "实时点播"); err != nil {
		return err
	}

	// 附录 K/L 要求相同媒体流发送方标识只向设备发起一次请求，由平台完成媒体分发。
	// 已成功建立的同键直播直接复用；仅清理未完成或已停止的残留会话。
	key := resolvePlaySessionKey(in.Channel.DeviceID, in.Channel.ChannelID, in.sessionKey)
	var (
		stream *Streams
		ok     bool
	)
	streamID := strings.TrimSpace(in.streamID)
	if streamID == "" {
		streamID = in.Channel.ID
	}
	candidate := &Streams{DeviceID: in.Channel.DeviceID, ChannelID: in.Channel.ChannelID, StreamID: streamID, mediaServer: in.SMS, sessionKey: key}
	if !operation.Deliver(func() {
		stream, ok = g.streams.LoadOrStore(key, candidate)
	}) {
		return operation.Cause()
	}
	if ok {
		if stream != nil && stream.Resp != nil && !g.mediaStreamStopping(stream) && in.WaitMedia {
			if in.SMS == nil || stream.mediaServer == nil || !mediaServerEventMatches(stream.mediaServer, in.SMS.ID) {
				return fmt.Errorf("直播正在其他媒体节点上运行")
			}
			if err := g.waitPlayMedia(requestCtx, key, stream, time.Second); err != nil {
				if !errors.Is(err, errPlayMediaTimeout) {
					return operation.ErrorOr(err)
				}
				if err := requestCtx.Err(); err != nil {
					return err
				}
				g.endMissingPlay(key, stream, "missing_on_reuse")
			}
		}
		if stream != nil && stream.Resp != nil && !g.mediaStreamStopping(stream) {
			if !operation.Deliver(func() {}) {
				return operation.Cause()
			}
			log.Debug("PLAY 复用已存在流", "stream_id", stream.StreamID)
			return nil
		}
		log.Warn("PLAY 清理未完成或已停止的残留流")
		if err := g.stopPlayContext(requestCtx, ch, &StopPlayInput{
			Channel: in.Channel, sessionKey: in.sessionKey,
		}); err != nil {
			return operation.ErrorOr(fmt.Errorf("cleanup previous Play session: %w", err))
		}
		stream = candidate
		if !operation.Deliver(func() {
			stream, ok = g.streams.LoadOrStore(key, stream)
		}) {
			return operation.Cause()
		}
		if ok {
			return operation.ErrorOr(fmt.Errorf("Play session was replaced concurrently"))
		}
	}
	// SSRC 在打开 ZLM RTP 端口前生成并绑定，避免不同设备向同一端口串流。
	ssrc, releaseSSRC, err := g.reserveSSRC(0)
	if err != nil {
		g.compareAndDeleteChannelStream(key, stream)
		return operation.ErrorOr(err)
	}
	if err := stream.bindSSRCReservation(ssrc, releaseSSRC); err != nil {
		g.compareAndDeleteChannelStream(key, stream)
		return operation.ErrorOr(err)
	}
	ssrcValue, err := strconv.ParseUint(ssrc, 10, 64)
	if err != nil {
		g.compareAndDeleteChannelStream(key, stream)
		stream.releaseSSRCReservation()
		return operation.ErrorOr(fmt.Errorf("invalid GB28181 SSRC %q: %w", ssrc, err))
	}
	log.Debug("1. 开启RTP服务器等待接收视频流", "ssrc", ssrc)
	localMode, err := g.externalLocalMode(requestCtx, in.Channel.DeviceID, in.StreamMode, "live")
	if err != nil {
		g.compareAndDeleteChannelStream(key, stream)
		stream.releaseSSRCReservation()
		return err
	}
	tcpRTCP := shouldEnableTCPRTCP(g.getDeviceGBProtocolVersion(in.Channel.DeviceID), in.StreamMode != 0)
	// 开启RTP服务器等待接收视频流
	resp, err := openRTPServerContext(requestCtx, g.sms, in.SMS, zlm.OpenRTPServerRequest{
		TCPMode:  localMode,
		StreamID: streamID,
		SSRC:     ssrcValue,
		TCPRTCP:  tcpRTCP,
	})
	if err != nil {
		log.Debug("1.1. 开启RTP服务器失败", "err", err)
		// 如果是因为流已存在，先关闭再重新打开
		if strings.Contains(err.Error(), "already exists") || strings.Contains(err.Error(), "-300") {
			log.Info("RTP服务器已存在，尝试关闭后重新打开", "stream_id", streamID)
			// 关闭旧的 RTP 服务器
			_, closeErr := closeRTPServerContext(requestCtx, g.sms, in.SMS, zlm.CloseRTPServerRequest{
				StreamID: streamID,
			})
			if closeErr != nil {
				log.Warn("关闭旧的RTP服务器失败", "err", closeErr)
			} else {
				log.Info("已关闭旧的RTP服务器，等待清理")
				// 等待一小段时间让 ZLM 清理资源
				timer := time.NewTimer(500 * time.Millisecond)
				select {
				case <-requestCtx.Done():
					timer.Stop()
					g.compareAndDeleteChannelStream(key, stream)
					stream.releaseSSRCReservation()
					return operation.Cause()
				case <-timer.C:
				}
			}
			// 重新打开 RTP 服务器
			resp, err = openRTPServerContext(requestCtx, g.sms, in.SMS, zlm.OpenRTPServerRequest{
				TCPMode:  localMode,
				StreamID: streamID,
				SSRC:     ssrcValue,
				TCPRTCP:  tcpRTCP,
			})
			if err != nil {
				log.Debug("1.2. 重新开启RTP服务器失败", "err", err)
				g.compareAndDeleteChannelStream(key, stream)
				stream.releaseSSRCReservation()
				return operation.ErrorOr(err)
			}
			log.Info("成功重新打开RTP服务器", "port", resp.Port)
		} else {
			g.compareAndDeleteChannelStream(key, stream)
			stream.releaseSSRCReservation()
			return operation.ErrorOr(err)
		}
	}

	if err := g.prepareExternalReceive(requestCtx, stream, in.StreamMode, "live", shouldEnableTCPRTCP(g.getDeviceGBProtocolVersion(in.Channel.DeviceID), in.StreamMode != 0), resp); err != nil {
		return errors.Join(err, g.cleanupFailedMediaStart(key, stream, "gateway_prepare_failed"))
	}

	log.Debug("2. 发送SDP请求", "port", resp.Port)
	sipStarted := time.Now()
	if err := g.sipPlayPush2(requestCtx, ch, in, resp.Port, stream); err != nil {
		traceSIP(ctx, sipStarted, true)
		log.Debug("2.1. 发送SDP请求失败", "err", err)
		cleanupErr := g.cleanupFailedMediaStart(key, stream, "start_failed")
		return errors.Join(operation.ErrorOr(err), cleanupErr)
	}

	traceSIP(ctx, sipStarted, false)
	if in.WaitMedia {
		if err := g.waitPlayMedia(requestCtx, key, stream, 8*time.Second); err != nil {
			cleanupErr := g.cleanupFailedMediaStart(key, stream, "media_start_failed")
			idleErr := g.persistChannelIdleIfNoActive(g.mediaPersistenceContext(), stream.DeviceID, stream.ChannelID)
			return errors.Join(operation.ErrorOr(err), cleanupErr, idleErr)
		}
	}
	var persistErr error
	streamPublished := false
	if !operation.Deliver(func() {
		streamPublished, persistErr = g.commitChannelStreamStart(requestCtx, key, stream)
	}) {
		cleanupErr := g.stopPlayContext(g.mediaPersistenceContext(), ch, &StopPlayInput{
			Channel: in.Channel, sessionKey: in.sessionKey,
		})
		idleErr := g.persistChannelIdleIfNoActive(g.mediaPersistenceContext(), in.Channel.DeviceID, in.Channel.ChannelID)
		return errors.Join(operation.Cause(), cleanupErr, idleErr)
	}
	if !streamPublished {
		if in.WaitMedia {
			return errPlayEnded
		}
		return nil
	}
	if persistErr != nil {
		cleanupErr := g.stopPlayContext(g.mediaPersistenceContext(), ch, &StopPlayInput{
			Channel: in.Channel, sessionKey: in.sessionKey,
		})
		idleErr := g.persistChannelIdleIfNoActive(g.mediaPersistenceContext(), in.Channel.DeviceID, in.Channel.ChannelID)
		return errors.Join(fmt.Errorf("persist playing state: %w", persistErr), cleanupErr, idleErr)
	}

	stream.playReady.Store(true)
	return nil
}

// GetIP 判断输入字符串并返回对应的 IP 地址。
// 输入可以是 IPv4、IPv6、域名或非法值；域名同时存在两种地址时优先 IPv4。
func GetIP(input string) (string, error) {
	slog.Info("开始域名解析", "输入", input)
	input = strings.TrimSpace(input)
	if input == "" {
		slog.Error("输入为空字符串")
		return input, fmt.Errorf("输入为空")
	}
	if strings.HasPrefix(input, "[") && strings.HasSuffix(input, "]") {
		input = strings.TrimSuffix(strings.TrimPrefix(input, "["), "]")
	}

	// 字面 IP 直接规范化；IPv4-mapped IPv6 仍按 IPv4 返回。
	if ip := net.ParseIP(input); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			return ipv4.String(), nil
		}
		return ip.String(), nil
	}

	// 尝试解析为域名
	ips, err := net.LookupIP(input)
	if err != nil {
		slog.Error("域名解析失败", "域名", input, "错误", err)
		return input, fmt.Errorf("无法解析域名: %w", err)
	}

	// 一次遍历，记住首个 IPv6 地址并继续查找优先的 IPv4。
	var fallback net.IP
	for _, candidate := range ips {
		if v4 := candidate.To4(); v4 != nil {
			return v4.String(), nil
		}
		if fallback == nil && candidate.To16() != nil {
			fallback = candidate
		}
	}
	if fallback != nil {
		slog.Warn("域名只解析到IPv6地址", "域名", input)
		return fallback.String(), nil
	}

	slog.Error("域名没有解析到任何IP地址", "域名", input)
	return input, fmt.Errorf("域名没有解析到IP地址")
}

func (g *GB28181API) sipPlayPush2(ctx context.Context, ch *Channel, in *PlayInput, port int, stream *Streams) error {
	cfg := g.configSnapshot()
	if cfg == nil {
		return fmt.Errorf("SIP configuration is unavailable")
	}
	// 获取配置值
	ipstr, port := g.mediaSDPEndpoint(stream, in.SMS.GetSDPIP(), port)
	ip4str, err := GetIP(ipstr)
	if err != nil {
		slog.Error("域名解析失败", "域名", ipstr, "错误", err)
		return err
	}
	slog.Info("域名解析成功", "原始域名", ipstr, "解析IP", ip4str)

	ssrc := stream.ssrc
	version := g.getDeviceGBProtocolVersion(in.Channel.DeviceID)
	h265Disabled := g.isDeviceCapabilityDisabled(in.Channel.DeviceID, "h265")
	if in.preferredPath != "" && version != GBVersion30 {
		return fmt.Errorf("X-PreferredPath requires downstream protocol 3.0, got %s", version)
	}
	body, err := buildGBSDP(gbSDPInput{
		Version:      version,
		SessionName:  historyModePlay,
		ChannelID:    ch.ChannelID,
		IP:           ip4str,
		Port:         port,
		StreamMode:   in.StreamMode,
		SSRC:         ssrc,
		AudioOnly:    in.audioOnly,
		H265Disabled: h265Disabled,
		AACDisabled:  g.isDeviceCapabilityDisabled(in.Channel.DeviceID, "aac"),
	})
	if err != nil {
		return err
	}

	slog.Info(">>>", "body", string(body))
	// appending session to byte buffer
	// uri, _ := sip.ParseURI(channel.URIStr)
	// channel.addr = &sip.Address{URI: uri}
	// _serverDevices.addr.Params.Add("tag", sip.String{Str: sip.RandString(20)})
	tx, err := g.svr.wrapRequestContext(ctx, ch, sip.MethodInvite, &sip.ContentTypeSDP, body, func(r *sip.Request) {
		r.AppendHeader(&sip.GenericHeader{HeaderName: "Subject", Contents: buildGBInviteSubject(ch.ChannelID, ssrc, cfg.ID)})
		if in.preferredPath != "" {
			r.AppendHeader(&sip.GenericHeader{HeaderName: cascadePreferredPathHeader, Contents: in.preferredPath})
		}
	})
	if err != nil {
		slog.Error("INVITE 发送失败", "channelID", ch.ChannelID, "ssrc", ssrc, "err", err)
		return err
	}
	resp, err := sipInviteResponseContext(ctx, tx)
	in.routeResponse = resp
	if err != nil {
		slog.Error("INVITE 等待响应失败", "channelID", ch.ChannelID, "ssrc", ssrc, "err", err)
		return err
	}

	stream.cleanupMu.Lock()
	stream.Resp = resp
	if !stream.Stop {
		stream.Status = 0
	}
	if callID, ok := resp.CallID(); ok {
		stream.CallID = normalizeCallID(callID)
	}

	stream.cleanupMu.Unlock()
	mediaType := "video"
	offeredFormats := gbVideoPayloadFormats(version, h265Disabled)
	if in.audioOnly {
		mediaType = "audio"
		offeredFormats = []string{"8"}
	}
	if err := g.ackAndConnectExternalRTP(ctx, tx, resp, in.SMS, stream.StreamID, stream, in.StreamMode, mediaType, ssrc, version, offeredFormats...); err != nil {
		byeErr := g.sendInviteResponseBYE(g.mediaPersistenceContext(), ch, resp)
		g.rememberMediaDialogCleanupResult(stream, resp, byeErr)
		return errors.Join(err, byeErr)
	}
	return nil
}

// SipStopPlay 保留旧接口的处理次序，先关闭媒体流，推流设备再结束对话。
func SipStopPlay(ssrc string) {
	zlmCloseStream(ssrc)
	entry, exists := StreamList.Response.Load(ssrc)
	if !exists {
		return
	}
	stream := entry.(*Streams)
	if stream.StreamType == m.StreamTypePush && !stopLegacyPush(stream) {
		return
	}
	StreamList.Response.Delete(ssrc)
	if stream.T == 0 {
		StreamList.Succ.Delete(stream.ChannelID)
	}
}

// 返回是否已经进入等待响应阶段。发送前失败时保留索引供原调用方重试。
func stopLegacyPush(stream *Streams) bool {
	response := stream.Resp
	device, ok := _activeDevices.Get(stream.DeviceID)
	if !ok {
		return false
	}
	server := defaultSIPServer.Load()
	if server == nil {
		stream.Msg = "SIP server is unavailable"
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), legacyDeviceSIPWriteTimeout)
	defer cancel()
	target := server.dialogTarget(stream.DeviceID, stream.ChannelID)
	setDestination := func(req *sip.Request) error {
		if req.Destination() == nil {
			req.SetDestination(device.source)
		}
		return nil
	}
	tx, err := server.requestFromResponsePreparedContext(ctx, target, sip.MethodBYE, response, setDestination)
	if err != nil {
		stream.Msg = err.Error()
		return false
	}
	if _, err = sipResponse(tx); err != nil {
		stream.Msg = err.Error()
	} else {
		stream.Status, stream.Stop = 1, true
	}
	return true
}
