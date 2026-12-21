package lalmax

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const apiStatKeyFrame = "/api/stat/key_frame"

type SnapType string

const (
	SnapTypeKeyFrame SnapType = "keyframe"
	SnapTypeImage    SnapType = "image"
)

func (e *Engine) GetSnapshot(ctx context.Context, stream string) ([]byte, error) {
	return e.GetKeyFrameImage(ctx, stream)
}
func (e *Engine) GetKeyFrameData(ctx context.Context, stream string) ([]byte, error) {
	return e.getKeyFrame(ctx, stream, SnapTypeKeyFrame)
}
func (e *Engine) GetKeyFrameImage(ctx context.Context, stream string) ([]byte, error) {
	return e.getKeyFrame(ctx, stream, SnapTypeImage)
}

// 取帧接口沿用节点的原始流名和参数顺序，不走控制接口的 token 拼接逻辑。
func (e *Engine) getKeyFrame(ctx context.Context, stream string, kind SnapType) ([]byte, error) {
	if stream == "" {
		return nil, fmt.Errorf("lalmax: stream_name is required")
	}
	suffix := ""
	if kind == SnapTypeImage {
		suffix = "&type=image"
	}
	target := e.cfg.URL + apiStatKeyFrame + "?stream_name=" + stream + suffix
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("lalmax: create request failed: %w", err)
	}
	return e.fetchFrame(request, stream)
}

func (e *Engine) fetchFrame(request *http.Request, stream string) ([]byte, error) {
	reply, err := e.cli.Do(request)
	if err != nil {
		return nil, fmt.Errorf("lalmax: request failed: %w", err)
	}
	defer reply.Body.Close()
	content, err := frameBytes(reply.Body, reply.ContentLength)
	if err != nil {
		return nil, fmt.Errorf("lalmax: read response failed: %w", err)
	}
	if problem := frameError(stream, reply, content); problem != nil {
		return nil, problem
	}
	return content, nil
}

// 只用已知且适中的长度预分配，避免一次按远端声明申请过多内存。
// 多留一次 ReadFrom 所需的空间，让长度恰好匹配的帧在读到 EOF 前无需扩容。
func frameBytes(body io.Reader, length int64) ([]byte, error) {
	const maxPrealloc = 1 << 20
	if length < bytes.MinRead || length > maxPrealloc {
		return io.ReadAll(body)
	}
	buf := bytes.NewBuffer(make([]byte, 0, int(length)+bytes.MinRead))
	_, err := buf.ReadFrom(body)
	return buf.Bytes(), err
}

func frameError(stream string, reply *http.Response, content []byte) error {
	switch reply.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("lalmax: stream not found: %s", stream)
	case http.StatusTooManyRequests:
		return fmt.Errorf("lalmax: keyframe is being generated, please try again later")
	case http.StatusOK:
		// 部分节点将业务失败作为 HTTP 200 返回，正文可能没有 MIME 声明。
		looksJSON := len(content) > 0 && (content[0] == '{' || content[0] == '[')
		if looksJSON || strings.Contains(reply.Header.Get("Content-Type"), "application/json") {
			var status FixedHeader
			if json.Unmarshal(content, &status) == nil {
				return ErrHandle(status.Code, status.Msg)
			}
		}
		return nil
	default:
		return fmt.Errorf("lalmax: unexpected status code %d: %s", reply.StatusCode, content)
	}
}
