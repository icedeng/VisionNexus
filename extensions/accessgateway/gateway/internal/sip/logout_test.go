package sip

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
)

const logoutHeaders = "Via: SIP/2.0/TCP 127.0.0.1:5061;branch=z9hG4bK123;rport\r\n" +
	"From: <sip:device@example.org>;tag=one\r\nTo: <sip:platform@example.org>\r\n" +
	"Call-ID: logout-1\r\nCSeq: 8 REGISTER\r\nContact: <sip:device@127.0.0.1>\r\nExpires: 0\r\nContent-Length: 0\r\n\r\n"
const logoutRequest = "REGISTER sip:platform@example.org SIP/2.0\r\n" + logoutHeaders
const logoutResponse = "SIP/2.0 200 OK\r\n" + logoutHeaders

func logoutFlow(t *testing.T) (*Hub, *Flow, net.Conn, protocol.Binding) {
	t.Helper()
	h := New(t.Context(), 4, 10, func(protocol.Route, []byte) error { return nil }, nil)
	server, client := net.Pipe()
	t.Cleanup(func() { client.Close(); h.Close() })
	f, err := h.newFlow(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5061}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5060}, "tcp", server)
	if err != nil {
		t.Fatal(err)
	}
	b := protocol.Binding{FlowID: f.Route.FlowID, SubjectID: "device", SubjectType: "device", BindingRevision: "1", ExpiresInMS: 60000}
	if err = h.Bind(b, "bind"); err != nil {
		t.Fatal(err)
	}
	return h, f, client, b
}

func TestLogoutReplyOnlyOriginalTransaction(t *testing.T) {
	h, f, client, b := logoutFlow(t)
	route := f.Route
	h.deliver(f, []byte(logoutRequest))
	if err := h.Bind(b, "unbind"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Authorized(b.FlowID, "device", b.SubjectID); err == nil {
		t.Fatal("解绑后仍可发起请求")
	}
	if _, _, ok := h.AlarmBinding(b.FlowID); ok || len(h.ResumeFlows("").Items) != 0 {
		t.Fatal("解绑后仍可补报或续接")
	}
	h.closeFlow(b.FlowID, "sweep", time.Now())
	if h.Count() != 1 {
		t.Fatal("应答前清扫了连接")
	}
	for _, edit := range [][2]string{{"logout-1", "other"}, {"8 REGISTER", "9 REGISTER"}, {"REGISTER", "MESSAGE"}, {"200 OK", "401 Unauthorized"}, {"z9hG4bK123", "new"}, {"5061", "5062"}, {"device@", "other@"}, {"tag=one", "tag=two"}, {"platform@", "other@"}, {"Expires: 0", "Expires: 60"}, {"CSeq:", "i: extra\r\nCSeq:"}, {"Content-Length: 0", "Content-Length: 1"}} {
		if err := h.Send(route, []byte(strings.Replace(logoutResponse, edit[0], edit[1], 1))); err == nil {
			t.Fatal(edit)
		}
	}
	if h.Send(route, []byte(logoutRequest)) == nil || h.Send(route, []byte(logoutResponse+logoutRequest)) == nil {
		t.Fatal("允许了请求或多帧")
	}
	revision := protocol.Decimal("2")
	for _, change := range []func(*protocol.Route){func(r *protocol.Route) { r.Peer.Port++ }, func(r *protocol.Route) { r.Listener.Port++ }, func(r *protocol.Route) { r.Transport = "udp" }, func(r *protocol.Route) { r.FlowID = "other" }, func(r *protocol.Route) { r.BindingRevision = &revision }, func(r *protocol.Route) { r.BindingRevision = nil }} {
		bad := route
		change(&bad)
		if h.Send(bad, []byte(logoutResponse)) == nil {
			t.Fatal("允许了其他路由")
		}
	}
	reply := strings.Replace(strings.Replace(logoutResponse, ";rport", ";received=127.0.0.1;rport=5061", 1), "platform@example.org>", "platform@example.org>;tag=answer", 1)
	sent := make(chan error, 1)
	go func() { sent <- h.Send(route, []byte(reply)) }()
	client.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, len(reply))
	if _, err := io.ReadFull(client, buf); err != nil || string(buf) != reply {
		t.Fatal("未收到原事务应答", err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if h.Send(route, []byte(reply)) == nil {
		t.Fatal("重复发送")
	}
	h.closeFlow(b.FlowID, "sweep", time.Now().Add(logoutWindow))
	if h.Count() != 0 {
		t.Fatal("应答窗口结束后未回收")
	}
}

func TestLogoutReplyRequiresLiveRequestAndUnbind(t *testing.T) {
	for _, mode := range []string{"missing", "ordinary", "expired", "timeout", "rebound", "same-revision", "invalidated"} {
		t.Run(mode, func(t *testing.T) {
			h, f, _, b := logoutFlow(t)
			route := f.Route
			request := logoutRequest
			if mode == "ordinary" {
				request = strings.Replace(request, "127.0.0.1>", "127.0.0.1>;expires=300", 1)
			}
			if mode != "missing" {
				h.deliver(f, []byte(request))
			}
			if mode == "expired" {
				f.Expires = time.Now().Add(-time.Second)
			} else if err := h.Bind(b, "unbind"); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "timeout":
				f.logout.until = time.Now().Add(-time.Second)
				h.deliver(f, []byte(request))
			case "rebound", "same-revision":
				if mode == "rebound" {
					b.BindingRevision = "2"
				}
				b.SubjectID = "other"
				if err := h.Bind(b, "bind"); err != nil {
					t.Fatal(err)
				}
			case "invalidated":
				h.Invalidate()
			}
			if h.Send(route, []byte(logoutResponse)) == nil {
				t.Fatal("不应允许发送")
			}
		})
	}
}

func TestLogoutTransactionWireForms(t *testing.T) {
	// 平台回写数字时去掉前导零，并用空格分隔 Via 的协议和地址。
	reply, ok := parseLogout([]byte(logoutResponse), true)
	if !ok {
		t.Fatal("标准注销应答未识别")
	}
	for _, tc := range []struct {
		name, before, after string
		match               bool
	}{
		{"sequence", "8 REGISTER", "0008 REGISTER", true},
		{"expiry", "Expires: 0", "Expires: 000", true},
		{"contact", ">\r\nExpires: 0", ">;expires=000\r\nExpires: 3600", true},
		{"length", "Content-Length: 0", "l: 000", true},
		{"via", "/TCP ", "/TCP\t", true},
		{"other-sequence", "8 REGISTER", "0009 REGISTER", false},
		{"bad-sequence", "8 REGISTER", "-8 REGISTER", false},
		{"overflow", "8 REGISTER", "4294967304 REGISTER", false},
		{"missing-expiry", "Expires: 0", "Expires: ", false},
		{"nonzero-contact", ">\r\nExpires: 0", ">;expires=001\r\nExpires: 0", false},
		{"nonzero-length", "Content-Length: 0", "l: 001", false},
		{"signed-length", "Content-Length: 0", "l: +0", false},
		{"other-via", "/TCP ", "/UDP\t", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := strings.Replace(logoutRequest, tc.before, tc.after, 1)
			if request == logoutRequest {
				t.Fatal("样本未替换")
			}
			tx, valid := parseLogout([]byte(request), false)
			if (valid && tx == reply) != tc.match {
				t.Fatalf("注销事务匹配错误，期待 %t", tc.match)
			}
		})
	}
}
