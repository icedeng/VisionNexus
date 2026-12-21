package zlm

import "context"

const (
	closeStreams = `/index/api/close_streams`
)

type CloseStreamsRequest struct {
	Schema string `json:"schema,omitempty"` // 协议名，如 rtsp/rtmp/hls，为空则关闭所有协议
	Vhost  string `json:"vhost,omitempty"`
	App    string `json:"app,omitempty"`
	Stream string `json:"stream,omitempty"`
	Force  bool   `json:"force,omitempty"` // 是否强制关闭（不等待注销超时）
}

type CloseStreamsResponse struct {
	Code        int `json:"code"`
	CountHit    int `json:"count_hit"`    // 筛选命中的流数量
	CountClosed int `json:"count_closed"` // 被关闭的流数量
}

func (reply CloseStreamsResponse) status() FixedHeader {
	return FixedHeader{Code: reply.Code, Msg: "close streams err"}
}
func (e *Engine) CloseStreams(in CloseStreamsRequest) (*CloseStreamsResponse, error) {
	return command[CloseStreamsResponse](e, context.Background(), closeStreams, in)
}
