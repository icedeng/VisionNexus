package sms

import (
	"context"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/icedeng/VisionNexus/pkg/zlm"
)

const (
	ProtocolZLMediaKit = "zlm"
	ProtocolLalmax     = "lalmax"
)

// Driver 定义流媒体服务的通用行为
type Driver interface {
	// Protocol 返回协议/类型名称，如 "zlm", "srs"
	Protocol() string

	// Connect 测试连接并获取初始信息 (对应目前的 connection 方法中的部分逻辑)
	Connect(ctx context.Context, ms *MediaServer) error

	// Setup 下发配置到流媒体服务 (对应目前的 connection 方法中的配置逻辑)
	Setup(ctx context.Context, ms *MediaServer, webhookURL string) error

	// Ping 主动探测服务是否在线
	Ping(ctx context.Context, ms *MediaServer) error

	// Stream Operations
	OpenRTPServer(ctx context.Context, ms *MediaServer, req *zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error)
	ConnectRTPServer(ctx context.Context, ms *MediaServer, req *zlm.ConnectRTPServerRequest) (*zlm.ConnectRTPServerResponse, error)
	CloseRTPServer(ctx context.Context, ms *MediaServer, req *zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error)
	StartSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error)
	StartSendRTPTalk(ctx context.Context, ms *MediaServer, req *zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error)
	StopSendRTP(ctx context.Context, ms *MediaServer, req *zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error)
	CloseStreams(ctx context.Context, ms *MediaServer, req *zlm.CloseStreamsRequest) (*zlm.CloseStreamsResponse, error)
	AddStreamProxy(ctx context.Context, ms *MediaServer, req *AddStreamProxyRequest) (*zlm.AddStreamProxyResponse, error)
	GetSnapshot(ctx context.Context, ms *MediaServer, req *GetSnapRequest) ([]byte, error)

	GetStreamLiveAddr(ctx context.Context, ms *MediaServer, httpPrefix, host, app, stream, token string) StreamLiveAddr
	GetMediaInfo(ctx context.Context, ms *MediaServer, app, stream string) ([]zlm.MediaItem, error)

	// Recording Operations
	StartRecord(ctx context.Context, ms *MediaServer, req *zlm.StartRecordRequest) (*zlm.StartRecordResponse, error)
	StopRecord(ctx context.Context, ms *MediaServer, req *zlm.StopRecordRequest) (*zlm.StopRecordResponse, error)
	GetMediaList(ctx context.Context, ms *MediaServer) (*zlm.GetMediaListResponse, error)
}

// 各驱动决定流路径、FLV 后缀和直连端口。代理出口共用同一节点和播放票据。
type playbackRoute struct {
	label, path, flvSuffix string
	rtmpPort, rtspPort     int
}

func (r playbackRoute) addresses(nodeID, prefix, host, app, stream, token string) StreamLiveAddr {
	proxy := "/proxy/sms/" + MediaServerProxyRoute(nodeID) + "/"
	flv := proxy + r.path + r.flvSuffix + "?token=" + token
	// 保持旧前缀的替换顺序，不改动应用名、流名和已签发的票据。
	protocol := func(secure, plain string) string {
		base := strings.Replace(prefix, "https", secure, 1)
		return strings.Replace(base, "http", plain, 1)
	}
	return StreamLiveAddr{
		Label:  r.label,
		FLV:    prefix + flv,
		WSFLV:  protocol("wss", "ws") + flv,
		HLS:    prefix + proxy + r.path + "/hls.fmp4.m3u8?token=" + token,
		WebRTC: protocol("webrtc", "webrtc") + proxy + "index/api/webrtc?app=" + app + "&stream=" + stream + "&type=play&token=" + token,
		RTMP:   "rtmp://" + host + ":" + strconv.Itoa(r.rtmpPort) + "/" + r.path,
		RTSP:   "rtsp://" + host + ":" + strconv.Itoa(r.rtspPort) + "/" + r.path,
	}
}

func (ms *MediaServer) controlURL() string {
	return "http://" + net.JoinHostPort(ms.IP, strconv.Itoa(ms.Ports.HTTP))
}

// 只修改路径。不同节点的回调即使使用相同地址，也要保留各自的查询参数。
func mediaHooks(base string) func(string) string {
	parsed, err := url.Parse(base)
	if err != nil {
		return func(string) string { return base }
	}
	prefix := strings.TrimRight(parsed.Path, "/")
	return func(path string) string {
		hook := *parsed
		hook.Path = prefix + path
		return hook.String()
	}
}
