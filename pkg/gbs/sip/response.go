package sip

import (
	"strconv"

	"sync"
)

// Response Response
type Response struct {
	message
	statusCode       int
	reason           string
	dialogCSeqMu     sync.Mutex
	dialogCSeq       uint32
	dialogCSeqLoaded bool
}

// NewResponseFromRequest 为响应独立复制路由和对话信息，只有临时 100 响应回送 Timestamp。
func NewResponseFromRequest(id MessageID, req *Request, code int, reason string, body []byte) *Response {
	reply := NewResponse(id, req.SipVersion(), code, reason, nil, body)
	for _, name := range []string{"Record-Route", "Via", "From"} {
		CopyHeaders(name, req, reply)
	}
	if to, ok := req.To(); ok && to != nil {
		reply.AppendHeader(responseRecipient(to))
	}
	for _, name := range []string{"CSeq", "Call-ID"} {
		CopyHeaders(name, req, reply)
	}
	if code == 100 {
		CopyHeaders("Timestamp", req, reply)
	}
	reply.source, reply.dest = req.Destination(), req.Source()
	reply.AppendHeader(&GenericHeader{HeaderName: "User-Agent", Contents: "VisionNexus/1.0"})
	return reply
}

func responseRecipient(to *ToHeader) *ToHeader {
	target := to.Clone().(*ToHeader)
	if target.Params == nil {
		target.Params = NewParams()
	}
	if !target.Params.Has("tag") {
		target.Params.Add("tag", String{Str: RandString(32)})
	}
	return target
}

func NewResponse(id MessageID, version string, code int, reason string, fields []Header, payload []byte) *Response {
	return newResponse(id, version, code, reason, fields, payload, true)
}

func newResponse(id MessageID, version string, code int, reason string, fields []Header, payload []byte, outbound bool) *Response {
	r := &Response{statusCode: code, reason: reason}
	r.initialize(id, version, r.StartLine, fields, payload, outbound)
	return r
}

func (r *Response) Reason() string         { return r.reason }
func (r *Response) StatusCode() int        { return r.statusCode }
func (r *Response) SetReason(text string)  { r.reason = text }
func (r *Response) SetStatusCode(code int) { r.statusCode = code }
func (r *Response) StartLine() string {
	return r.sipVersion + " " + strconv.Itoa(r.statusCode) + " " + r.reason
}

func (r *Response) Clone() Message {
	if r == nil {
		return (*Response)(nil)
	}
	out := NewResponse("", r.sipVersion, r.statusCode, r.reason, r.CloneHeaders(), r.body)
	out.copyEndpoints(&r.message)
	return out
}

func (r *Response) answers(method string) bool {
	seq, ok := r.CSeq()
	return ok && seq.MethodName == method
}
func (r *Response) IsAck() bool    { return r.answers(MethodACK) }
func (r *Response) IsCancel() bool { return r.answers(MethodCancel) }
