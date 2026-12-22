package lalmax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/icedeng/VisionNexus/pkg/zlm"
)

// 仅明确缺失接口才切换协议，认证失败和超时不能被兼容路径掩盖。
var ErrEndpointUnavailable = errors.New("lalmax: 当前版本缺少该接口")

func (e *Engine) compat(ctx context.Context, path string, params map[string]any, target any) error {
	if params == nil {
		params = map[string]any{}
	}
	params["secret"] = e.cfg.Secret
	var raw json.RawMessage
	if err := e.post(ctx, "/index/api/"+path, params, &raw); err != nil {
		return err
	}
	var reply struct {
		Code      *int `json:"code"`
		ErrorCode *int `json:"error_code"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return err
	}
	for _, code := range []*int{reply.Code, reply.ErrorCode} {
		if code != nil && *code != 0 && ResCode(*code) != CodeSuccess {
			return fmt.Errorf("lalmax: %s 返回错误码 %d", path, *code)
		}
	}
	if target == nil {
		return nil
	}
	return json.Unmarshal(raw, target)
}

func (e *Engine) compatConfig(ctx context.Context) (*GetServerConfigResponse, error) {
	var reply struct {
		Data json.RawMessage `json:"data"`
	}
	if err := e.compat(ctx, "getServerConfig", nil, &reply); err != nil {
		return nil, err
	}
	raw := reply.Data
	if len(raw) > 0 && raw[0] == '[' {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || len(list) != 1 {
			return nil, errors.New("lalmax: 节点配置数量异常")
		}
		raw = list[0]
	}
	var result GetServerConfigResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for key, addr := range map[string]*string{"rtmp.port": &result.RtmpConfig.Addr, "rtmp.sslport": &result.RtmpConfig.RtmpsAddr, "rtsp.port": &result.RtspConfig.Addr} {
		if data, ok := fields[key]; ok {
			port, err := strconv.ParseUint(strings.Trim(string(data), `"`), 10, 16)
			if err != nil {
				return nil, fmt.Errorf("lalmax: %s 无效", key)
			}
			*addr = fmt.Sprintf(":%d", port)
		}
	}
	if result.RtmpConfig.Addr == "" && result.RtspConfig.Addr == "" {
		return nil, errors.New("lalmax: 配置缺少媒体监听端口")
	}
	return &result, nil
}

// SetCompatHooks 仅设置本驱动依赖的回调和节点标识，不改写其他节点配置。
func (e *Engine) SetCompatHooks(ctx context.Context, id string, notify HttpNotifyConfig, mp4, publish string) error {
	return e.compat(ctx, "setServerConfig", map[string]any{
		"general.mediaServerId": id, "hook.enable": "1", "hook.alive_interval": strconv.Itoa(notify.KeepaliveIntervalSec),
		"hook.on_stream_changed": notify.OnStreamChanged, "hook.on_server_keepalive": notify.OnKeepalive,
		"hook.on_stream_not_found": notify.OnSubStartWithoutStream, "hook.on_record_mp4": mp4, "hook.on_publish": publish,
	}, nil)
}

// MediaList 要求节点明确提供每条媒体的 MP4 状态。缺字段时同步器不得误启停录像。
func (e *Engine) MediaList(ctx context.Context) (*zlm.GetMediaListResponse, error) {
	var reply struct {
		Data []struct {
			zlm.MediaItem
			Recording *bool `json:"isRecordingMP4"`
		} `json:"data"`
	}
	if err := e.compat(ctx, "getMediaList", nil, &reply); err != nil {
		return nil, err
	}
	if reply.Data == nil {
		return nil, errors.New("lalmax: 媒体列表缺失")
	}
	result := &zlm.GetMediaListResponse{Data: make([]zlm.MediaItem, 0, len(reply.Data))}
	for _, item := range reply.Data {
		if item.Recording == nil || item.App == "" || item.Stream == "" {
			return nil, errors.New("lalmax: 媒体列表未提供完整录像状态")
		}
		item.IsRecordingMP4 = *item.Recording
		result.Data = append(result.Data, item.MediaItem)
	}
	return result, nil
}

// Idle 只接受两个显式空数组，等待出流的 RTP 端口也会阻止更改节点。
func (e *Engine) Idle(ctx context.Context) (bool, error) {
	for _, path := range []string{"getMediaList", "listRtpServer"} {
		var reply struct {
			Data []json.RawMessage `json:"data"`
		}
		if err := e.compat(ctx, path, nil, &reply); err != nil {
			return false, err
		}
		if reply.Data == nil {
			return false, fmt.Errorf("lalmax: %s 缺少资源列表", path)
		}
		if len(reply.Data) != 0 {
			return false, nil
		}
	}
	return true, nil
}

// DriverSnapshot 的本地 RTSP 地址由平台构造。原始关键帧接口不以 JPEG 代替视频帧。
func (e *Engine) DriverSnapshot(ctx context.Context, stream string, input zlm.GetSnapRequest) ([]byte, error) {
	data, err := e.GetKeyFrameImage(ctx, stream)
	if !errors.Is(err, ErrEndpointUnavailable) || input.URL == "" {
		return data, err
	}
	target, err := e.endpoint("/index/api/getSnap")
	if err != nil {
		return nil, err
	}
	params, err := struct2map(input)
	if err != nil {
		return nil, err
	}
	params["secret"] = e.cfg.Secret
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	reply, err := e.cli.Do(req)
	if err != nil {
		return nil, errors.New("lalmax: 获取节点快照失败")
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("lalmax: 获取节点快照返回 HTTP %d", reply.StatusCode)
	}
	const maxBytes = 20 << 20
	data, err = io.ReadAll(io.LimitReader(reply.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return nil, errors.New("lalmax: 快照读取失败或超过 20 MiB")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 32000000 {
		return nil, errors.New("lalmax: 节点快照无效")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return nil, errors.New("lalmax: 节点快照无法解码")
	}
	return data, nil
}

// 只读回节点实际配置，兼容接口返回成功不足以确认鉴权回调已应用。
func (e *Engine) PublishHookMatches(ctx context.Context, id, address string) bool {
	var reply struct {
		Data []struct {
			Enabled   string `json:"hook.enable"`
			ID        string `json:"general.mediaServerId"`
			OnPublish string `json:"hook.on_publish"`
		} `json:"data"`
	}
	if err := e.compat(ctx, "getServerConfig", nil, &reply); err != nil || len(reply.Data) != 1 {
		return false
	}
	config := reply.Data[0]
	return config.Enabled == "1" && config.ID == id && config.OnPublish == address
}

// RTP 控制只访问对应的兼容端点。未实现或缺少确认码时向上游返回错误。
func (e *Engine) StartSendRTP(ctx context.Context, req *zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error) {
	return e.startSend(ctx, "startSendRtp", req)
}

func (e *Engine) StartSendRTPTalk(ctx context.Context, req *zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	return e.startSend(ctx, "startSendRtpTalk", req)
}

func (e *Engine) startSend(ctx context.Context, path string, req any) (*zlm.StartSendRTPResponse, error) {
	params, err := struct2map(req)
	if err != nil {
		return nil, err
	}
	var result zlm.StartSendRTPResponse
	if err = e.compat(ctx, path, params, &result); err != nil {
		return nil, err
	}
	result.Code = zlm.Success
	return &result, nil
}

func (e *Engine) StopSendRTP(ctx context.Context, req *zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	params, err := struct2map(req)
	if err != nil {
		return nil, err
	}
	if err = e.compat(ctx, "stopSendRtp", params, nil); err != nil {
		return nil, err
	}
	return &zlm.StopSendRTPResponse{Code: zlm.Success}, nil
}
