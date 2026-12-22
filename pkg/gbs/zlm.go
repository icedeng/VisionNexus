package gbs

import (
	"fmt"
	"net/url"

	"github.com/icedeng/VisionNexus/pkg/gbs/m"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

type zlmGetMediaListReq struct {
	vhost    string
	schema   string
	streamID string
	app      string
}
type zlmGetMediaListResp struct {
	Code int                       `json:"code"`
	Data []zlmGetMediaListDataResp `json:"data"`
}
type zlmGetMediaListDataResp struct {
	App        string                  `json:"app"`
	Stream     string                  `json:"stream"`
	Schema     string                  `json:"schema"`
	OriginType int                     `json:"originType"`
	Tracks     []zlmGetMediaListTracks `json:"tracks"`
}
type zlmGetMediaListTracks struct {
	Type    int `json:"codec_type"`
	CodecID int `json:"codec_id"`
	Height  int `json:"height"`
	Width   int `json:"width"`
	FPS     int `json:"fps"`
}

// 旧设备调用只读取这组接口，节点驱动及其鉴权由媒体服务维护。
func queryMedia(cfg *m.Config, action, query string, result any) error {
	if cfg == nil || cfg.Media.RESTFUL == "" {
		return fmt.Errorf("未配置媒体服务地址")
	}
	endpoint := cfg.Media.RESTFUL + "/index/api/" + action + "?" + query
	raw, err := sip.GetRequest(endpoint)
	if err != nil || result == nil {
		return err
	}
	return sip.JSONDecode(raw, result)
}

func zlmGetMediaList(req zlmGetMediaListReq) (result zlmGetMediaListResp) {
	cfg := legacyConfig()
	if cfg == nil {
		return
	}
	query := "secret=" + url.QueryEscape(cfg.Media.Secret)
	filters := [][2]string{{"stream", req.streamID}, {"app", req.app}, {"schema", req.schema}, {"vhost", req.vhost}}
	for _, field := range filters {
		if field[1] != "" {
			query += "&" + field[0] + "=" + url.QueryEscape(field[1])
		}
	}
	_ = queryMedia(cfg, "getMediaList", query, &result)
	return
}

type rtpInfo struct {
	Code  int  `json:"code"`
	Exist bool `json:"exist"`
}

func zlmGetMediaInfo(id string) (result rtpInfo) {
	cfg := legacyConfig()
	if cfg == nil {
		return
	}
	_ = queryMedia(cfg, "getRtpInfo", "secret="+url.QueryEscape(cfg.Media.Secret)+"&stream_id="+url.QueryEscape(id), &result)
	return
}
func zlmCloseStream(id string) {
	cfg := legacyConfig()
	if cfg == nil {
		return
	}
	_ = queryMedia(cfg, "close_streams", "secret="+url.QueryEscape(cfg.Media.Secret)+"&stream="+url.QueryEscape(id), nil)
}

func recordCommand(cfg *m.Config, action, query string) error {
	var response map[string]any
	if err := queryMedia(cfg, action, query, &response); err != nil {
		return err
	}
	// 节点可能返回字符串或数字类型的状态码。
	if fmt.Sprint(response["code"]) == "0" {
		return nil
	}
	return sip.NewError(nil, response)
}
