package zlm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	Success     = 0
	OtherFailed = -1
	AuthFailed  = -100
	SQLFailed   = -200
	InvalidArgs = -300
	Exception   = -400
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
	return Engine{cli: &http.Client{Transport: pool, Timeout: 5 * time.Second}}
}

// 配置随值复制，连接池可共享，不跨节点覆盖凭据。
func (e Engine) SetConfig(settings Config) Engine { return Engine{cfg: settings, cli: e.cli} }

func (e *Engine) request(ctx context.Context, path string, params map[string]any, includeEmptySecret bool) (io.ReadCloser, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	payload := make(map[string]any, len(params)+1)
	if includeEmptySecret || e.cfg.Secret != "" {
		payload["secret"] = e.cfg.Secret
	}
	for key, value := range params {
		payload[key] = value
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.cfg.URL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := e.cli.Do(req)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (e *Engine) postContext(ctx context.Context, path string, params map[string]any, out any) error {
	stream, err := e.request(ctx, path, params, false)
	if err != nil {
		return err
	}
	defer stream.Close()
	return json.NewDecoder(stream).Decode(out)
}

// 常规命令在解码完成后统一判断业务状态。关闭类接口使用各自固定的错误文本。
func (h FixedHeader) status() FixedHeader { return h }
func command[T interface{ status() FixedHeader }](e *Engine, ctx context.Context, path string, input any) (*T, error) {
	params, err := struct2map(input)
	if err != nil {
		return nil, err
	}
	out := new(T)
	if err = e.postContext(ctx, path, params, out); err != nil {
		return nil, err
	}
	header := (*out).status()
	if err = e.ErrHandle(header.Code, header.Msg); err != nil {
		return nil, err
	}
	return out, nil
}

func struct2map(in any) (map[string]any, error) {
	if in == nil {
		return nil, nil
	}
	if fields, ok := in.(map[string]any); ok {
		return fields, nil
	}
	encoded, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	err = json.NewDecoder(bytes.NewReader(encoded)).Decode(&fields)
	return fields, err
}

func (e *Engine) ErrHandle(code int, msg string) error {
	if code == Success {
		return nil
	}
	label, known := map[int]string{OtherFailed: "", InvalidArgs: "", AuthFailed: " 鉴权失败", SQLFailed: " sql 失败", Exception: " 代码抛异常"}[code]
	if !known {
		label = " 未知错误"
	}
	return fmt.Errorf("zlm%s: %s", label, msg)
}
