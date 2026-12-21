package sip

import (
	"fmt"
	"log/slog"
	"math"
	"net"
	"strings"
)

const abortIndex int8 = math.MaxInt8 >> 1

type HandlerFunc func(*Context)

// Context 的索引与缓存由同一请求的处理链共享。
type Context struct {
	Request              *Request
	Tx                   *Transaction
	handlers             []HandlerFunc
	index                int8
	cache                map[string]any
	DeviceID, Host, Port string
	Source               net.Addr
	To, From             *Address
	Log                  *slog.Logger
	svr                  *Server

	// XGBVer 保存附录 I 定义的有效版本号（1.0/1.1/2.0/3.0）。
	XGBVer string
	// XGBVerRaw 保留设备发送的原始版本值，便于诊断未知扩展版本。
	XGBVerRaw string
}

func newContext(req *Request, tx *Transaction) *Context {
	c, err := newContextChecked(req, tx)
	if err != nil {
		slog.Error("parserRequest", "err", err)
	}
	return c
}

func newContextChecked(req *Request, tx *Transaction) (*Context, error) {
	c := Context{
		Request: req,
		Tx:      tx,
		cache:   make(map[string]any),
		Log:     slog.Default(),
		index:   -1,
	}
	err := c.parserRequest()
	return &c, err
}

func (c *Context) parserRequest() error {
	if c.Request == nil {
		return fmt.Errorf("request is nil")
	}
	from, ok := c.Request.From()
	switch {
	case !ok:
		return fmt.Errorf("req from is nil")
	case from.Address == nil:
		return fmt.Errorf("header address is nil")
	case from.Address.User() == nil:
		return fmt.Errorf("address user is nil")
	}
	c.DeviceID, c.Host = from.Address.User().String(), from.Address.Host()
	top, ok := c.Request.ViaHop()
	if !ok {
		return fmt.Errorf("via is nil")
	}
	c.Host, c.Port = top.Host, top.Port.String()
	c.To, c.Source = NewAddressFromFromHeader(from), c.Request.Source()

	c.XGBVerRaw = c.GetHeader("X-GB-Ver")
	switch c.XGBVerRaw {
	case "1.0", "1.1", "2.0", "3.0":
		c.XGBVer = c.XGBVerRaw
	}

	c.Log = slog.Default().With("deviceID", c.DeviceID, "host", c.Host)
	return nil
}

func (c *Context) Next() {
	for c.index++; c.index < int8(len(c.handlers)); c.index++ {
		handler := c.handlers[c.index]
		if handler != nil {
			handler(c)
		}
		if c.IsAborted() {
			return
		}
	}
}
func (c *Context) IsAborted() bool { return c.index >= abortIndex }
func (c *Context) Abort()          { c.index = abortIndex }

func (c *Context) GetHeader(key string) string {
	fields := c.Request.GetHeaders(key)
	if len(fields) == 0 {
		return ""
	}
	_, value, _ := strings.Cut(fields[0].String(), ":")
	return strings.TrimSpace(value)
}

func (c *Context) String(status int, text string)      { _ = c.RespondString(status, text) }
func (c *Context) AbortString(status int, text string) { c.Abort(); c.String(status, text) }

// RespondString 写出 SIP 响应并把底层发送错误交给需要按发送结果提交业务状态的调用方。
func (c *Context) RespondString(status int, msg string) error {
	return c.Tx.Respond(newInboundResponseFromRequest(c.Request, status, msg, nil))
}

func (c *Context) Set(k string, v any) {
	if c.cache == nil {
		c.cache = make(map[string]any)
	}
	c.cache[k] = v
}

func (c *Context) Get(key string) (value any, found bool) { value, found = c.cache[key]; return }

func contextValue[T any](c *Context, key string) T {
	value, exists := c.Get(key)
	if !exists {
		var zero T
		return zero
	}
	return value.(T)
}
func (c *Context) GetMustString(key string) string { return contextValue[string](c, key) }
func (c *Context) GetMustInt(key string) int       { return contextValue[int](c, key) }

func (c *Context) SendRequest(method string, body []byte) (*Transaction, error) {
	hb := NewHeaderBuilder().SetTo(c.To).SetFrom(c.From)
	via := &ViaHop{Params: NewParams().Add("branch", String{Str: GenerateBranch()})}
	hb.AddVia(via).SetContentType(&ContentTypeXML).SetMethod(method)

	if c.XGBVer != "" {
		hb.SetXGBVerValue(c.XGBVer)
	}

	req := NewRequest("", method, c.To.URI, DefaultSipVersion, hb.Build(), body)
	req.SetDestination(c.Source)
	req.SetConnection(c.Request.conn)
	var security MessageSecurity
	if c.Tx != nil {
		security = c.Tx.messageSecurity()
	}
	return c.svr.RequestWithSecurity(req, security)
}
