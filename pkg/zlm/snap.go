package zlm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/ixugo/goddd/pkg/hook"
)

const (
	getSnapshot = `/index/api/getSnap`
)

type GetSnapRequest struct {
	URL        string `json:"url"`
	TimeoutSec int    `json:"timeout_sec"` // 截图失败超时时间
	ExpireSec  int    `json:"expire_sec"`  // 截图过期时间
}

// GetSnap 兼容以短 JSON 表示错误的节点，保留占位图识别规则。
func (e Engine) GetSnap(in GetSnapRequest) ([]byte, error) {
	fields := map[string]any{"url": in.URL, "expire_sec": in.ExpireSec, "timeout_sec": in.TimeoutSec}
	stream, err := e.request(context.Background(), getSnapshot, fields, true)
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	image, err := io.ReadAll(stream)
	if err != nil {
		return nil, err
	}
	switch {
	case len(image) < 100:
		var result OpenRTPServerResponse
		if json.Unmarshal(image, &result) == nil {
			if problem := e.ErrHandle(result.Code, result.Msg); problem != nil {
				return nil, problem
			}
		}
	case len(image) == 47255 && hook.MD5FromBytes(image) == "32ddfa5715059731ae893ec92fca0311":
		return nil, fmt.Errorf("zlm: 没有更新图片")
	}
	return image, nil
}
