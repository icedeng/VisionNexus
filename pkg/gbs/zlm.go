package gbs

import (
	"fmt"
	"net/url"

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
func queryMedia(action, query string, result any) error {
	endpoint := config.Media.RESTFUL + "/index/api/" + action + "?" + query
	raw, err := sip.GetRequest(endpoint)
	if err != nil || result == nil {
		return err
	}
	return sip.JSONDecode(raw, result)
}

func zlmGetMediaList(req zlmGetMediaListReq) (result zlmGetMediaListResp) {
	query := "secret=" + config.Media.Secret
	filters := [][2]string{{"stream", req.streamID}, {"app", req.app}, {"schema", req.schema}, {"vhost", req.vhost}}
	for _, field := range filters {
		if field[1] != "" {
			query += "&" + field[0] + "=" + field[1]
		}
	}
	_ = queryMedia("getMediaList", query, &result)
	return
}

func transZLMDeviceVF(codec int) string {
	formats := [...]string{"H264", "H265", "ACC", "G711A", "G711U"}
	if codec < 0 || codec >= len(formats) {
		return "undefind"
	}
	return formats[codec]
}

type rtpInfo struct {
	Code  int  `json:"code"`
	Exist bool `json:"exist"`
}

func zlmGetMediaInfo(id string) (result rtpInfo) {
	_ = queryMedia("getRtpInfo", "secret="+config.Media.Secret+"&stream_id="+id, &result)
	return
}
func zlmCloseStream(id string) {
	_ = queryMedia("close_streams", "secret="+config.Media.Secret+"&stream="+id, nil)
}

func recordCommand(action string, params url.Values) error {
	var response map[string]any
	if err := queryMedia(action, params.Encode(), &response); err != nil {
		return err
	}
	// 节点可能返回字符串或数字类型的状态码。
	if fmt.Sprint(response["code"]) == "0" {
		return nil
	}
	return sip.NewError(nil, response)
}
func zlmStartRecord(params url.Values) error { return recordCommand("startRecord", params) }
func zlmStopRecord(params url.Values) error  { return recordCommand("stopRecord", params) }
