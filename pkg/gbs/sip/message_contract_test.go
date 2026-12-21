package sip

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWireResponseAssociation(t *testing.T) {
	target, err := ParseURI("sip:123@edge")
	if err != nil {
		t.Fatal(err)
	}
	req := NewRequest("fixed", MethodInvite, target, "SIP/2.0", nil, []byte("视"))
	for _, raw := range []string{"Record-Route: <sip:proxy;lr>", "Via: SIP/2.0/UDP edge;branch=z9hG4bK-a", "From: <sip:desk>;tag=f", "To: <sip:123@edge>;tag=t", "CSeq: 13 INVITE", "Call-ID: 77", "Timestamp: 23"} {
		fields, e := ParseHeader(raw)
		if e != nil {
			t.Fatal(e)
		}
		req.AppendHeader(fields[0])
	}
	req.SetSource(&net.UDPAddr{Port: 6060})
	req.SetDestination(&net.UDPAddr{Port: 5060})
	if !strings.HasPrefix(req.String(), "INVITE sip:123@edge SIP/2.0\r\nContent-Length: 3\r\n") {
		t.Fatal(req)
	}
	res := NewResponseFromRequest("reply", req, 100, "Trying", nil)
	const expected = "SIP/2.0 100 Trying\r\nContent-Length: 0\r\nRecord-Route: <sip:proxy;lr>\r\nVia: SIP/2.0/UDP edge;branch=z9hG4bK-a\r\nFrom: <sip:desk>;tag=f\r\nTo: <sip:123@edge>;tag=t\r\nCSeq: 13 INVITE\r\nCall-ID: 77\r\nTimestamp: 23\r\nUser-Agent: VisionNexus/1.0\r\n\r\n"
	if res.String() != expected || res.Source() != req.Destination() || res.Destination() != req.Source() || res.MessageID() != "reply" {
		t.Fatalf("reply: %q", res.String())
	}
	if headers := NewResponseFromRequest("", req, 200, "OK", nil).GetHeaders("Timestamp"); len(headers) != 0 {
		t.Fatal("Timestamp copied for final response")
	}
	for _, msg := range []Message{req, res} {
		clone := msg.Clone()
		if clone.MessageID() == "" || clone.MessageID() == msg.MessageID() || clone.String() != msg.String() || clone.Source() != msg.Source() || clone.Destination() != msg.Destination() {
			t.Fatalf("invalid clone %v", clone)
		}
		hop, _ := clone.ViaHop()
		hop.Host = "other"
		if strings.Contains(msg.String(), "other") {
			t.Fatal("shared Via")
		}
	}
}

func TestWireQueryAndCodec(t *testing.T) {
	expected := "<?xml version=\"1.0\" encoding=\"GB2312\"?>\n<Query>\n<CmdType>DeviceInfo</CmdType>\n<SN>12</SN>\n<DeviceID>42</DeviceID>\n</Query>\n"
	if got := string(GetDeviceInfoXMLWithSN("42", 12)); got != expected {
		t.Fatalf("wire xml %q", got)
	}
	if got := fmt.Sprintf(CatalogXML, 12, "42"); got != strings.Replace(expected, "DeviceInfo", "Catalog", 1) {
		t.Fatalf("catalog xml %q", got)
	}
	encoded, err := Utf8ToGbk([]byte("中国"))
	if err != nil || string(encoded) != "\xd6\xd0\xb9\xfa" {
		t.Fatalf("GBK %x %v", encoded, err)
	}
	decoded, err := GbkToUtf8(encoded)
	if err != nil || string(decoded) != "中国" {
		t.Fatalf("UTF-8 %s %v", decoded, err)
	}
	if _, err := Utf8ToGbk([]byte("😀")); err == nil {
		t.Fatal("unsupported GBK character accepted")
	}
	if branch := GenerateBranch(); len(branch) != 39 || !strings.HasPrefix(branch, "z9hG4bK") || strings.Trim(branch[7:], "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") != "" {
		t.Fatalf("branch %s", branch)
	}
	if RandInt(2, 1) != 0 || RandInt(42, 42) != 42 {
		t.Fatal("invalid interval handling")
	}
}

func TestWireHTTPHelpers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		w.WriteHeader(http.StatusConflict)
		fmt.Fprintf(w, "%s|%s|%s", r.Method, r.Header.Get("Content-Type"), b)
	}))
	defer server.Close()
	if got, e := GetRequest(server.URL); e != nil || string(got) != "GET||" {
		t.Fatalf("GET %q %v", got, e)
	}
	if got, e := PostJSONRequest(server.URL, map[string]int{"seq": 2}); e != nil || string(got) != `POST|application/json;charset=UTF-8|{"seq":2}` {
		t.Fatalf("POST %q %v", got, e)
	}
}

func TestWireAuthorizationText(t *testing.T) {
	a, err := AuthFromValueChecked(`Digest realm="lab",nonce="n",algorithm=SHA-256,qop="auth,auth-int",opaque="cam,01"`)
	if err != nil {
		t.Fatal(err)
	}
	a.SetUsername("device").SetPassword("sample").SetMethod("REGISTER").SetURI("sip:edge").SetClientNonce("00000001", "c")
	digest, err := a.CalcResponseChecked()
	if err != nil || len(digest) != 64 || a.Get("response") != digest || a.Get("password") != "" {
		t.Fatal("wrong digest state")
	}
	expected := `Digest realm="lab",algorithm=SHA-256,nonce="n",username="device",uri="sip:edge",response="` + digest + `",qop=auth,nc=00000001,cnonce="c",opaque="cam,01"`
	if a.String() != expected {
		t.Fatal("digest field formatting or order changed")
	}
}
