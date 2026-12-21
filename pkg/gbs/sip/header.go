package sip

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// HeadersBuilder 按发送顺序组装请求头，地址单独复制，Via 由调用方与构造器共享。
type HeadersBuilder struct {
	host        string
	via         ViaHeader
	from        *FromHeader
	to          *ToHeader
	contact     *ContactHeader
	callID      *CallID
	cseq        *CSeq
	contentType *ContentType
	userAgent   *UserAgentHeader
	maxForwards *MaxForwards
	allow       *AllowHeader
	supported   *SupportedHeader
	XGBVer      *XGBVer
}

const defaultMaxForwards = MaxForwards(70)

func NewHeaderBuilder() *HeadersBuilder {
	id, agent, limit := CallID(RandString(32)), UserAgentHeader("VisionNexus"), defaultMaxForwards
	return &HeadersBuilder{callID: &id, userAgent: &agent, maxForwards: &limit,
		cseq: &CSeq{SeqNo: 1}, allow: defaultAllowMethods, supported: &SupportedHeader{Options: []string{}}, via: ViaHeader{}}
}

func (hb *HeadersBuilder) Build() []Header {
	fields := make([]Header, 0, 12)
	// 可选字段在转为 Header 前判断具体指针，避免逐项反射。
	optional := func(present bool, field Header) {
		if present {
			fields = append(fields, field)
		}
	}
	optional(hb.supported != nil && len(hb.supported.Options) > 0, hb.supported)
	optional(hb.allow != nil, hb.allow)
	if len(hb.via) > 0 {
		fields = append(fields, slices.Clone(hb.via))
	}
	// 必选字段保持原位置，后续 AppendHeader 负责过滤尚未设置的值。
	fields = append(fields, hb.cseq, hb.from, hb.to, hb.callID)
	optional(hb.contact != nil, hb.contact)
	optional(hb.maxForwards != nil, hb.maxForwards)
	optional(hb.userAgent != nil, hb.userAgent)
	optional(hb.contentType != nil, hb.contentType)
	optional(hb.XGBVer != nil, hb.XGBVer)
	return fields
}

func (hb *HeadersBuilder) SetXGBVer() *HeadersBuilder { return hb.SetXGBVerValue("3.0") }

// SetXGBVerValue 支持附录 I 的四种协议档案。
func (hb *HeadersBuilder) SetXGBVerValue(ver string) *HeadersBuilder {
	v := strings.TrimSpace(ver)
	if v == "" {
		hb.XGBVer = nil
		return hb
	}
	s := XGBVer(v)
	hb.XGBVer = &s
	return hb
}

func (hb *HeadersBuilder) SetMethod(method string) *HeadersBuilder {
	hb.cseq.MethodName = method
	return hb
}

func (hb *HeadersBuilder) SetSeqNo(seq uint) *HeadersBuilder {
	hb.cseq.SeqNo = uint32(seq)
	return hb
}

func (hb *HeadersBuilder) prepareAddress(src *Address) *addressField {
	if src == nil || src.URI == nil {
		return nil
	}
	field := src.cloneField()
	if field.Address.Host() == "" {
		field.Address.SetHost(hb.host)
	}
	return &field
}

func (hb *HeadersBuilder) SetFrom(src *Address) *HeadersBuilder {
	if a := hb.prepareAddress(src); a != nil {
		if a.Params == nil {
			a.Params = NewParams()
		}
		if !a.Params.Has("tag") {
			a.Params.Add("tag", String{Str: RandString(32)})
		}
		hb.from = (*FromHeader)(a)
	}
	return hb
}

func (hb *HeadersBuilder) SetTo(src *Address) *HeadersBuilder { return hb.setRecipient(src, false) }
func (hb *HeadersBuilder) SetToWithParam(src *Address) *HeadersBuilder {
	return hb.setRecipient(src, true)
}

func (hb *HeadersBuilder) setRecipient(src *Address, keepParams bool) *HeadersBuilder {
	if a := hb.prepareAddress(src); a != nil {
		if !keepParams {
			a.Params = nil
		}
		hb.to = (*ToHeader)(a)
	}
	return hb
}

func (hb *HeadersBuilder) SetContact(src *Address) *HeadersBuilder {
	if a := hb.prepareAddress(src); a != nil {
		hb.contact = (*ContactHeader)(a)
	}
	return hb
}

func (hb *HeadersBuilder) AddVia(hop *ViaHop) *HeadersBuilder {
	if hop != nil {
		hop.ProtocolName = cmp.Or(hop.ProtocolName, "SIP")
		hop.ProtocolVersion = cmp.Or(hop.ProtocolVersion, "2.0")
		hop.Transport = cmp.Or(hop.Transport, "UDP")
		hop.Host = cmp.Or(hop.Host, hb.host)
		if hop.Params == nil {
			hop.Params = NewParams()
		}
		hb.via = append(hb.via, hop)
	}
	return hb
}

func (hb *HeadersBuilder) SetContentType(value *ContentType) *HeadersBuilder {
	hb.contentType = value
	return hb
}

func (hb *HeadersBuilder) SetCallID(value *CallID) *HeadersBuilder {
	if value != nil {
		hb.callID = value
	}
	return hb
}

// Params 既保留线上字段的顺序和拼写，又支持不区分大小写的查找。
type Params interface {
	Items() map[string]MaybeString
	Keys() []string
	Length() int
	Has(string) bool
	Get(string) (MaybeString, bool)
	Add(string, MaybeString) Params
	Clone() Params
	Equals(any) bool
	String() string
	ToString(byte) string
}

// Address 组合显示名、目标 URI 和独立的头参数。
type Address struct {
	DisplayName MaybeString
	URI         *URI
	Params      Params
}

func (addr Address) String() string {
	return addr.URI.String() + " " + addr.Params.String()
}

func (addr *Address) Clone() *Address {
	field := addr.cloneField()
	return &Address{DisplayName: field.DisplayName, URI: field.Address, Params: field.Params}
}

// 构造地址头时直接填充目标字段，保留独立 URI、头参数及显示名快照。
func (addr *Address) cloneField() addressField {
	out := addressField{Address: addr.URI.Clone(), Params: copyParams(addr.Params, nil)}
	if addr.DisplayName != nil {
		out.DisplayName = String{Str: addr.DisplayName.String()}
	}
	return out
}

// URI 和对话请求需要可写的空参数，其他地址头与 Via 保留缺省状态。
// 调用方提供的 Params 自行决定复制结果，包括带具体类型的 nil。
func copyParams(src Params, whenAbsent func() Params) Params {
	if src != nil {
		return src.Clone()
	}
	if whenAbsent != nil {
		return whenAbsent()
	}
	return nil
}

func NewAddressFromFromHeader(from *FromHeader) *Address {
	return &Address{DisplayName: from.DisplayName, URI: from.Address.Clone(), Params: copyParams(from.Params, nil)}
}

// Header 公开的报文头接口。
type Header interface {
	fmt.Stringer
	Name() string
	Equals(any) bool
	Clone() Header
}

type headers struct {
	headerOrder []string
	headers     map[string][]Header
}

func CopyHeaders(name string, from, to Message) {
	for _, field := range from.GetHeaders(strings.ToLower(name)) {
		if field != nil {
			if value := field.Clone(); value != nil {
				to.AppendHeader(value)
			}
		}
	}
}

func newHeaders(fields []Header) *headers {
	h := &headers{headers: make(map[string][]Header), headerOrder: []string{}}
	for _, field := range fields {
		h.AppendHeader(field)
	}
	return h
}

func firstHeader[T Header](h *headers, name string) (T, bool) {
	fields := h.GetHeaders(name)
	if len(fields) == 0 {
		var zero T
		return zero, false
	}
	value, ok := fields[0].(T)
	return value, ok
}

func (h *headers) Via() (ViaHeader, bool) { return firstHeader[ViaHeader](h, "Via") }
func (h *headers) ViaHop() (*ViaHop, bool) {
	chain, _ := h.Via()
	if len(chain) == 0 {
		return nil, false
	}
	return chain[0], true
}
func (h *headers) CallID() (*CallID, bool)         { return firstHeader[*CallID](h, "Call-ID") }
func (h *headers) CSeq() (*CSeq, bool)             { return firstHeader[*CSeq](h, "CSeq") }
func (h *headers) Contact() (*ContactHeader, bool) { return firstHeader[*ContactHeader](h, "Contact") }
func (h *headers) ContentLength() (*ContentLength, bool) {
	return firstHeader[*ContentLength](h, "Content-Length")
}
func (h *headers) ContentType() (*ContentType, bool) {
	return firstHeader[*ContentType](h, "Content-Type")
}
func (h *headers) From() (*FromHeader, bool) { return firstHeader[*FromHeader](h, "From") }
func (h *headers) To() (*ToHeader, bool)     { return firstHeader[*ToHeader](h, "To") }

func (h *headers) AppendHeader(field Header) {
	if isNilInterfaceValue(field) {
		return
	}
	key := strings.ToLower(field.Name())
	if _, exists := h.headers[key]; !exists {
		h.headerOrder = append(h.headerOrder, key)
	}
	h.headers[key] = append(h.headers[key], field)
}

func isNilInterfaceValue(value any) bool {
	if value == nil {
		return true
	}
	reflected := reflect.ValueOf(value)
	switch reflected.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return reflected.IsNil()
	default:
		return false
	}
}

func (h headers) String() string {
	var b strings.Builder
	for _, key := range h.headerOrder {
		for _, field := range h.headers[key] {
			b.WriteString(field.String())
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

func (h *headers) GetHeaders(name string) []Header {
	if h.headers == nil {
		*h = *newHeaders(nil)
	}
	if fields, ok := h.headers[strings.ToLower(name)]; ok {
		return fields
	}
	return []Header{}
}

func (h *headers) Headers() []Header {
	out := make([]Header, 0, len(h.headerOrder))
	for _, key := range h.headerOrder {
		out = append(out, h.headers[key]...)
	}
	return out
}

func (h *headers) RemoveHeader(name string) {
	key := strings.ToLower(name)
	delete(h.headers, key)
	if i := slices.Index(h.headerOrder, key); i >= 0 {
		h.headerOrder = slices.Delete(h.headerOrder, i, i+1)
	}
}

func (h *headers) CloneHeaders() []Header {
	out := h.Headers()
	for i := range out {
		out[i] = out[i].Clone()
	}
	return out
}

type headerParams struct {
	paramOrder []string
	params     map[string]MaybeString
}

func NewParams() Params {
	return &headerParams{paramOrder: []string{}, params: map[string]MaybeString{}}
}
func (p *headerParams) Keys() []string                { return p.paramOrder }
func (p *headerParams) Items() map[string]MaybeString { return p.params }

// Returns the requested parameter value.
func (params *headerParams) Get(key string) (MaybeString, bool) {
	if params == nil {
		return nil, false
	}
	var value MaybeString
	found := false
	for candidate, candidateValue := range params.params {
		if !strings.EqualFold(candidate, key) {
			continue
		}
		if found {
			// 同名参数即使仅大小写不同也存在歧义，调用方不得静默采用其中一个。
			return nil, false
		}
		value = candidateValue
		found = true
	}
	return value, found
}

func (p *headerParams) Add(name string, value MaybeString) Params {
	_, exists := p.params[name]
	p.params[name] = value
	if !exists {
		p.paramOrder = append(p.paramOrder, name)
	}
	return p
}

func (p *headerParams) Has(name string) bool { _, ok := p.Get(name); return ok }
func (p *headerParams) Length() int          { return len(p.params) }
func (p *headerParams) String() string       { return p.ToString('&') }

// Items 允许调用方修改映射，遍历时跳过已移除的键。
func (p *headerParams) ordered(yield func(string, MaybeString) bool) {
	for _, name := range p.paramOrder {
		if value, ok := p.params[name]; ok && !yield(name, value) {
			return
		}
	}
}

func (p *headerParams) Clone() Params {
	if p == nil {
		return (*headerParams)(nil)
	}
	// Items 可独立增删，按仍可能存在的有序键数预分配，由 Add 合并重插的同名键。
	size := min(len(p.paramOrder), len(p.params))
	if size == 0 {
		return NewParams()
	}
	out := &headerParams{
		paramOrder: make([]string, 0, size),
		params:     make(map[string]MaybeString, size),
	}
	for key, value := range p.ordered {
		out.Add(key, value)
	}
	return out
}

func (p *headerParams) ToString(sep byte) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	first := true
	for name, value := range p.ordered {
		if !first {
			b.WriteRune(rune(sep))
		}
		first = false
		b.WriteString(name)
		if v, ok := value.(String); ok {
			b.WriteByte('=')
			if strings.ContainsAny(v.Str, abnfWs) {
				b.WriteByte('"')
				b.WriteString(v.Str)
				b.WriteByte('"')
			} else {
				b.WriteString(v.Str)
			}
		}
	}
	return b.String()
}

// 参数顺序不影响相等性。左右任一方存在同名歧义时不能选择其中一个值。
func (p *headerParams) Equals(value any) bool {
	right, ok := value.(*headerParams)
	if !ok || right == nil || p == nil || p == right {
		return ok && p == right
	}
	if len(p.params) != len(right.params) {
		return false
	}
	seen := make(map[string]bool, len(p.params))
	for name, expected := range p.params {
		key := strings.ToLower(name)
		if seen[key] {
			return false
		}
		seen[key] = true
		if actual, found := right.Get(name); !found || actual != expected {
			return false
		}
	}
	return true
}

// 标量头保留原来的指针与值两种比较方式。
func equalValue[T comparable](left *T, value any) bool {
	switch right := value.(type) {
	case T:
		return left != nil && *left == right
	case *T:
		return left == right || (left != nil && right != nil && *left == *right)
	default:
		return false
	}
}

type ContentLength uint32

func (*ContentLength) Name() string        { return "Content-Length" }
func (h ContentLength) String() string     { return "Content-Length: " + strconv.FormatUint(uint64(h), 10) }
func (h *ContentLength) Clone() Header     { return h }
func (h *ContentLength) Equals(v any) bool { return equalValue(h, v) }

type CallID string

func (*CallID) Name() string        { return "Call-ID" }
func (h CallID) String() string     { return "Call-ID: " + string(h) }
func (h *CallID) Clone() Header     { return h }
func (h *CallID) Equals(v any) bool { return equalValue(h, v) }

type ContentType string

func (*ContentType) Name() string        { return "Content-Type" }
func (h ContentType) String() string     { return "Content-Type: " + string(h) }
func (h *ContentType) Clone() Header     { return h }
func (h *ContentType) Equals(v any) bool { return equalValue(h, v) }

type Accept string

func (*Accept) Name() string        { return "Accept" }
func (h Accept) String() string     { return "Accept: " + string(h) }
func (h *Accept) Clone() Header     { return h }
func (h *Accept) Equals(v any) bool { return equalValue(h, v) }

type UserAgentHeader string

func (*UserAgentHeader) Name() string        { return "User-Agent" }
func (h UserAgentHeader) String() string     { return "User-Agent: " + string(h) }
func (h *UserAgentHeader) Clone() Header     { return h }
func (h *UserAgentHeader) Equals(v any) bool { return equalValue(h, v) }

type Expires uint32

func (*Expires) Name() string        { return "Expires" }
func (h Expires) String() string     { return "Expires: " + strconv.FormatUint(uint64(h), 10) }
func (h *Expires) Clone() Header     { return h }
func (h *Expires) Equals(v any) bool { return equalValue(h, v) }

type MaxForwards uint32

func (*MaxForwards) Name() string        { return "Max-Forwards" }
func (h MaxForwards) String() string     { return "Max-Forwards: " + strconv.FormatUint(uint64(h), 10) }
func (h *MaxForwards) Clone() Header     { return h }
func (h *MaxForwards) Equals(v any) bool { return equalValue(h, v) }

// ==================   viaHeader   ================

// ViaHeader ViaHeader
type ViaHeader []*ViaHop

func (via ViaHeader) String() string {
	var b strings.Builder
	b.WriteString("Via: ")
	for i, hop := range via {
		if i > 0 {
			b.WriteString(", ")
		}
		hop.writeVia(&b)
	}
	return b.String()
}

func (ViaHeader) Name() string { return "Via" }

func (via ViaHeader) Clone() Header {
	if via == nil {
		return ViaHeader(nil)
	}
	out := make(ViaHeader, len(via))
	for i := range via {
		out[i] = via[i].Clone()
	}
	return out
}

func (via ViaHeader) Equals(other any) bool {
	right, ok := other.(ViaHeader)
	return ok && slices.EqualFunc(via, right, func(a, b *ViaHop) bool { return a.Equals(b) })
}

// ViaHop 记录一跳的协议、传输和发送端地址。省略端口与显式端口 0 分开处理。
type ViaHop struct {
	ProtocolName    string
	ProtocolVersion string
	Transport       string
	Host            string
	Port            *Port
	Params          Params
}

func (hop *ViaHop) SentBy() string {
	host := formatSIPHost(hop.Host)
	if hop.Port == nil {
		return host
	}
	return host + ":" + hop.Port.String()
}

func (hop *ViaHop) writeVia(b *strings.Builder) {
	b.WriteString(hop.ProtocolName)
	b.WriteByte('/')
	b.WriteString(hop.ProtocolVersion)
	b.WriteByte('/')
	b.WriteString(hop.Transport)
	b.WriteByte(' ')
	b.WriteString(hop.SentBy())
	if hop.Params != nil && hop.Params.Length() > 0 {
		b.WriteByte(';')
		b.WriteString(hop.Params.ToString(';'))
	}
}

func (hop *ViaHop) String() string {
	var b strings.Builder
	hop.writeVia(&b)
	return b.String()
}

func (hop *ViaHop) Clone() *ViaHop {
	if hop == nil {
		return nil
	}
	out := *hop
	out.Port = hop.Port.Clone()
	out.Params = copyParams(hop.Params, nil)
	return &out
}

func (hop *ViaHop) Equals(other any) bool {
	rhs, ok := other.(*ViaHop)
	if !ok || hop == nil || rhs == nil {
		return ok && hop == rhs
	}
	if hop.Host != rhs.Host || !hop.Port.Equals(rhs.Port) || hop.Transport != rhs.Transport || hop.ProtocolName != rhs.ProtocolName || hop.ProtocolVersion != rhs.ProtocolVersion {
		return false
	}
	return hop.Params == rhs.Params || (hop.Params != nil && hop.Params.Equals(rhs.Params))
}

// CSeq 由序号和方法共同标识。
type CSeq struct {
	SeqNo      uint32
	MethodName string
}

func (*CSeq) Name() string { return "CSeq" }
func (h *CSeq) String() string {
	return "CSeq: " + strconv.FormatUint(uint64(h.SeqNo), 10) + " " + h.MethodName
}
func (h *CSeq) Clone() Header         { return cloneValue(h) }
func (h *CSeq) Equals(other any) bool { return equalPointer(h, other) }

func cloneValue[T any](src *T) *T {
	if src == nil {
		return nil
	}
	out := *src
	return &out
}

func equalPointer[T comparable](left *T, other any) bool {
	right, ok := other.(*T)
	return ok && (left == right || (left != nil && right != nil && *left == *right))
}

// 具有显示名的三个头共用一种线上格式，各自保留独立类型。
type addressField struct {
	DisplayName MaybeString
	Address     *URI
	Params      Params
}

func (a *addressField) render(name string) string {
	var b strings.Builder
	b.WriteString(name)
	b.WriteString(": ")
	if label, ok := a.DisplayName.(String); ok && label.Str != "" {
		b.WriteByte('"')
		b.WriteString(label.Str)
		b.WriteString(`" `)
	}
	b.WriteByte('<')
	if a.Address == nil {
		b.WriteString("<nil>")
	} else {
		b.WriteString(a.Address.String())
	}
	b.WriteByte('>')
	if a.Params != nil && a.Params.Length() > 0 {
		b.WriteByte(';')
		b.WriteString(a.Params.ToString(';'))
	}
	return b.String()
}

func (a *addressField) copy() *addressField {
	if a == nil {
		return nil
	}
	return &addressField{DisplayName: a.DisplayName, Address: a.Address.Clone(), Params: copyParams(a.Params, nil)}
}

func (a *addressField) same(b *addressField) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.DisplayName != b.DisplayName && (a.DisplayName == nil || !a.DisplayName.Equals(b.DisplayName)) {
		return false
	}
	if !a.Address.Equals(b.Address) {
		return false
	}
	return a.Params == b.Params || (a.Params != nil && a.Params.Equals(b.Params))
}

type ToHeader addressField

func (*ToHeader) Name() string     { return "To" }
func (h *ToHeader) String() string { return (*addressField)(h).render(h.Name()) }
func (h *ToHeader) Clone() Header  { return (*ToHeader)((*addressField)(h).copy()) }
func (h *ToHeader) Equals(other any) bool {
	rhs, ok := other.(*ToHeader)
	return ok && (*addressField)(h).same((*addressField)(rhs))
}

type FromHeader addressField

func (*FromHeader) Name() string     { return "From" }
func (h *FromHeader) String() string { return (*addressField)(h).render(h.Name()) }
func (h *FromHeader) Clone() Header  { return (*FromHeader)((*addressField)(h).copy()) }
func (h *FromHeader) Equals(other any) bool {
	rhs, ok := other.(*FromHeader)
	return ok && (*addressField)(h).same((*addressField)(rhs))
}

type ContactHeader addressField

func (*ContactHeader) Name() string     { return "Contact" }
func (h *ContactHeader) String() string { return (*addressField)(h).render(h.Name()) }
func (h *ContactHeader) Clone() Header  { return (*ContactHeader)((*addressField)(h).copy()) }
func (h *ContactHeader) Equals(other any) bool {
	rhs, ok := other.(*ContactHeader)
	return ok && (*addressField)(h).same((*addressField)(rhs))
}

var defaultAllowMethods = &AllowHeader{
	MethodInvite,
	MethodACK,
	MethodInfo,
	MethodCancel,
	MethodBYE,
	MethodOptions,
	MethodMessage,
	MethodRegister,
	MethodSubscribe,
	MethodNotify,
}

type AllowHeader []string

func (AllowHeader) Name() string     { return "Allow" }
func (a AllowHeader) String() string { return "Allow: " + strings.Join(a, ", ") }
func (a AllowHeader) Clone() Header  { return slices.Clone(a) }
func (a AllowHeader) Equals(v any) bool {
	other, ok := v.(AllowHeader)
	return ok && slices.Equal(a, other)
}

// 路由按经过代理的顺序编码，不对地址排序或去重。
type RouteHeader struct{ Addresses []*URI }
type RecordRouteHeader RouteHeader

func renderRoutes(name string, addresses []*URI) string {
	var b strings.Builder
	b.WriteString(name + ": ")
	for i, u := range addresses {
		if i != 0 {
			b.WriteString(", ")
		}
		b.WriteByte('<')
		b.WriteString(u.String())
		b.WriteByte('>')
	}
	return b.String()
}
func (*RouteHeader) Name() string     { return "Route" }
func (r *RouteHeader) String() string { return renderRoutes(r.Name(), r.Addresses) }
func (r *RouteHeader) Clone() Header  { return r.copy() }
func (r *RouteHeader) copy() *RouteHeader {
	if r == nil {
		return nil
	}
	return &RouteHeader{Addresses: cloneURISlice(r.Addresses)}
}
func (r *RouteHeader) Equals(other any) bool {
	right, ok := other.(*RouteHeader)
	if !ok || r == nil || right == nil {
		return ok && r == right
	}
	return slices.EqualFunc(r.Addresses, right.Addresses, func(a, b *URI) bool { return a.Equals(b) })
}

func (*RecordRouteHeader) Name() string     { return "Record-Route" }
func (r *RecordRouteHeader) String() string { return renderRoutes(r.Name(), r.Addresses) }
func (r *RecordRouteHeader) Clone() Header  { return (*RecordRouteHeader)((*RouteHeader)(r).copy()) }
func (r *RecordRouteHeader) Equals(other any) bool {
	right, ok := other.(*RecordRouteHeader)
	return ok && (*RouteHeader)(r).Equals((*RouteHeader)(right))
}

func cloneURISlice(uris []*URI) []*URI {
	if len(uris) == 0 {
		return nil
	}

	cloned := make([]*URI, len(uris))
	for i, uri := range uris {
		if uri != nil {
			cloned[i] = uri.Clone()
		}
	}

	return cloned
}

type SupportedHeader struct{ Options []string }

func (*SupportedHeader) Name() string     { return "Supported" }
func (h *SupportedHeader) String() string { return "Supported: " + strings.Join(h.Options, ", ") }
func (h *SupportedHeader) Clone() Header {
	if h == nil {
		return (*SupportedHeader)(nil)
	}
	return &SupportedHeader{Options: append([]string{}, h.Options...)}
}
func (h *SupportedHeader) Equals(other any) bool {
	right, ok := other.(*SupportedHeader)
	if !ok || h == nil || right == nil {
		return ok && h == right
	}
	return slices.Equal(h.Options, right.Options)
}

// GenericHeader 对扩展字段只做透明传递。
type GenericHeader struct {
	HeaderName string
	Contents   string
}

func (h *GenericHeader) Name() string      { return h.HeaderName }
func (h *GenericHeader) String() string    { return h.Name() + ": " + h.Contents }
func (h *GenericHeader) Clone() Header     { return cloneValue(h) }
func (h *GenericHeader) Equals(v any) bool { return equalPointer(h, v) }

type XGBVer string

func (XGBVer) Name() string             { return "X-GB-Ver" }
func (v XGBVer) String() string         { return v.Name() + ": " + string(v) }
func (v XGBVer) Clone() Header          { return &v }
func (v *XGBVer) Equals(other any) bool { version, ok := other.(XGBVer); return ok && *v == version }
