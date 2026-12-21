package sip

import (
	"bytes"
	"strconv"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
)

// 只保留设备当前注销事务的回程信息。期限从收到请求算起，解绑不延长租期。
const logoutWindow = 5 * time.Second

type logoutTransaction struct {
	callID, via, branch, from, tag, to string
	sequence                           uint64
}

type logoutReply struct {
	transaction       logoutTransaction
	until             time.Time
	revoked, consumed bool
}

// headerParam 只读取地址之外的参数，拒绝重复的同名参数。
func headerParam(value, name string) (string, bool) {
	if end := strings.LastIndexByte(value, '>'); end >= 0 {
		value = value[end+1:]
	}
	var found string
	for _, param := range strings.Split(value, ";")[1:] {
		key, v, ok := strings.Cut(param, "=")
		if !strings.EqualFold(strings.TrimSpace(key), name) {
			continue
		}
		if !ok || found != "" || strings.TrimSpace(v) == "" {
			return "", false
		}
		found = strings.TrimSpace(v)
	}
	return found, true
}

func addressURI(value string) string {
	if _, rest, ok := strings.Cut(value, "<"); ok {
		uri, _, end := strings.Cut(rest, ">")
		if !end {
			return ""
		}
		return uri
	}
	uri, _, _ := strings.Cut(value, ";")
	return strings.TrimSpace(uri)
}

// 平台按十进制解析后会省略前导零。仅接受非空且全部为零的字段。
func decimalZero(value string) bool {
	return value != "" && strings.Trim(value, "0") == ""
}

// 平台负责鉴权，网关仅关联单帧 REGISTER 注销和对应的成功响应。
func parseLogout(data []byte, response bool) (logoutTransaction, bool) {
	var none logoutTransaction
	head, body, ok := bytes.Cut(data, []byte("\r\n\r\n"))
	if !ok || len(head) > MaxHeaderBytes || len(body) != 0 {
		return none, false
	}
	lines := strings.Split(string(head), "\r\n")
	if response {
		if lines[0] != "SIP/2.0 200 OK" {
			return none, false
		}
	} else if !strings.HasPrefix(lines[0], "REGISTER ") || !strings.HasSuffix(lines[0], " SIP/2.0") {
		return none, false
	}
	fields := make(map[string]string)
	for _, line := range lines[1:] {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.ContainsAny(line, "\r\n\x00") {
			return none, false
		}
		key := strings.ToLower(strings.TrimSpace(name))
		switch key {
		case "v":
			key = "via"
		case "i":
			key = "call-id"
		case "f":
			key = "from"
		case "t":
			key = "to"
		case "m":
			key = "contact"
		case "l":
			key = "content-length"
		case "via", "call-id", "from", "to", "contact", "content-length", "expires", "cseq":
		default:
			continue
		}
		if _, exists := fields[key]; exists {
			return none, false
		}
		fields[key] = strings.TrimSpace(value)
	}
	if n, present := fields["content-length"]; present && !decimalZero(n) {
		return none, false
	}
	expiry := fields["expires"]
	if !response {
		contactExpiry, valid := headerParam(fields["contact"], "expires")
		if !valid {
			return none, false
		}
		if contactExpiry != "" {
			expiry = contactExpiry
		}
	}
	seq := strings.Fields(fields["cseq"])
	if !decimalZero(expiry) || len(seq) != 2 || seq[1] != "REGISTER" {
		return none, false
	}
	sequence, err := strconv.ParseUint(seq[0], 10, 31)
	if err != nil {
		return none, false
	}
	branch, valid := headerParam(fields["via"], "branch")
	from, to := addressURI(fields["from"]), addressURI(fields["to"])
	tag, ok := headerParam(fields["from"], "tag")
	if !ok || !valid || branch == "" || from == "" || to == "" || fields["call-id"] == "" {
		return none, false
	}
	via, _, _ := strings.Cut(fields["via"], ";")
	// 与平台写回的 Via 一致，仅规范协议和发送地址之间的水平空白。
	separator := strings.IndexAny(via, " \t")
	if separator <= 0 {
		return none, false
	}
	sentBy := strings.TrimLeft(via[separator:], " \t")
	if sentBy == "" || strings.ContainsAny(sentBy, " \t,") {
		return none, false
	}
	// 避免短字段引用整个请求头，尤其是 Authorization。
	return logoutTransaction{
		callID: strings.Clone(fields["call-id"]), sequence: sequence,
		via: via[:separator] + " " + sentBy, branch: strings.Clone(branch),
		from: strings.Clone(from), tag: strings.Clone(tag), to: strings.Clone(to),
	}, true
}

// 调用方持有 Hub.mu，并已校验流、协议和对端。成功应答只可使用一次。
func (f *Flow) allowSend(route protocol.Route, data []byte, now time.Time) bool {
	if now.Before(f.Expires) {
		// 保留有效流的正常收发，拒绝改绑前的注销成功应答。
		if f.logout != nil && f.logout.revoked && bytes.HasPrefix(data, []byte("SIP/2.0 200 ")) {
			tx, ok := parseLogout(data, true)
			return !ok || tx != f.logout.transaction
		}
		return true
	}
	if f.SubjectID != "" || f.logout == nil || !f.logout.revoked || f.logout.consumed || !now.Before(f.logout.until) || route.Listener != f.Route.Listener || route.BindingRevision == nil || *route.BindingRevision != f.BindingRevision {
		return false
	}
	tx, ok := parseLogout(data, true)
	if !ok || tx != f.logout.transaction {
		return false
	}
	f.logout.consumed = true
	return true
}
