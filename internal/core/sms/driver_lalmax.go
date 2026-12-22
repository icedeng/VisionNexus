package sms

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"

	"github.com/icedeng/VisionNexus/pkg/lalmax"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

const (
	PullTimeoutMs = 10000
	PullRetryNum  = 3
)

var _ Driver = (*LalmaxDriver)(nil)

type LalmaxDriver struct {
	engine lalmax.Engine
}

// GetStreamLiveAddr implements Driver.
func (l *LalmaxDriver) GetStreamLiveAddr(ctx context.Context, ms *MediaServer, httpPrefix string, host string, app string, stream string, token string) StreamLiveAddr {
	route := playbackRoute{
		label: "StreamSVR", path: stream, flvSuffix: ".flv",
		rtmpPort: ms.Ports.RTMP, rtspPort: ms.Ports.RTSP,
	}
	return route.addresses(ms.ID, httpPrefix, host, app, stream, token)
}

// GetMediaInfo implements Driver.
func (l *LalmaxDriver) GetMediaInfo(ctx context.Context, ms *MediaServer, app, stream string) ([]zlm.MediaItem, error) {
	if ms == nil {
		return nil, fmt.Errorf("lalmax: media server is required")
	}
	engine := l.withConfig(ms)
	resp, err := engine.ApiStatGroup(ctx, app, stream)
	if err != nil {
		return nil, err
	}
	group := resp.Data
	bitrateKbits := group.Pub.ReadBitrateKbits
	if bitrateKbits <= 0 {
		bitrateKbits = group.Pub.BitrateKbits
	}
	var bytesSpeed uint64
	if bitrateKbits > 0 {
		bytesSpeed = uint64(bitrateKbits) * 1024 / 8
	}
	item := zlm.MediaItem{
		App: group.AppName, Stream: group.StreamName, Schema: strings.ToLower(group.Pub.Protocol),
		Vhost: "__defaultVhost__", OriginTypeStr: group.Pub.Protocol,
		ReaderCount: len(group.Subs), TotalReaderCount: len(group.Subs),
		BytesSpeed: bytesSpeed, TotalBytes: group.Pub.ReadBytesSum,
	}
	if item.App == "" {
		item.App = strings.TrimSpace(app)
	}
	if item.Stream == "" {
		item.Stream = strings.TrimSpace(stream)
	}
	item.Tracks = buildLalmaxMediaTracks(group)
	return []zlm.MediaItem{item}, nil
}

func buildLalmaxMediaTracks(group *lalmax.StatGroup) []zlm.MediaTrack {
	if group == nil {
		return nil
	}
	tracks := make([]zlm.MediaTrack, 0, 2)
	if codec := strings.ToUpper(strings.TrimSpace(group.VideoCodec)); codec != "" {
		codecID := 0
		if codec == "H265" || codec == "HEVC" {
			codecID = 1
		}
		fps := float64(0)
		if count := len(group.FPS); count > 0 {
			fps = float64(group.FPS[count-1].Value)
		}
		tracks = append(tracks, zlm.MediaTrack{CodecID: codecID, CodecIDName: codec, CodecType: 0, Ready: true, FPS: fps, Width: group.VideoWidth, Height: group.VideoHeight})
	}
	if codec := strings.ToUpper(strings.TrimSpace(group.AudioCodec)); codec != "" {
		codecID := -1
		sampleRate := 0
		switch codec {
		case "AAC", "MPEG4-GENERIC":
			codecID = 2
		case "G711A", "PCMA":
			codecID, sampleRate = 3, 8000
		case "G711U", "PCMU":
			codecID, sampleRate = 4, 8000
		case "SVAC", "SVACA":
			codecID, sampleRate = 17, 8000
		case "G722", "G.722", "G722.1", "G.722.1":
			codecID, sampleRate = 18, 16000
		case "G723", "G.723", "G723.1", "G.723.1":
			codecID, sampleRate = 19, 8000
		case "G729", "G.729":
			codecID, sampleRate = 21, 8000
		}
		tracks = append(tracks, zlm.MediaTrack{CodecID: codecID, CodecIDName: codec, CodecType: 1, Ready: true, Channels: 1, SampleRate: sampleRate})
	}
	return tracks
}

// AddStreamProxy implements Driver.
func (l *LalmaxDriver) AddStreamProxy(ctx context.Context, ms *MediaServer, req *AddStreamProxyRequest) (*zlm.AddStreamProxyResponse, error) {
	pull := lalmax.ApiCtrlStartRelayPullReq{StreamName: req.Stream, Url: req.URL, RtspMode: req.RTPType, PullTimeoutMs: PullTimeoutMs, PullRetryNum: PullRetryNum}
	client := l.withConfig(ms)
	reply, err := client.CtrlStartRelayPull(ctx, pull)
	if err != nil {
		return nil, err
	}
	out := new(zlm.AddStreamProxyResponse)
	out.Data.Key = reply.Data.SessionId
	return out, nil
}

// CloseRTPServer implements Driver.
func (l *LalmaxDriver) CloseRTPServer(ctx context.Context, ms *MediaServer, req *zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error) {
	if ms == nil {
		return nil, fmt.Errorf("lalmax: media server is required")
	}
	if req == nil || strings.TrimSpace(req.StreamID) == "" {
		return nil, fmt.Errorf("lalmax: stream_id is required")
	}
	engine := l.withConfig(ms)
	resp, err := engine.ApiCtrlStopRtpPub(ctx, lalmax.ApiCtrlStopRtpPubReq{StreamName: req.StreamID})
	if err != nil {
		return nil, err
	}
	if err := resp.Err(); err != nil {
		if resp.StatusCode() == lalmax.ErrorCodeSessionNotFound {
			return &zlm.CloseRTPServerResponse{Code: 0, Hit: 0}, nil
		}
		return nil, err
	}
	return &zlm.CloseRTPServerResponse{Code: 0, Hit: 1}, nil
}

func (l *LalmaxDriver) StartSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error) {
	if req != nil && req.TCPRTCP {
		return nil, fmt.Errorf("lalmax: RTP/RTCP over RFC 4571 TCP is not supported")
	}
	if ms == nil || req == nil || req.Stream == "" || req.DstURL == "" || req.DstPort <= 0 {
		return nil, fmt.Errorf("lalmax: RTP 发送参数不完整")
	}
	engine := l.withConfig(ms)
	return engine.StartSendRTP(ctx, req)
}

func (l *LalmaxDriver) StartSendRTPTalk(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	if ms == nil || req == nil || req.Stream == "" || req.RecvStreamID == "" {
		return nil, fmt.Errorf("lalmax: 对讲收发流标识不完整")
	}
	engine := l.withConfig(ms)
	return engine.StartSendRTPTalk(ctx, req)
}

func (l *LalmaxDriver) StopSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	if ms == nil || req == nil || req.Stream == "" {
		return nil, fmt.Errorf("lalmax: 停止发送时缺少流标识")
	}
	engine := l.withConfig(ms)
	return engine.StopSendRTP(ctx, req)
}

func (l *LalmaxDriver) CloseStreams(ctx context.Context, ms *MediaServer, req *zlm.CloseStreamsRequest) (*zlm.CloseStreamsResponse, error) {
	if ms == nil {
		return nil, fmt.Errorf("lalmax: media server is required")
	}
	if req == nil {
		return nil, fmt.Errorf("lalmax: close streams request is required")
	}
	engine := l.withConfig(ms)
	resp, err := engine.CloseStreams(ctx, lalmax.CloseStreamsRequest{
		Schema: req.Schema,
		Vhost:  req.Vhost,
		App:    req.App,
		Stream: req.Stream,
		Force:  req.Force,
	})
	if err != nil {
		return nil, err
	}
	return &zlm.CloseStreamsResponse{
		Code:        0,
		CountHit:    resp.CountHit,
		CountClosed: resp.CountClosed,
	}, nil
}

// Connect implements Driver.
func (l *LalmaxDriver) Connect(ctx context.Context, ms *MediaServer) error {
	engine := l.withConfig(ms)
	resp, err := engine.GetServerConfig(ctx)
	if err != nil {
		return err
	}

	ports := &ms.Ports
	ports.WsFLV, ports.FLV = ports.HTTP, ports.HTTP
	// 依次提交已解析端口，后一个地址无效时保留前面的结果。
	for _, endpoint := range []struct {
		address string
		target  *int
	}{
		{resp.RtmpConfig.Addr, &ports.RTMP}, {resp.RtmpConfig.RtmpsAddr, &ports.RTMPs}, {resp.RtspConfig.Addr, &ports.RTSP},
	} {
		addr, err := net.ResolveTCPAddr("tcp", endpoint.address)
		if err != nil {
			return err
		}
		*endpoint.target = addr.Port
	}
	ms.Status, ms.HookAliveInterval = true, 10
	return nil
}

// GetSnapshot implements Driver.
func (l *LalmaxDriver) GetSnapshot(ctx context.Context, ms *MediaServer, req *GetSnapRequest) ([]byte, error) {
	engine := l.withConfig(ms)
	return engine.DriverSnapshot(ctx, req.Stream, req.GetSnapRequest)
}

// OpenRTPServer implements Driver.
func (l *LalmaxDriver) OpenRTPServer(ctx context.Context, ms *MediaServer, req *zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error) {
	if req == nil {
		return nil, fmt.Errorf("lalmax: open RTP server request is required")
	}
	if req.TCPMode == 2 {
		return nil, fmt.Errorf("lalmax: active TCP RTP receiving is not supported")
	}
	if req.TCPRTCP {
		return nil, fmt.Errorf("lalmax: RTP/RTCP over RFC 4571 TCP is not supported")
	}
	input := lalmax.ApiCtrlStartRtpPubReq{Port: req.Port, StreamName: req.StreamID, IsTcpFlag: int(req.TCPMode), TimeoutMs: PullTimeoutMs}
	client := l.withConfig(ms)
	reply, err := client.ApiCtrlStartRtpPub(ctx, input)
	if err != nil {
		return nil, err
	}
	return &zlm.OpenRTPServerResponse{Port: reply.Data.Port}, nil
}

func (l *LalmaxDriver) ConnectRTPServer(context.Context, *MediaServer, *zlm.ConnectRTPServerRequest) (*zlm.ConnectRTPServerResponse, error) {
	return nil, fmt.Errorf("lalmax: active TCP RTP receiving is not supported")
}

// Ping implements Driver.
func (l *LalmaxDriver) Ping(ctx context.Context, ms *MediaServer) error {
	if ms == nil {
		return fmt.Errorf("lalmax: media server is required")
	}
	engine := l.withConfig(ms)
	_, err := engine.GetServerConfig(ctx)
	return err
}

// Protocol implements Driver.
func (l *LalmaxDriver) Protocol() string {
	return ProtocolLalmax
}

// Setup implements Driver.
func (l *LalmaxDriver) Setup(ctx context.Context, ms *MediaServer, webhookURL string) error {
	engine := l.withConfig(ms)
	hookURL := mediaHooks(webhookURL)
	ms.publishHookVerified = false

	var media lalmax.MediaConfig
	if low, high, ok := strings.Cut(ms.RTPPortRange, "-"); ok && !strings.Contains(high, "-") {
		media.ListenPort, _ = strconv.Atoi(low)
		end, _ := strconv.Atoi(high)
		media.MultiPortMaxIncrement = end - media.ListenPort
	}
	notify := lalmax.HttpNotifyConfig{Enable: true, ClientSize: 50, KeepaliveIntervalSec: ms.HookAliveInterval,
		OnStreamChanged: hookURL("/on_stream_changed"), OnKeepalive: hookURL("/on_server_keepalive"), OnSubStartWithoutStream: hookURL("/on_stream_not_found")}
	if err := engine.SetHttpNotifyConfig(ctx, notify, media); err != nil {
		if errors.Is(err, lalmax.ErrEndpointUnavailable) {
			publish := hookURL("/on_publish")
			if err := engine.SetCompatHooks(ctx, ms.ID, notify, hookURL("/on_record_mp4"), publish); err != nil {
				return err
			}
			ms.publishHookVerified = engine.PublishHookMatches(ctx, ms.ID, publish)
			return nil
		}
		return err
	}

	slog.InfoContext(ctx, "Lalmax 服务节点配置设置成功")
	return nil
}

func NewLalmaxDriver() *LalmaxDriver {
	return &LalmaxDriver{
		engine: lalmax.NewEngine(),
	}
}

func (l *LalmaxDriver) withConfig(ms *MediaServer) lalmax.Engine {
	return l.engine.SetConfig(lalmax.Config{URL: ms.controlURL(), Secret: ms.Secret})

}

func (l *LalmaxDriver) StartRecord(ctx context.Context, ms *MediaServer, req *zlm.StartRecordRequest) (*zlm.StartRecordResponse, error) {
	if ms == nil {
		return nil, fmt.Errorf("lalmax: media server is required")
	}
	if req == nil {
		return nil, fmt.Errorf("lalmax: start record request is required")
	}
	engine := l.withConfig(ms)
	resp, err := engine.StartRecord(ctx, lalmax.StartRecordRequest{
		Type:       req.Type,
		Vhost:      req.Vhost,
		App:        req.App,
		Stream:     req.Stream,
		CustomPath: req.CustomPath,
		MaxSecond:  req.MaxSecond,
	})
	if err != nil {
		return nil, err
	}
	return &zlm.StartRecordResponse{
		FixedHeader: zlm.FixedHeader{Code: 0, Msg: resp.StatusMessage()},
		Result:      resp.Result,
	}, nil
}

func (l *LalmaxDriver) StopRecord(ctx context.Context, ms *MediaServer, req *zlm.StopRecordRequest) (*zlm.StopRecordResponse, error) {
	if ms == nil {
		return nil, fmt.Errorf("lalmax: media server is required")
	}
	if req == nil {
		return nil, fmt.Errorf("lalmax: stop record request is required")
	}
	engine := l.withConfig(ms)
	resp, err := engine.StopRecord(ctx, lalmax.StopRecordRequest{
		Type:   req.Type,
		Vhost:  req.Vhost,
		App:    req.App,
		Stream: req.Stream,
	})
	if err != nil {
		return nil, err
	}
	return &zlm.StopRecordResponse{
		FixedHeader: zlm.FixedHeader{Code: 0, Msg: resp.StatusMessage()},
		Result:      resp.Result,
	}, nil
}

// GetMediaList 使用兼容接口获取含 MP4 录制状态的媒体列表。
func (l *LalmaxDriver) GetMediaList(ctx context.Context, ms *MediaServer) (*zlm.GetMediaListResponse, error) {
	if ms == nil || ms.IP == "" || ms.Ports.HTTP <= 0 {
		return nil, fmt.Errorf("lalmax: 无效的节点地址")
	}
	engine := l.withConfig(ms)
	return engine.MediaList(ctx)
}
