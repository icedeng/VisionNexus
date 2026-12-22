package lalmax

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Config struct {
	URL    string
	Secret string
}

type Engine struct {
	cfg Config
	cli *http.Client
}

func NewEngine() Engine {
	pool := &http.Transport{MaxConnsPerHost: 100, MaxIdleConnsPerHost: 30, MaxIdleConns: 30}
	return Engine{cli: &http.Client{Transport: pool, Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (e Engine) SetConfig(settings Config) Engine { return Engine{cfg: settings, cli: e.cli} }

func (e Engine) SetHTTPClient(client *http.Client) Engine {
	if client != nil {
		e.cli = client
	}
	return e
}

func (e *Engine) endpoint(path string) (string, error) {
	u, err := url.Parse(e.cfg.URL + path)
	if err != nil {
		return "", err
	}
	if e.cfg.Secret != "" {
		query := u.Query()
		query.Set("token", e.cfg.Secret)
		u.RawQuery = query.Encode()
	}
	return u.String(), nil
}

// 统计与控制接口都使用 endpoint 组装节点 token，关键帧接口保持独立。
func (e *Engine) exchange(ctx context.Context, method, path string, body io.Reader, out any) error {
	target, err := e.endpoint(path)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	reply, err := e.cli.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("lalmax: 无法连接节点接口")
	}
	defer reply.Body.Close()
	switch reply.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return ErrEndpointUnavailable
	default:
		return fmt.Errorf("lalmax: 节点返回 HTTP %d", reply.StatusCode)
	}
	const maxBytes = 16 << 20
	payload, err := io.ReadAll(io.LimitReader(reply.Body, maxBytes+1))
	if err != nil {
		return err
	}
	if len(payload) > maxBytes {
		return fmt.Errorf("lalmax: 节点响应超过 16 MiB")
	}
	var status struct {
		Code      *int `json:"code"`
		ErrorCode *int `json:"error_code"`
	}
	if err := json.Unmarshal(payload, &status); err != nil {
		return err
	}
	if status.Code == nil && status.ErrorCode == nil {
		return fmt.Errorf("lalmax: 节点响应缺少状态码")
	}
	return json.Unmarshal(payload, out)
}
func (e *Engine) get(ctx context.Context, path string, out any) error {
	return e.exchange(ctx, http.MethodGet, path, nil, out)
}
func (e *Engine) post(ctx context.Context, path string, data map[string]any, out any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return e.exchange(ctx, http.MethodPost, path, bytes.NewReader(payload), out)
}

// 控制接口的业务错误由调用方按具体操作判定。停止收流需要保留会话不存在的响应。
func control[T any](ctx context.Context, e *Engine, path string, in any) (*T, error) {
	params, err := struct2map(in)
	if err != nil {
		return nil, err
	}
	result := new(T)
	if err = e.post(ctx, path, params, result); err != nil {
		return nil, err
	}
	return result, nil
}

func struct2map(input any) (map[string]any, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(input); err != nil {
		return nil, err
	}
	var fields map[string]any
	err := json.NewDecoder(&buf).Decode(&fields)
	return fields, err
}
