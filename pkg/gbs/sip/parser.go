package sip

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
)

// The whitespace characters recognised by the Augmented Backus-Naur Form syntax
// that SIP uses (RFC 3261 S.25).
const abnfWs = " \t"

// MaxCSeq 是 SIP 报文允许的最大 CSeq（2**31 - 1）。
// C.f. RFC 3261 S. 8.1.1.5.
const MaxCSeq uint32 = 2147483647

const maxCseq = MaxCSeq

// ValidateCSeq 校验程序化构造的 CSeq；文本解析器会执行同一范围校验。
func ValidateCSeq(seq uint32) error {
	if seq > MaxCSeq {
		return fmt.Errorf("CSeq %d exceeds maximum permitted value %d", seq, MaxCSeq)
	}
	return nil
}

// NextCSeq 返回同一 SIP 对话或事务的下一个序号。序号耗尽时必须结束并重建
// 对话/事务，不能回绕，否则会破坏 RFC 3261 要求的严格单调递增。
func NextCSeq(current uint32) (uint32, error) {
	if current >= MaxCSeq {
		return 0, fmt.Errorf("CSeq is exhausted at maximum permitted value %d", MaxCSeq)
	}
	return current + 1, nil
}

// Parser 保留流式解析调用接口。
type Parser interface {
	Write([]byte) (int, error)
	SetHeaderParser(string, HeaderParser)
	Stop()
	String() string
	Reset()
	ParseHeader(string) ([]Header, error)
}

// HeaderParser 接收小写字段名和裁掉首尾空白的值。
type HeaderParser func(string, string) ([]Header, error)

// 紧凑形式在分派前已规范化，每种头只注册一次。
var defaultHeaderParsers = map[string]HeaderParser{
	"via":            parseViaHeader,
	"call-id":        parseCallID,
	"cseq":           parseCSeq,
	"from":           parseAddressHeader,
	"to":             parseAddressHeader,
	"contact":        parseAddressHeader,
	"route":          parseRouteList,
	"record-route":   parseRouteList,
	"content-length": parseContentLength,
	"max-forwards":   parseUnsignedHeader[MaxForwards](8),
	"expires":        parseUnsignedHeader[Expires](32),
	"content-type":   parseTextHeader[ContentType],
	"accept":         parseTextHeader[Accept],
	"user-agent":     parseTextHeader[UserAgentHeader],
	"supported":      parseTokens,
	"allow":          parseTokens,
}

func parseAddressHeader(name, text string) ([]Header, error) {
	names, uris, params, err := ParseAddressValues(text)
	if err != nil {
		return nil, err
	}
	if name != "contact" && len(uris) > 1 {
		return nil, fmt.Errorf("multiple %s: headers in message:\n%s: %s", name, name, text)
	}
	result := make([]Header, len(uris))
	for i, u := range uris {
		switch name {
		case "from":
			result[i] = &FromHeader{DisplayName: names[i], Address: u, Params: params[i]}
		case "to":
			result[i] = &ToHeader{DisplayName: names[i], Address: u, Params: params[i]}
		case "contact":
			result[i] = &ContactHeader{DisplayName: names[i], Address: u, Params: params[i]}
		}
	}
	return result, nil
}

func parseCSeq(_, text string) ([]Header, error) {
	fields := SplitByWhitespace(text)
	if len(fields) != 2 {
		return nil, fmt.Errorf("CSeq field should have precisely one whitespace section: '%s'", text)
	}
	if !isSIPToken(fields[1]) {
		return nil, fmt.Errorf("CSeq method is invalid")
	}
	seq, err := strconv.ParseUint(fields[0], 10, 32)
	if err != nil {
		return nil, err
	}
	if seq > uint64(MaxCSeq) {
		return nil, fmt.Errorf("invalid CSeq %d: exceeds maximum permitted value 2**31 - 1", seq)
	}
	return []Header{&CSeq{SeqNo: uint32(seq), MethodName: fields[1]}}, nil
}

func parseCallID(_, text string) ([]Header, error) {
	switch {
	case text == "":
		return nil, fmt.Errorf("empty Call-ID body")
	case strings.ContainsAny(text, abnfWs):
		return nil, fmt.Errorf("unexpected whitespace in CallID header body '%s'", text)
	case strings.Contains(text, ";"):
		return nil, fmt.Errorf("unexpected semicolon in CallID header body '%s'", text)
	}
	id := CallID(text)
	return []Header{&id}, nil
}

// 一行 Via 对应一个头。保留每跳的原始大小写，供事务和响应路由使用。
func parseViaHeader(_ string, text string) ([]Header, error) {
	var chain ViaHeader
	var paramErr error
	for raw := range strings.SplitSeq(text, ",") {
		hop, sent, err := parseViaProtocol(raw)
		if err != nil {
			return nil, err
		}
		// 非末跳参数出错时不交付部分 Via。下一跳的协议错误仍优先返回。
		if paramErr != nil {
			return nil, paramErr
		}
		endpoint, _, _ := strings.Cut(sent, ";")
		hop.Host, hop.Port, err = ParseHostPort(endpoint)
		if err != nil {
			return nil, err
		}
		params := sent[len(endpoint):]
		hop.Params, _, paramErr = ParseParams(params, ';', ';', 0, true, true)
		chain = append(chain, hop)
	}
	return []Header{chain}, paramErr
}

func parseViaProtocol(raw string) (*ViaHop, string, error) {
	name, rest, _ := strings.Cut(raw, "/")
	version, remainder, ok := strings.Cut(rest, "/")
	if !ok {
		return nil, "", fmt.Errorf("not enough protocol parts in via header: '%s'", strings.Split(raw, "/"))
	}
	transport := strings.TrimLeft(remainder, abnfWs)
	boundary := strings.IndexAny(transport, abnfWs)
	if boundary < 0 {
		switch len(remainder) - len(transport) {
		case 0:
			return nil, "", fmt.Errorf("expected whitespace after sent-protocol part in via header '%s'", raw)
		case 1:
			return nil, "", fmt.Errorf("empty transport field in via header '%s'", raw)
		}
		transport = ""
	} else {
		transport = transport[:boundary]
	}
	hop := &ViaHop{ProtocolName: strings.TrimSpace(name), ProtocolVersion: strings.TrimSpace(version), Transport: strings.TrimSpace(transport)}
	switch {
	case hop.ProtocolName == "":
		return nil, "", fmt.Errorf("no protocol name provided in via header '%s'", raw)
	case hop.ProtocolVersion == "":
		return nil, "", fmt.Errorf("no version provided in via header '%s'", raw)
	case hop.Transport == "":
		return nil, "", fmt.Errorf("no transport provided in via header '%s'", raw)
	}

	sent := strings.TrimLeft(remainder, abnfWs)[boundary+1:]
	return hop, sent, nil
}

// 数值头沿用各自的位宽，保留溢出时的值和错误。报文长度另行校验。
func parseUnsignedHeader[T MaxForwards | Expires, P interface {
	*T
	Header
}](bits int) HeaderParser {
	return func(_, text string) ([]Header, error) {
		n, err := strconv.ParseUint(text, 10, bits)
		v := T(n)
		return []Header{P(&v)}, err
	}
}

func parseTextHeader[T ContentType | Accept | UserAgentHeader, P interface {
	*T
	Header
}](_, text string) ([]Header, error) {
	value := T(text)
	return []Header{P(&value)}, nil
}

func parseTokens(name, text string) ([]Header, error) {
	tokens := strings.Split(text, ",")
	for i := range tokens {
		tokens[i] = strings.TrimSpace(tokens[i])
	}
	if name == "allow" {
		return []Header{AllowHeader(tokens)}, nil
	}
	return []Header{&SupportedHeader{Options: tokens}}, nil
}

func parseContentLength(_, text string) ([]Header, error) {
	n, err := strconv.ParseUint(text, 10, 32)
	if err != nil {
		return nil, err
	}
	if n > maxSIPBodyBytes {
		return nil, fmt.Errorf("Content-Length exceeds %d bytes", maxSIPBodyBytes)
	}
	size := ContentLength(n)
	return []Header{&size}, nil
}

// ParseAddressValues 只在引号、尖括号外切分地址。出错时返回已经确认的前缀。
func ParseAddressValues(text string) (names []MaybeString, uris []*URI, params []Params, err error) {
	begin := 0
	quoted, angle := false, false
	for i := 0; i <= len(text); i++ {
		if i == len(text) {
			if quoted {
				err = fmt.Errorf("unclosed quotes in address list: %s", text)
				return
			}
			if angle {
				err = fmt.Errorf("'<' without closing '>' in address list: %s", text)
				return
			}
		} else {
			if text[i] == '"' {
				quoted = !quoted
				continue
			}
			if quoted {
				continue
			}
			switch text[i] {
			case '<':
				angle = true
			case '>':
				angle = false
			}
			if text[i] != ',' || angle {
				continue
			}
		}
		name, u, p, e := ParseAddressValue(text[begin:i])
		if e != nil {
			return names, uris, params, e
		}
		names = append(names, name)
		uris = append(uris, u)
		params = append(params, p)
		begin = i + 1
	}
	return
}

// ParseAddressValue 有尖括号时，只有右括号后的参数属于头本身。
func ParseAddressValue(raw string) (name MaybeString, u *URI, params Params, err error) {
	params = NewParams()
	value := strings.TrimSpace(raw)
	if value == "" {
		err = fmt.Errorf("address-type header has empty body")
		return
	}
	quoted := false
	for i, c := range value {
		if c == '"' {
			quoted = !quoted
		}
		if c != '<' || quoted {
			continue
		}
		if i > 0 {
			if value[0] == '"' {
				label, rest, _ := strings.Cut(value[1:], `"`)
				name = String{Str: label}
				value = strings.TrimSpace(rest)
				if value[0] != '<' {
					err = fmt.Errorf("invalid character '%c' following display name in address line; expected '<': %s", value[0], raw)
					return
				}
			} else {
				name = String{Str: strings.TrimSpace(value[:i])}
				value = value[i:]
			}
		}
		break
	}
	var target, tail string
	if bracketed, ok := strings.CutPrefix(value, "<"); ok {
		var closed bool
		target, tail, closed = strings.Cut(bracketed, ">")
		if !closed {
			err = fmt.Errorf("'<' without closing '>' in address %s", raw)
			return
		}
		if target == "" {
			err = fmt.Errorf("empty URI in address %s", raw)
			return
		}
	} else {
		target, _, _ = strings.Cut(value, ";")
		tail = value[len(target):]
	}
	u, err = ParseURI(target)
	if err == nil && tail != "" {
		params, _, err = ParseParams(tail, ';', ';', ',', true, true)
	}
	return
}

func parseRouteList(name, text string) ([]Header, error) {
	_, addresses, _, err := ParseAddressValues(text)
	if err != nil {
		return nil, err
	}
	if name == "route" {
		return []Header{&RouteHeader{Addresses: addresses}}, nil
	}
	return []Header{&RecordRouteHeader{Addresses: addresses}}, nil
}

type parser struct {
	out       chan Message
	in        chan Packet
	done      chan struct{}
	stopOnce  sync.Once
	inputOnce sync.Once
}

// malformedHeader keeps wire-level parse evidence inside a message long enough
// for the common inbound validator to reject it. Silently dropping a malformed
// optional header (for example Record-Route) would change dialog semantics.
type malformedHeader struct {
	raw   string
	cause string
}

func (header *malformedHeader) Name() string { return "X-Malformed-Header" }

func (header *malformedHeader) Clone() Header {
	if header == nil {
		return (*malformedHeader)(nil)
	}
	return &malformedHeader{raw: header.raw, cause: header.cause}
}

func (header *malformedHeader) String() string { return "X-Malformed-Header: rejected" }

func (header *malformedHeader) Equals(other any) bool {
	value, ok := other.(*malformedHeader)
	return ok && header != nil && value != nil && header.raw == value.raw && header.cause == value.cause
}

func newParser() *parser {
	p := &parser{out: make(chan Message), in: make(chan Packet), done: make(chan struct{})}
	go p.start()
	return p
}

func (p *parser) stop() {
	p.stopOnce.Do(func() { close(p.done) })
}

// finish 表示输入已结束，并让解析器排空已经接收的数据后退出。
func (p *parser) finish() {
	p.inputOnce.Do(func() { close(p.in) })
}

func (p *parser) start() {
	defer close(p.out)
	for {
		select {
		case <-p.done:
			return
		case packet, open := <-p.in:
			if !open {
				return
			}
			msg := decodePacket(&packet)
			if msg == nil {
				continue
			}
			select {
			case p.out <- msg:
			case <-p.done:
				return
			}
		}
	}
}

// 每个包单独构造消息，任何校验失败都不会把上一个包的状态带到下一次解析。
func decodePacket(packet *Packet) Message {
	line, err := packet.nextLine()
	if err != nil && err != io.EOF {
		slog.Error("start nextLine", "err", err, "line", line)
	}
	if err != nil || line == "" {
		return nil
	}
	msg := messageFromStartLine(line)
	if msg == nil || !readWireHeaders(packet, msg) {
		return nil
	}
	if len(msg.GetHeaders("Content-Length")) > 1 {
		slog.Warn("reject SIP packet with multiple Content-Length headers")
		return nil
	}
	if length, ok := msg.ContentLength(); ok && (packet.bodylength < 0 || int(*length) != packet.bodylength) {
		slog.Warn("reject SIP packet with mismatched Content-Length", "declared", int(*length), "available", packet.bodylength)
		return nil
	}
	payload, err := packet.getBody()
	if err != nil {
		return nil
	}
	if len(payload) > 0 {
		msg.SetBody(payload, false)
	}
	msg.SetSource(packet.raddr)
	msg.SetConnection(packet.conn)
	return msg
}

func messageFromStartLine(line string) Message {
	switch {
	case isRequest(line):
		method, uri, version, err := ParseRequestLine(line)
		if err != nil {
			slog.Error("start termErr", "err", NewError(err, "parserMessage", "ParseRequestLine", line), "line", line)
			return nil
		}
		return newRequest("", method, uri, version, []Header{}, []byte{}, false)
	case isResponse(line):
		version, code, reason, err := ParseStatusLine(line)
		if err != nil {
			slog.Error("start termErr", "err", NewError(err, "parserMessage", "ParseStatusLine", line), "line", line)
			return nil
		}
		return newResponse("", version, code, reason, []Header{}, []byte{}, false)
	default:
		slog.Error("start unknown", "line", line)
		return nil
	}
}

// 普通折行按原样合并，长度头必须与传输层的分帧规则一致。
func readWireHeaders(packet *Packet, msg Message) bool {
	var pending strings.Builder
	for {
		line, err := packet.nextLine()
		if err != nil {
			return true
		}
		if line != "" && (line[0] == ' ' || line[0] == '\t') {
			if isContentLengthHeaderLine(line) {
				slog.Warn("reject SIP packet with folded Content-Length header")
				return false
			}
			if pending.Len() != 0 {
				pending.WriteByte(' ')
				pending.WriteString(line)
			}
			continue
		}
		if pending.Len() > 0 {
			appendWireHeader(msg, pending.String())
			pending.Reset()
		}
		if line == "" {
			return true
		}
		pending.WriteString(line)
	}
}

func appendWireHeader(msg Message, line string) {
	fields, err := ParseHeader(line)
	if err != nil {
		slog.Error("start flushBuffer", "err", err, "line", line)
		msg.AppendHeader(&malformedHeader{raw: line, cause: err.Error()})
		return
	}
	for _, field := range fields {
		msg.AppendHeader(field)
	}
}

func isContentLengthHeaderLine(line string) bool {
	name, _, ok := strings.Cut(strings.TrimSpace(line), ":")
	if !ok {
		return false
	}
	name = strings.TrimSpace(name)
	return strings.EqualFold(name, "Content-Length") || strings.EqualFold(name, "l")
}

func getBodyLength(data []byte) int {
	_, body, ok := bytes.Cut(data, []byte("\r\n\r\n"))
	if !ok {
		return -1
	}
	return len(body)
}

// 状态文本允许包含任意多个空格，请求行的第三段仅允许协议版本。
func startFields(line string) (first, second, rest string, ok bool) {
	first, tail, _ := strings.Cut(line, " ")
	second, rest, ok = strings.Cut(tail, " ")
	return
}

func isRequest(line string) bool {
	_, _, v, ok := startFields(line)
	return ok && !strings.Contains(v, " ") && len(v) >= 3 && strings.ToUpper(v[:3]) == "SIP"
}

func isResponse(line string) bool {
	v, _, _, ok := startFields(line)
	return ok && len(v) >= 3 && strings.ToUpper(v[:3]) == "SIP"
}

func ParseRequestLine(line string) (string, *URI, string, error) {
	method, target, version, ok := startFields(line)
	if !ok || strings.Contains(version, " ") {
		return "", nil, "", fmt.Errorf("request line should have 2 spaces: '%s'", line)
	}
	if !isSIPToken(method) {
		return "", nil, "", fmt.Errorf("request method is invalid")
	}
	u, err := ParseURI(target)
	return strings.ToUpper(method), u, version, err
}

func ParseStatusLine(line string) (string, int, string, error) {
	version, code, reason, ok := startFields(line)
	if !ok {
		return "", 0, "", fmt.Errorf("status line has too few spaces: '%s'", line)
	}
	n, err := strconv.ParseUint(code, 10, 16)
	return version, int(n), reason, err
}

// ParseURI 保留不支持的协议与可识别但解析失败的地址之间的返回值差异。
func ParseURI(raw string) (*URI, error) {
	scheme, _, ok := strings.Cut(raw, ":")
	switch {
	case strings.TrimSpace(raw) == "*":
		return nil, fmt.Errorf("no Support *")
	case !ok:
		return nil, fmt.Errorf("no ':' in URI %s", raw)
	case !isSIPScheme(scheme):
		return nil, fmt.Errorf("unsupported URI schema %s", scheme)
	}
	target, err := ParseSipURI(raw)
	return &target, err
}

func isSIPScheme(name string) bool {
	switch strings.ToLower(name) {
	case "sip", "sips":
		return true
	}
	return false
}

// ParseSipURI 先取出用户信息。用户名中允许出现分号和问号，百分号编码留给上层处理。
func ParseSipURI(raw string) (u URI, err error) {
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return u, fmt.Errorf("SIP uri contains control characters in %q", raw)
		}
	}
	scheme, address, ok := strings.Cut(raw, ":")
	if !ok {
		return u, fmt.Errorf("no ':' after protocol name in SIP uri '%s'", raw)
	}
	if !isSIPScheme(scheme) {
		return u, fmt.Errorf("invalid SIP uri protocol name in '%s'", raw)
	}
	u.FIsEncrypted = strings.ToLower(scheme) == "sips"
	if address == "" {
		return u, fmt.Errorf("SIP uri has empty address in '%s'", raw)
	}
	if credentials, destination, found := strings.Cut(address, "@"); found {
		if credentials == "" {
			return u, fmt.Errorf("SIP uri has empty user in '%s'", raw)
		}
		if strings.Contains(destination, "@") {
			return u, fmt.Errorf("SIP uri has multiple '@' characters in '%s'", raw)
		}
		user, pass, hasPassword := strings.Cut(credentials, ":")
		u.FUser = String{Str: user}
		if hasPassword {
			u.FPassword = String{Str: pass}
		}
		address = destination
	}
	// 与旧设备兼容，存在分号时优先按 URI 参数划分。
	authority, _, hasOptions := strings.Cut(address, ";")
	if !hasOptions {
		authority, _, _ = strings.Cut(address, "?")
	}
	u.FHost, u.FPort, err = ParseHostPort(authority)
	if err != nil {
		return u, err
	}
	tail := address[len(authority):]
	if hasOptions {
		params, n, e := ParseParams(tail, ';', ';', '?', true, true)
		if e != nil {
			return u, e
		}
		u.FUriParams, tail = params, tail[n:]
	} else {
		u.FUriParams = NewParams()
	}
	headers, n, e := ParseParams(tail, '?', '&', 0, true, false)
	if e != nil {
		return u, e
	}
	u.FHeaders = headers
	if n != len(tail) {
		return u, fmt.Errorf("internal error: parse of SIP uri ended early! '%s'", raw)
	}
	return u, nil
}

// ParseHostPort a text representation of a host[:port] pair.
// The port may or may not be present, so we represent it with a *uint16,
// and return 'nil' if no port was present.
func ParseHostPort(rawText string) (host string, port *Port, err error) {
	if rawText == "" {
		err = fmt.Errorf("host is empty")
		return
	}

	if rawText[0] == '[' {
		endBracket := strings.IndexByte(rawText, ']')
		if endBracket == -1 {
			err = fmt.Errorf("IPv6 host is missing closing bracket in %q", rawText)
			return
		}
		host = rawText[1:endBracket]
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() != nil {
			err = fmt.Errorf("bracketed host is not a valid IPv6 address in %q", rawText)
			return
		}
		remainder := rawText[endBracket+1:]
		if remainder == "" {
			return
		}
		if remainder[0] != ':' || len(remainder) == 1 {
			err = fmt.Errorf("invalid text after bracketed host in %q", rawText)
			return
		}
		port, err = parsePort(remainder[1:])
		return
	}
	if strings.ContainsAny(rawText, "[]") {
		err = fmt.Errorf("invalid bracket in host %q", rawText)
		return
	}

	before, after, ok := strings.Cut(rawText, ":")
	if !ok {
		host = rawText
		return
	}
	if before == "" {
		err = fmt.Errorf("host is empty in %q", rawText)
		return
	}
	if after == "" {
		err = fmt.Errorf("port is empty in %q", rawText)
		return
	}
	if strings.Contains(after, ":") {
		err = fmt.Errorf("IPv6 host must be enclosed in brackets in %q", rawText)
		return
	}

	host = before
	port, err = parsePort(after)

	return
}

func parsePort(raw string) (*Port, error) {
	value, err := strconv.ParseUint(raw, 10, 16)
	if err != nil {
		return nil, err
	}
	port := Port(value)
	return &port, nil
}

// ParseParams 返回已解析的参数和消耗的字节数。结束符属于调用方。
func ParseParams(source string, start, sep, end byte, quoteValues, permitSingletons bool) (Params, int, error) {
	out := NewParams()
	if source == "" {
		return out, 0, nil
	}
	pos := 0
	if start != 0 {
		if source[0] != start {
			return out, 0, fmt.Errorf("expected %c at start of key-value section; got %c. section was %s", start, source[0], source)
		}
		pos++
	}
	for {
		key, val, next, err := readParameter(source, pos, sep, end, quoteValues, permitSingletons)
		if err != nil {
			return out, next, err
		}
		if key == "" {
			return out, next, fmt.Errorf("parameter name is empty in params %q", source)
		}
		if out.Has(key) {
			return out, next, fmt.Errorf("duplicate parameter %q in params %q", key, source)
		}
		out.Add(key, val)
		if next == len(source) || source[next] == end {
			return out, next, nil
		}
		pos = next + 1
	}
}

func readParameter(text string, pos int, sep, end byte, allowQuotes, singletons bool) (string, MaybeString, int, error) {
	var token strings.Builder
	var name string
	quoted := false
	for ; pos < len(text); pos++ {
		c := text[pos]
		if c == sep || c == end {
			if !quoted {
				break
			}
			token.WriteByte(c)
			continue
		}
		switch {
		case c == '=':
			if token.Len() == 0 {
				return "", nil, pos, fmt.Errorf("key of length 0 in params \"%s\"", text)
			}
			if name != "" {
				return "", nil, pos, fmt.Errorf("unexpected '=' char in value token: \"%s\"", text)
			}
			name = token.String()
			token.Reset()
		case c == '"' && allowQuotes:
			if name == "" {
				return "", nil, pos, fmt.Errorf("unexpected '\"' in parameter key in params \"%s\"", text)
			}
			if !quoted && token.Len() > 0 {
				return "", nil, pos, fmt.Errorf("unexpected '\"' in params \"%s\"", text)
			}
			if quoted && pos+1 < len(text) && text[pos+1] != sep {
				return "", nil, pos, fmt.Errorf("unexpected character %c after quoted param in \"%s\"", text[pos+1], text)
			}
			quoted = !quoted
		case quoted || (c != ' ' && c != '\t'):
			token.WriteByte(c)
		}
	}
	if quoted {
		return "", nil, pos, fmt.Errorf("unclosed quotes in parameter string: %s", text)
	}
	if name != "" {
		return name, String{Str: token.String()}, pos, nil
	}
	if !singletons {
		return "", nil, pos, fmt.Errorf("singleton param '%s' when parsing params which disallow singletons: \"%s\"", token.String(), text)
	}
	return token.String(), nil, pos, nil
}

// ParseHeader 对已知紧凑头展开名称，未知扩展头保留原拼写。
func ParseHeader(line string) ([]Header, error) {
	field, body, ok := strings.Cut(line, ":")
	if !ok {
		return []Header{}, fmt.Errorf("field name with no value in header: %s", line)
	}
	name := strings.TrimSpace(field)
	if !isSIPToken(name) {
		return []Header{}, fmt.Errorf("header field name is invalid: %s", name)
	}
	name = canonicalSIPHeaderName(name)
	key, value := strings.ToLower(name), strings.TrimSpace(body)
	if parse := defaultHeaderParsers[key]; parse != nil {
		return parse(key, value)
	}
	return []Header{&GenericHeader{HeaderName: name, Contents: value}}, nil
}

// canonicalSIPHeaderName maps RFC 3261/RFC 3265 compact header names to their
// full names. Header names are case-insensitive; unknown names retain the
// spelling supplied by the peer for backwards-compatible GenericHeader
// handling.
func canonicalSIPHeaderName(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "i":
		return "Call-ID"
	case "m":
		return "Contact"
	case "e":
		return "Content-Encoding"
	case "l":
		return "Content-Length"
	case "c":
		return "Content-Type"
	case "f":
		return "From"
	case "s":
		return "Subject"
	case "k":
		return "Supported"
	case "t":
		return "To"
	case "v":
		return "Via"
	case "o":
		return "Event"
	case "u":
		return "Allow-Events"
	default:
		return name
	}
}

// SplitByWhitespace 仅识别空格与制表符，保留开头的空字段。
func SplitByWhitespace(text string) []string {
	parts := strings.FieldsFunc(text, func(c rune) bool { return c == ' ' || c == '\t' })
	if len(text) > 0 && (text[0] == ' ' || text[0] == '\t') {
		parts = append([]string{""}, parts...)
	}
	return parts
}

func Uint16PtrEq(a, b *uint16) bool { return a == b || (a != nil && b != nil && *a == *b) }
