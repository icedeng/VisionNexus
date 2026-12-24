package sms

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/notify"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

// 给 WebRTC 预留首端口，其余端口供国标收流。首端口保留原始数字格式。
func splitFirstPort(value string) (string, string, bool) {
	left, right, found := strings.Cut(value, "-")
	if !found {
		return "", "", false
	}
	first := strings.TrimSpace(left)
	low, err := strconv.Atoi(first)
	if err != nil || low < 1 {
		return "", "", false
	}
	high, err := strconv.Atoi(strings.TrimSpace(right))
	if err != nil || high <= low {
		return "", "", false
	}
	return first, strconv.Itoa(low+1) + "-" + strconv.Itoa(high), true
}

var _ Driver = (*ZLMDriver)(nil)

type ZLMDriver struct {
	preserveFlow           bool
	legacy                 atomic.Pointer[conf.LegacyAPI]
	engine                 zlm.Engine
	noneReaderDelaySeconds atomic.Int64
}

// 在节点首次连接前设置。旧代理只接受原始配置摘要，保留已有流量回调和阈值。
func (n *NodeManager) PreserveZLMFlow() {
	if d, ok := n.drivers[ProtocolZLMediaKit].(*ZLMDriver); ok {
		d.preserveFlow = true
	}
}

func (d *ZLMDriver) noneReaderDelay() int {
	if seconds := d.noneReaderDelaySeconds.Load(); seconds > 0 {
		return int(seconds)
	}
	return 180
}

func (d *ZLMDriver) setNoneReaderDelay(ms *MediaServer, seconds int) error {
	engine := d.withConfig(ms)
	_, err := engine.SetServerConfig(&zlm.SetServerConfigRequest{
		GeneralStreamNoneReaderDelayMS: new(strconv.Itoa(seconds * 1000)),
	})
	return err
}

// GetStreamLiveAddr implements Driver.
func (d *ZLMDriver) GetStreamLiveAddr(ctx context.Context, ms *MediaServer, httpPrefix, host, app, stream, token string) StreamLiveAddr {
	rtmp, rtsp := ms.Ports.RTMP, ms.Ports.RTSP
	if l := d.legacy.Load(); l != nil && ms.ID == DefaultMediaServerID {
		if l.PublicRTMP > 0 {
			rtmp = l.PublicRTMP
		}
		if l.PublicRTSP > 0 {
			rtsp = l.PublicRTSP
		}
	}
	route := playbackRoute{
		label: "ZLM", path: app + "/" + stream, flvSuffix: ".live.flv",
		rtmpPort: rtmp, rtspPort: rtsp,
	}
	return route.addresses(ms.ID, httpPrefix, host, app, stream, token)
}

func NewZLMDriver() *ZLMDriver {
	return &ZLMDriver{
		engine: zlm.NewEngine(),
	}
}

func (d *ZLMDriver) Protocol() string {
	return ProtocolZLMediaKit
}

func (d *ZLMDriver) withConfig(ms *MediaServer) zlm.Engine {
	return d.engine.SetConfig(zlm.Config{URL: ms.controlURL(), Secret: ms.Secret})
}

func (d *ZLMDriver) Connect(ctx context.Context, ms *MediaServer) error {
	client := d.withConfig(ms)
	config, err := client.GetServerConfig()
	if err != nil {
		return err
	}
	if len(config.Data) == 0 {
		return fmt.Errorf("ZLM 服务节点配置为空")
	}
	node := config.Data[0]
	ports := &ms.Ports
	ports.FLV, ports.WsFLV = ports.HTTP, ports.HTTP
	ports.HTTPS, ports.FLVs, ports.WsFLVs = node.HTTPSslport, node.HTTPSslport, node.HTTPSslport
	ports.RTMP, ports.RTMPs = node.RtmpPort, node.RtmpSslport
	ports.RTSP, ports.RTSPs = node.RtspPort, node.RtspSslport
	ports.RTPPorxy = node.RtpProxyPort
	ms.HookAliveInterval, ms.Status = 10, true
	return nil
}

// 默认节点优先保留已有端口约定；其他节点将首端口留给 WebRTC。
func (d *ZLMDriver) mediaPorts(ms *MediaServer) (rtc, rtp string) {
	if legacy := d.legacy.Load(); ms.ID == DefaultMediaServerID && legacy != nil && legacy.RTCPort > 0 {
		return strconv.Itoa(legacy.RTCPort), legacy.RTPRange
	}
	rtc, rtp, valid := splitFirstPort(ms.RTPPortRange)
	if !valid {
		slog.Warn("ZLM RTPPortRange 解析失败, 保持 rtc 默认端口", "range", ms.RTPPortRange)
		return "", ms.RTPPortRange
	}
	slog.Info("ZLM 将 rtc 端口合并到 RTP 段首位", "rtc.port", rtc, "rtp_proxy.port_range", rtp)
	return rtc, rtp
}

// 在每个节点独立生成配置。空字符串用于清空旧值，nil 表示保持节点原设置。
func (d *ZLMDriver) serverSettings(ms *MediaServer, webhookURL string) zlm.SetServerConfigRequest {
	hookURL := mediaHooks(webhookURL)
	var ips []string
	for _, host := range []string{ms.SDPIP, ms.IP} {
		if host != "" {
			ips = append(ips, host)
		}
	}
	rtcPort, portRange := d.mediaPorts(ms)
	req := zlm.SetServerConfigRequest{
		RtcExternIP: new(strings.Join(ips, ",")),

		GeneralMediaServerID: new(ms.ID),
		HookEnable:           new("1"),
		// 短时播放也需要离开事件，用于估算无人观看倒计时。
		GeneralFlowThreshold: new("0"),
		HookOnFlowReport:     new(hookURL("/on_flow_report")),

		ProtocolEnableTs:      new("0"),
		ProtocolEnableFmp4:    new("0"),
		ProtocolEnableHls:     new("0"),
		ProtocolEnableHlsFmp4: new("1"),
		ProtocolEnableMp4:     new("0"), // 仅通道显式开启时调用 startRecord。
		RtmpEnhanced:          new("1"),

		HookOnPlay:                     new(hookURL("/on_play")),
		HookOnPublish:                  new(hookURL("/on_publish")),
		HookOnStreamNoneReader:         new(hookURL("/on_stream_none_reader")),
		GeneralStreamNoneReaderDelayMS: new(strconv.Itoa(d.noneReaderDelay() * 1000)),
		HookOnStreamNotFound:           new(hookURL("/on_stream_not_found")),
		HookOnRecordTs:                 new(""),
		HookOnRecordMp4:                new(hookURL("/on_record_mp4")),
		HookOnRtspAuth:                 new(""),
		HookOnRtspRealm:                new(""),
		HookOnShellLogin:               new(""),
		HookOnStreamChanged:            new(hookURL("/on_stream_changed")),
		HookOnServerKeepalive:          new(hookURL("/on_server_keepalive")),
		HookOnServerStarted:            new(hookURL("/on_server_started")),
		HookTimeoutSec:                 new("10"),
		HookAliveInterval:              new(fmt.Sprint(ms.HookAliveInterval)),
		ProtocolContinuePushMs:         new("3000"),
		// 手动录像作为消费者，停止录像后重新触发无人观看计时。
		ProtocolMp4AsPlayer: new("1"),
		RtpProxyPortRange:   &portRange,
		FfmpegLog:           new("./fflogs/ffmpeg.log"),

		// 为什么: 低延迟直播优化, 但保留 GOP 缓存保证首画面快速呈现。
		// rtp_proxy.gop_cache 保持默认开启: 新连接进来立刻下发最近一个 I 帧缓冲, 首帧延迟 <1s; 由前端追帧消化多余缓冲。
		// protocol.add_mute_audio=0: 无音频时不插静音帧, 免去等待音频同步的额外延迟。
		// rtp.lowLatency=1/rtsp.lowLatency=1: 开启 ZLM 自身的低延迟标志, 关闭 RTP 累积缓冲策略。
		// general.unready_frame_cache=50: 流未 ready 期间最多缓 50 帧(约 2 秒), 避免冷启动积压过多历史帧。
		// general.mergeWriteMS=100: 写合并控制在 100ms, 平衡 TCP 发包碎片与延迟(默认 300ms 偏高)。
		ProtocolAddMuteAudio:     new("0"),
		RtpLowLatency:            new("1"),
		RtspLowLatency:           new("1"),
		GeneralUnreadyFrameCache: new("50"),
		GeneralMergeWriteMS:      new("100"),
		GeneralListenIP:          new("0.0.0.0"),

		// 录像配置
		// 移除默认的 "record" 目录层级，简化路径结构
		RecordAppName:    new(""),
		RecordFastStart:  new("1"), // moov 写在开头，便于流式播放
		RecordEnableFmp4: new("0"), // 保持普通 MP4 文件，直播 HLS 单独启用 fMP4。
	}
	if rtcPort != "" {
		req.RtcPort, req.RtcTCPPort = &rtcPort, &rtcPort
	}
	if d.preserveFlow && ms.ID == DefaultMediaServerID {
		req.GeneralFlowThreshold, req.HookOnFlowReport = nil, nil
	}
	return req
}

func (d *ZLMDriver) Setup(ctx context.Context, ms *MediaServer, webhookURL string) error {
	engine := d.withConfig(ms)
	req := d.serverSettings(ms, webhookURL)
	// 旧端口读取失败不阻止更新，但不能据此推断需要重启。
	var before string
	if snapshot, err := engine.GetServerConfig(); err == nil && len(snapshot.Data) > 0 {
		before = snapshot.Data[0].RtcPort
	}
	applied, err := engine.SetServerConfig(&req)
	if err != nil {
		return err
	}
	slog.Info("ZLM 服务节点配置设置成功", "changed", applied.Changed)
	if req.RtcPort == nil || before == "" || before == *req.RtcPort {
		return nil
	}
	target := *req.RtcPort
	slog.Info("ZLM rtc.port 变更, 重启 MediaServer 以重绑 UDP/TCP 端口", "from", before, "to", target)
	if err := engine.RestartServer(); err != nil {
		const warning = "ZLM 重启调用失败, WebRTC 可能因端口未重绑而黑屏, 请手动重启容器"
		slog.Warn(warning, "err", err)
		notify.Warn(warning)
		return nil
	}
	waitZLMReady(ctx, engine, target)
	return nil
}

// 重启异步完成，每次请求结束后留出半秒恢复时间。
func waitZLMReady(ctx context.Context, engine zlm.Engine, expectRtcPort string) {
	started := time.Now()
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	for time.Since(started) < 10*time.Second {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			result, err := engine.GetServerConfig()
			if err == nil && len(result.Data) > 0 && result.Data[0].RtcPort == expectRtcPort {
				slog.Info("ZLM 重启就绪, rtc.port 已生效", "rtc.port", expectRtcPort)
				return
			}
			timer.Reset(500 * time.Millisecond)
		}
	}

	slog.Warn("等待 ZLM 重启就绪超时, 建议检查容器状态", "expect_rtc_port", expectRtcPort)
	notify.Warn(fmt.Sprintf("等待 ZLM 重启就绪超时 (期望 rtc.port=%s), 建议检查容器状态", expectRtcPort))
}

func (d *ZLMDriver) Ping(ctx context.Context, ms *MediaServer) error {
	client := d.withConfig(ms)
	_, err := client.GetServerConfig()
	return err
}

func (d *ZLMDriver) OpenRTPServer(ctx context.Context, ms *MediaServer, req *zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error) {
	engine := d.withConfig(ms)
	return engine.OpenRTPServerContext(ctx, *req)
}

func (d *ZLMDriver) ConnectRTPServer(ctx context.Context, ms *MediaServer, req *zlm.ConnectRTPServerRequest) (*zlm.ConnectRTPServerResponse, error) {
	engine := d.withConfig(ms)
	return engine.ConnectRTPServerContext(ctx, *req)
}

func (d *ZLMDriver) CloseRTPServer(ctx context.Context, ms *MediaServer, req *zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error) {
	engine := d.withConfig(ms)
	return engine.CloseRTPServerContext(ctx, *req)
}

func (d *ZLMDriver) StartSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error) {
	engine := d.withConfig(ms)
	return engine.StartSendRTPContext(ctx, *req)
}

func (d *ZLMDriver) StartSendRTPTalk(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	engine := d.withConfig(ms)
	return engine.StartSendRTPTalkContext(ctx, *req)
}

func (d *ZLMDriver) StopSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	engine := d.withConfig(ms)
	return engine.StopSendRTPContext(ctx, *req)
}

func (d *ZLMDriver) CloseStreams(ctx context.Context, ms *MediaServer, req *zlm.CloseStreamsRequest) (*zlm.CloseStreamsResponse, error) {
	engine := d.withConfig(ms)
	return engine.CloseStreams(*req)
}

func (d *ZLMDriver) AddStreamProxy(ctx context.Context, ms *MediaServer, req *AddStreamProxyRequest) (*zlm.AddStreamProxyResponse, error) {
	engine := d.withConfig(ms)
	timeout := req.TimeoutSec
	if timeout <= 0 {
		timeout = PullTimeoutMs / 1000
	}
	return engine.AddStreamProxy(zlm.AddStreamProxyRequest{
		Vhost:         "__defaultVhost__",
		App:           req.App,
		Stream:        req.Stream,
		URL:           req.URL,
		RTPType:       req.RTPType,
		RetryCount:    3,
		TimeoutSec:    timeout,
		EnableHLSFMP4: new(true),
		EnableAudio:   new(true),
		EnableRTSP:    new(true),
		EnableRTMP:    new(true),
		AddMuteAudio:  new(true),
		AutoClose:     new(true),
	})
}

func (d *ZLMDriver) GetSnapshot(ctx context.Context, ms *MediaServer, req *GetSnapRequest) ([]byte, error) {
	engine := d.withConfig(ms)
	return engine.GetSnap(req.GetSnapRequest)
}

// GetMediaInfo 获取指定流的详细音视频轨道信息
func (d *ZLMDriver) GetMediaInfo(ctx context.Context, ms *MediaServer, app, stream string) ([]zlm.MediaItem, error) {
	query := zlm.GetMediaInfoRequest{App: app, Stream: stream, Vhost: "__defaultVhost__", Schema: "rtsp"}
	client := d.withConfig(ms)
	reply, err := client.GetMediaInfoContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return reply.Data, nil
}

// StartRecord 开始录制，通知 ZLM 对指定流进行 MP4 录制
func (d *ZLMDriver) StartRecord(ctx context.Context, ms *MediaServer, req *zlm.StartRecordRequest) (*zlm.StartRecordResponse, error) {
	engine := d.withConfig(ms)
	return engine.StartRecord(*req)
}

// StopRecord 停止录制
func (d *ZLMDriver) StopRecord(ctx context.Context, ms *MediaServer, req *zlm.StopRecordRequest) (*zlm.StopRecordResponse, error) {
	engine := d.withConfig(ms)
	return engine.StopRecord(*req)
}

// GetMediaList 批量获取所有在线流列表（含录制状态）
func (d *ZLMDriver) GetMediaList(ctx context.Context, ms *MediaServer) (*zlm.GetMediaListResponse, error) {
	engine := d.withConfig(ms)
	return engine.GetMediaListContext(ctx)
}
