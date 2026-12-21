package onvifwire

import (
	"slices"
	"strings"
	"testing"
)

func TestDiscoveryRoundTrip(t *testing.T) {
	raw, err := Probe()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	reply := ProbeResponse(raw, "192.0.2.1", 15123, "lab")
	response, err := Parse(reply)
	if err != nil {
		t.Fatal(err)
	}
	if Text(response.Header, "RelatesTo") != Text(probe.Header, "MessageID") || !slices.Equal(Addresses(reply), []string{"192.0.2.1:15123"}) || ProbeResponse(reply, "", 0, "") != nil || len(Addresses([]byte("broken"))) != 0 {
		t.Fatal("发现消息关联或服务地址异常")
	}
}
func TestUsernameToken(t *testing.T) {
	message := New()
	message.Sign("a&b", "secret")
	raw, err := message.Doc.WriteToBytes()
	if err != nil {
		t.Fatal(err)
	}
	env, err := Parse(raw)
	if err != nil || strings.Contains(string(raw), ">secret<") || !env.Authenticated("a&b", "secret") || env.Authenticated("a&b", "invalid") || env.Authenticated("", "secret") {
		t.Fatal("摘要认证边界异常")
	}
}
