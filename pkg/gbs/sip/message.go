package sip

import (
	"bytes"
	"fmt"
	"net"
	"strings"

	"github.com/gofrs/uuid"
)

// MessageID 区分本地消息实例，与对端发送的 Call-ID 分开。
type MessageID string

const (
	MethodRegister  = "REGISTER"
	MethodInvite    = "INVITE"
	MethodACK       = "ACK"
	MethodBYE       = "BYE"
	MethodCancel    = "CANCEL"
	MethodMessage   = "MESSAGE"
	MethodInfo      = "INFO"
	MethodSubscribe = "SUBSCRIBE"
	MethodNotify    = "NOTIFY"
	MethodOptions   = "OPTIONS"
)

// Message 是请求、响应与传输层共用的接口。
type Message interface {
	fmt.Stringer
	Clone() Message
	MessageID() MessageID
	SipVersion() string
	SetSipVersion(string)
	StartLine() string
	IsAck() bool
	IsCancel() bool
	Body() []byte
	SetBody([]byte, bool)

	Headers() []Header
	AppendHeader(Header)
	RemoveHeader(string)
	GetHeaders(string) []Header
	ViaHop() (*ViaHop, bool)
	Via() (ViaHeader, bool)
	From() (*FromHeader, bool)
	To() (*ToHeader, bool)
	Contact() (*ContactHeader, bool)
	CSeq() (*CSeq, bool)
	CallID() (*CallID, bool)
	ContentType() (*ContentType, bool)
	ContentLength() (*ContentLength, bool)

	Transport() string
	GetConnection() Connection
	SetConnection(Connection)
	Source() net.Addr
	Destination() net.Addr
	SetSource(net.Addr)
	SetDestination(net.Addr)
}

type message struct {
	*headers
	messID       MessageID
	sipVersion   string
	startLine    func() string
	body         []byte
	conn         Connection `json:"-"`
	source, dest net.Addr
}

// 接收保留报文原始长度头，发送由 SetBody 生成唯一的长度头。
func (m *message) initialize(id MessageID, version string, line func() string, fields []Header, payload []byte, outbound bool) {
	if id == "" {
		id = MessageID(uuid.Must(uuid.NewV4()).String())
	}
	m.messID, m.sipVersion, m.startLine = id, version, line
	m.headers = newHeaders(fields)
	m.SetBody(payload, outbound)
}

func (m *message) MessageID() MessageID         { return m.messID }
func (m *message) StartLine() string            { return m.startLine() }
func (m *message) SipVersion() string           { return m.sipVersion }
func (m *message) SetSipVersion(version string) { m.sipVersion = version }
func (m *message) Body() []byte                 { return m.body }

func (m *message) String() string {
	line, fields := m.StartLine(), m.headers.String()
	var wire strings.Builder
	wire.Grow(len(line) + len(fields) + 4 + len(m.body))
	wire.WriteString(line)
	wire.WriteString("\r\n")
	wire.WriteString(fields)
	wire.WriteString("\r\n")
	wire.Write(m.body)
	return wire.String()
}

// SetBody sets message body, calculates it length and add 'Content-Length' header.
func (msg *message) SetBody(body []byte, setContentLength bool) {
	msg.body = body
	if setContentLength {
		length := ContentLength(len(body))
		canonical := msg.GetHeaders("Content-Length")
		compact := msg.GetHeaders("l")
		if len(canonical) == 1 && len(compact) == 0 {
			// 保留唯一标准头的原始位置，保证事务重传和持久化指纹字节稳定。
			canonical[0] = &length
			return
		}
		// 缺失、重复或与 compact form `l` 冲突时重建唯一标准头，
		// 避免程序化报文形成歧义帧。
		msg.RemoveHeader("Content-Length")
		msg.RemoveHeader("l")
		msg.AppendHeader(&length)
	}
}

// prepareOutboundContentLength 在最终签名前收敛程序化报文的长度头。
// 签名完成后只能调用 validateOutboundContentLength，避免改写已签名报文。
func prepareOutboundContentLength(msg Message) error {
	if msg == nil {
		return fmt.Errorf("SIP message is nil")
	}
	msg.SetBody(msg.Body(), true)
	return validateOutboundContentLength(msg)
}

func validateOutboundContentLength(msg Message) error {
	if msg == nil {
		return fmt.Errorf("SIP message is nil")
	}
	if compact := msg.GetHeaders("l"); len(compact) != 0 {
		return fmt.Errorf("SIP message must not contain compact Content-Length header")
	}
	headers := msg.GetHeaders("Content-Length")
	if len(headers) != 1 {
		return fmt.Errorf("SIP message must contain exactly one Content-Length header")
	}
	length, ok := headers[0].(*ContentLength)
	if !ok || length == nil {
		return fmt.Errorf("SIP message Content-Length header is invalid")
	}
	if uint64(*length) != uint64(len(msg.Body())) {
		return fmt.Errorf("SIP message Content-Length %d does not match body length %d", *length, len(msg.Body()))
	}
	return nil
}

// serializeOutboundMessage 在网络边界一次性校验并构造线缆报文。
// Header 是公开扩展点，错误实现不得把服务进程带入 panic，也不得注入额外头行。
func serializeOutboundMessage(msg Message) (payload []byte, err error) {
	if msg == nil {
		return nil, fmt.Errorf("SIP message is nil")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			payload = nil
			err = fmt.Errorf("serialize SIP message: %v", recovered)
		}
	}()

	startLine := msg.StartLine()
	if strings.TrimSpace(startLine) == "" || strings.ContainsAny(startLine, "\r\n") {
		return nil, fmt.Errorf("SIP message start line is invalid")
	}
	headerLines, err := outboundHeaderLines(msg)
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	buffer.WriteString(startLine)
	buffer.WriteString("\r\n")
	for _, line := range headerLines {
		buffer.WriteString(line)
		buffer.WriteString("\r\n")
	}
	buffer.WriteString("\r\n")
	buffer.Write(msg.Body())
	return buffer.Bytes(), nil
}

func outboundHeaderLines(msg Message) ([]string, error) {
	headers := msg.Headers()
	lines := make([]string, 0, len(headers))
	for index, header := range headers {
		if isNilInterfaceValue(header) {
			return nil, fmt.Errorf("SIP header %d is nil", index)
		}
		name := strings.TrimSpace(header.Name())
		if !isSIPToken(name) {
			return nil, fmt.Errorf("SIP header %d name is invalid", index)
		}
		if err := validateOutboundHeaderValue(name, header); err != nil {
			return nil, err
		}
		line := header.String()
		if line == "" || strings.ContainsAny(line, "\r\n") {
			return nil, fmt.Errorf("SIP %s header line is invalid", name)
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 || !strings.EqualFold(strings.TrimSpace(line[:colon]), name) {
			return nil, fmt.Errorf("SIP %s header line does not match its name", name)
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// isSIPToken 按 RFC 3261 token 语法约束请求方法、CSeq 方法和 Header 名。
// 逐字节白名单同时拒绝非 ASCII、空白、控制字符及 URI/Header 分隔符。
func isSIPToken(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || strings.ContainsRune("-.!%*_+`'~", rune(character)) {
			continue
		}
		return false
	}
	return true
}

func validateOutboundHeaderValue(name string, header Header) error {
	switch value := header.(type) {
	case ViaHeader:
		if len(value) == 0 {
			return fmt.Errorf("SIP %s header is empty", name)
		}
		for _, hop := range value {
			if hop == nil || strings.TrimSpace(hop.ProtocolName) == "" ||
				strings.TrimSpace(hop.ProtocolVersion) == "" || strings.TrimSpace(hop.Transport) == "" ||
				strings.TrimSpace(hop.Host) == "" || isNilInterfaceValue(hop.Params) {
				return fmt.Errorf("SIP %s header contains an invalid hop", name)
			}
		}
	case *ViaHeader:
		// ViaHeader 的规范动态类型是值类型；指针类型会使 Via()/ViaHop() 无法识别。
		return fmt.Errorf("SIP %s header has invalid type %T", name, header)
	case *FromHeader:
		if value == nil || isNilInterfaceValue(value.Params) {
			return fmt.Errorf("SIP %s header is invalid", name)
		}
		if err := validateOutboundURI(name, value.Address); err != nil {
			return err
		}
	case *ToHeader:
		if value == nil || value.Params != nil && isNilInterfaceValue(value.Params) {
			return fmt.Errorf("SIP %s header is invalid", name)
		}
		if err := validateOutboundURI(name, value.Address); err != nil {
			return err
		}
	case *ContactHeader:
		if value == nil || value.Params != nil && isNilInterfaceValue(value.Params) {
			return fmt.Errorf("SIP %s header is invalid", name)
		}
		if err := validateOutboundURI(name, value.Address); err != nil {
			return err
		}
	case *RouteHeader:
		if value == nil || len(value.Addresses) == 0 {
			return fmt.Errorf("SIP %s header is empty", name)
		}
		for _, uri := range value.Addresses {
			if err := validateOutboundURI(name, uri); err != nil {
				return err
			}
		}
	case *RecordRouteHeader:
		if value == nil || len(value.Addresses) == 0 {
			return fmt.Errorf("SIP %s header is empty", name)
		}
		for _, uri := range value.Addresses {
			if err := validateOutboundURI(name, uri); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateOutboundURI(owner string, uri *URI) error {
	if uri == nil || strings.TrimSpace(uri.Host()) == "" ||
		uri.FUriParams != nil && isNilInterfaceValue(uri.FUriParams) ||
		uri.FHeaders != nil && isNilInterfaceValue(uri.FHeaders) {
		return fmt.Errorf("SIP %s URI is invalid", owner)
	}
	return nil
}

func (m *message) Transport() string {
	hop, ok := m.ViaHop()
	if !ok {
		return DefaultProtocol
	}
	return hop.Transport
}
func (m *message) Source() net.Addr             { return m.source }
func (m *message) Destination() net.Addr        { return m.dest }
func (m *message) SetSource(addr net.Addr)      { m.source = addr }
func (m *message) SetDestination(addr net.Addr) { m.dest = addr }
func (m *message) GetConnection() Connection    { return m.conn }
func (m *message) SetConnection(c Connection)   { m.conn = c }

func (m *message) copyEndpoints(other *message) {
	m.source, m.dest, m.conn = other.source, other.dest, other.conn
}

// URI 的地址、路由参数和请求头各自保留原始转义和顺序。
type URI struct {
	FIsEncrypted         bool
	FUser, FPassword     MaybeString
	FHost                string
	FPort                *Port
	FUriParams, FHeaders Params
}

func (uri *URI) User() MaybeString   { return uri.FUser }
func (uri *URI) Host() string        { return uri.FHost }
func (uri *URI) SetHost(host string) { uri.FHost = host }

func (uri *URI) String() string {
	scheme := "sip:"
	if uri.FIsEncrypted {
		scheme = "sips:"
	}
	var b strings.Builder
	b.WriteString(scheme)
	if user, ok := uri.FUser.(String); ok && user.Str != "" {
		b.WriteString(user.Str)
		if pass, ok := uri.FPassword.(String); ok && pass.Str != "" {
			b.WriteByte(':')
			b.WriteString(pass.Str)
		}
		b.WriteByte('@')
	}
	b.WriteString(formatSIPHost(uri.FHost))
	if uri.FPort != nil {
		b.WriteByte(':')
		b.WriteString(uri.FPort.String())
	}
	writeURIFields(&b, uri.FUriParams, ';', ';')
	writeURIFields(&b, uri.FHeaders, '?', '&')
	return b.String()
}

func writeURIFields(dest *strings.Builder, values Params, prefix, delimiter byte) {
	if values == nil || values.Length() == 0 {
		return
	}
	dest.WriteByte(prefix)
	dest.WriteString(values.ToString(delimiter))
}

func formatSIPHost(host string) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		return host
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func (uri *URI) Clone() *URI {
	if uri == nil {
		return nil
	}
	out := *uri
	out.FPort = uri.FPort.Clone()
	out.FUriParams = copyParams(uri.FUriParams, NewParams)
	out.FHeaders = copyParams(uri.FHeaders, NewParams)
	return &out
}

// Equals 继续使用现有的 URI 参数、百分号编码和大小写比较规则。
func (uri *URI) Equals(val any) bool {
	otherPtr, ok := val.(*URI)
	if !ok || uri == nil || otherPtr == nil || uri == otherPtr {
		return ok && uri == otherPtr
	}

	if uri.FIsEncrypted != otherPtr.FIsEncrypted ||
		!sipURIComponentEqual(uri.FUser, otherPtr.FUser, true) ||
		!sipURIComponentEqual(uri.FPassword, otherPtr.FPassword, true) ||
		!strings.EqualFold(uri.FHost, otherPtr.FHost) ||
		!Uint16PtrEq((*uint16)(uri.FPort), (*uint16)(otherPtr.FPort)) {
		return false
	}
	if !sipURIParamsEqual(uri.FUriParams, otherPtr.FUriParams) {
		return false
	}
	return sipURIHeadersEqual(uri.FHeaders, otherPtr.FHeaders)
}

func sipURIParamsEqual(left, right Params) bool {
	leftParams, ok := normalizedSIPURIParams(left)
	if !ok {
		return false
	}
	rightParams, ok := normalizedSIPURIParams(right)
	if !ok {
		return false
	}
	for name, leftValue := range leftParams {
		if rightValue, exists := rightParams[name]; exists &&
			!sipURIComponentEqual(leftValue, rightValue, false) {
			return false
		}
	}
	// 这些参数会改变 URI 的标准路由或请求语义，不能按扩展参数规则忽略单边值。
	for _, name := range []string{"user", "ttl", "method", "maddr"} {
		_, leftExists := leftParams[name]
		_, rightExists := rightParams[name]
		if leftExists != rightExists {
			return false
		}
	}
	return true
}

func sipURIHeadersEqual(left, right Params) bool {
	leftHeaders, ok := normalizedSIPURIParams(left)
	if !ok {
		return false
	}
	rightHeaders, ok := normalizedSIPURIParams(right)
	if !ok || len(leftHeaders) != len(rightHeaders) {
		return false
	}
	for name, leftValue := range leftHeaders {
		rightValue, exists := rightHeaders[name]
		if !exists || !sipURIComponentEqual(leftValue, rightValue, true) {
			return false
		}
	}
	return true
}

func normalizedSIPURIParams(params Params) (map[string]MaybeString, bool) {
	normalized := make(map[string]MaybeString)
	if params == nil {
		return normalized, true
	}
	for name, value := range params.Items() {
		name = strings.ToLower(normalizeSIPURIPercentEncoding(name))
		if _, duplicate := normalized[name]; duplicate {
			return nil, false
		}
		normalized[name] = value
	}
	return normalized, true
}

func sipURIComponentEqual(left, right MaybeString, caseSensitive bool) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftValue := normalizeSIPURIPercentEncoding(left.String())
	rightValue := normalizeSIPURIPercentEncoding(right.String())
	if caseSensitive {
		return leftValue == rightValue
	}
	return strings.EqualFold(leftValue, rightValue)
}

func normalizeSIPURIPercentEncoding(value string) string {
	var normalized strings.Builder
	normalized.Grow(len(value))
	for index := 0; index < len(value); index++ {
		if value[index] != '%' || index+2 >= len(value) {
			normalized.WriteByte(value[index])
			continue
		}
		high, highOK := fromHex(value[index+1])
		low, lowOK := fromHex(value[index+2])
		if !highOK || !lowOK {
			normalized.WriteByte(value[index])
			continue
		}
		decoded := high<<4 | low
		if isRFC2396Unreserved(decoded) {
			normalized.WriteByte(decoded)
		} else {
			normalized.WriteByte('%')
			normalized.WriteByte(toUpperHex(high))
			normalized.WriteByte(toUpperHex(low))
		}
		index += 2
	}
	return normalized.String()
}

func fromHex(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	case value >= 'A' && value <= 'F':
		return value - 'A' + 10, true
	default:
		return 0, false
	}
}

func toUpperHex(value byte) byte {
	if value < 10 {
		return '0' + value
	}
	return 'A' + value - 10
}

func isRFC2396Unreserved(value byte) bool {
	return value >= 'a' && value <= 'z' ||
		value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' ||
		strings.ContainsRune("-_.!~*'()", rune(value))
}
