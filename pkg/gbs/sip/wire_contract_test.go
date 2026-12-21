package sip

import (
	"strings"
	"testing"
)

func TestWireRequestTarget(t *testing.T) {
	const target = `34020%40one:p%3A2@[2001:db8::7]:5061;Transport=TLS;lr?Subject=A%20B&X-ID=07`
	method, u, version, err := ParseRequestLine("invite SiPs:" + target + " SIP/2.0")
	if err != nil || method != "INVITE" || version != "SIP/2.0" || u.String() != "sips:"+target {
		t.Fatalf("request target: %q %v %q %v", method, u, version, err)
	}
	if u.FHost != "2001:db8::7" || u.FPort == nil || *u.FPort != 5061 || !u.FIsEncrypted || !u.FUriParams.Has("LR") || !u.FHeaders.Has("x-id") {
		t.Fatalf("routing fields: %#v", u)
	}
	clone := u.Clone()
	*clone.FPort = 5070
	clone.FUriParams.Add("transport", String{Str: "TCP"})
	clone.FHeaders.Add("Subject", String{Str: "changed"})
	if u.String() != "sips:"+target {
		t.Fatal("editing a cloned request changed the original target")
	}
	for _, text := range []string{"sip:cam;1?2@local", "sip:local:0", "sip:edge:65535", "sip:id@edge;lr"} {
		parsed, err := ParseURI(text)
		if err != nil || parsed.String() != text {
			t.Errorf("%q: %v %v", text, parsed, err)
		}
	}
}

func TestWireViaChain(t *testing.T) {
	const chain = `SIP/2.0/tCp [2001:db8::2]:5080;Branch=z9hG4bK-edge;RPort;note="a b", SIP/2.0/UDP proxy.example;branch=z9hG4bK-proxy`
	h, err := ParseHeader("v: " + chain)
	if err != nil || len(h) != 1 || h[0].String() != "Via: "+chain {
		t.Fatalf("via: %v %v", h, err)
	}
	via := h[0].(ViaHeader)
	if len(via) != 2 || via[0].SentBy() != "[2001:db8::2]:5080" || via[1].Port != nil || sipViaBranchValue(via[0]) != "z9hG4bK-edge" || !via[0].Params.Has("rport") {
		t.Fatalf("invalid transaction hop: %v", via)
	}
	copyVia := via.Clone().(ViaHeader)
	if !via.Equals(copyVia) {
		t.Fatal("cloned Via differs")
	}
	*copyVia[0].Port = 5090
	copyVia[1].Params.Add("branch", String{Str: "new"})
	if via.Equals(copyVia) || via.String() != "Via: "+chain {
		t.Fatal("editing cloned Via affected routing")
	}
}

func TestWireRejectedTargets(t *testing.T) {
	for input, reason := range map[string]string{
		"*": "no Support", "tel:42": "unsupported URI", "sip:cam@@host": "multiple '@'", "sip:@host": "empty user", "sip:edge:65536": "out of range", "sip:[192.0.2.2]": "not a valid IPv6", "sip:cam@h\r": "control characters", "sip:h;LR;lr": "duplicate parameter", "sip:h?x": "singleton param", "sip:h?X=0&x=1": "duplicate parameter",
	} {
		if _, err := ParseURI(input); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%q: want %q, got %v", input, reason, err)
		}
	}
	for _, body := range []string{"SIP/2.0/UDP", "SIP/2.0/UDP 2001:db8::2", "SIP/2.0/TCP [::1]:", "SIP/2.0/TCP host;Branch=1;branch=2", "SIP/2.0/TCP host,", "SIP/2.0/TCP host;branch=x;Branch=y, SIP/2.0/TCP next"} {
		if _, err := ParseHeader("Via: " + body); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestWireAddressBoundaries(t *testing.T) {
	const list = `"Gate, A" <sip:001@[::1];lr>;q=1, sip:002@desk;expires=5`
	hs, err := ParseHeader("m: " + list)
	if err != nil || len(hs) != 2 {
		t.Fatalf("contact list: %v %v", hs, err)
	}
	first := hs[0].(*ContactHeader)
	if !first.Address.FUriParams.Has("lr") || first.Params.Has("lr") || first.DisplayName.String() != "Gate, A" || hs[1].String() != "Contact: <sip:002@desk>;expires=5" {
		t.Fatalf("wrong scope: %v", hs)
	}
	for _, name := range []string{"From", "To", "t", "f"} {
		if _, err := ParseHeader(name + ": " + list); err == nil {
			t.Errorf("%s accepted multiple addresses", name)
		}
	}
	for _, raw := range []string{`"Gate, A <sip:1@host>`, `<sip:2@host`, `<>`, `sip:1@host,`} {
		if _, _, _, err := ParseAddressValues(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestWireParameterScopeAndStartLine(t *testing.T) {
	const prefix = `;X="a ; b";lr;tag=t`
	p, n, err := ParseParams(prefix+"?Subject=x", ';', ';', '?', true, true)
	if err != nil || n != len(prefix) || p.ToString(';') != prefix[1:] {
		t.Fatalf("params: %v %d %v", p, n, err)
	}
	v, code, reason, err := ParseStatusLine("SIP/2.0 403 Device  rejected")
	if err != nil || v != "SIP/2.0" || code != 403 || reason != "Device  rejected" {
		t.Fatalf("status: %s %d %q %v", v, code, reason, err)
	}
	if _, _, _, err := ParseRequestLine("REGISTER  sip:host SIP/2.0"); err == nil {
		t.Fatal("extra space accepted")
	}
	for input, want := range map[string]string{"X-Trace-Ab:  01 ": "X-Trace-Ab: 01", "k: path,timer": "Supported: path, timer", "o: Catalog": "Event: Catalog", "i: abc": "Call-ID: abc", "CSeq: 2147483647\tINVITE": "CSeq: 2147483647 INVITE"} {
		h, e := ParseHeader(input)
		if e != nil || len(h) != 1 || h[0].String() != want {
			t.Errorf("%q: want %q, got %v %v", input, want, h, e)
		}
	}
}

func TestWireBuilderOrderAndOwnership(t *testing.T) {
	u, err := ParseURI("sip:123@edge:5060")
	if err != nil {
		t.Fatal(err)
	}
	addr := &Address{DisplayName: String{Str: "Gate"}, URI: u, Params: NewParams().Add("tag", String{Str: "a"})}
	id := CallID("camera@edge")
	via := &ViaHop{Host: "127.0.0.1"}
	b := NewHeaderBuilder().SetMethod("MESSAGE").SetSeqNo(8).SetFrom(addr).SetTo(addr).SetContact(addr).SetCallID(&id).AddVia(via).SetXGBVerValue(" 2.0 ")
	h := newHeaders(b.Build())
	u.SetHost("other")
	addr.Params.Add("tag", String{Str: "b"})
	want := []string{"Allow", "Via", "CSeq", "From", "To", "Call-ID", "Contact", "Max-Forwards", "User-Agent", "X-GB-Ver"}
	got := h.Headers()
	if len(got) != len(want) {
		t.Fatalf("headers: %v", got)
	}
	for i, field := range got {
		if field.Name() != want[i] {
			t.Errorf("header %d: %s", i, field.Name())
		}
	}
	if via.String() != "SIP/2.0/UDP 127.0.0.1" || got[3].String() != `From: "Gate" <sip:123@edge:5060>;tag=a` || got[4].String() != `To: "Gate" <sip:123@edge:5060>` || got[6].String() != `Contact: "Gate" <sip:123@edge:5060>;tag=a` {
		t.Fatalf("unexpected address or Via: %s", h)
	}
	copyHeaders := newHeaders(h.CloneHeaders())
	copyHeaders.RemoveHeader("vIa")
	from, ok := copyHeaders.From()
	if !ok {
		t.Fatal("missing From")
	}
	from.Address.SetHost("changed")
	if _, ok := h.ViaHop(); !ok || strings.Contains(h.String(), "changed") || !strings.HasSuffix(h.String(), "X-GB-Ver: 2.0\r\n") {
		t.Fatal("cloned headers changed original message")
	}
}

func TestWireTypedFields(t *testing.T) {
	for _, raw := range []string{"Call-ID: a", "CSeq: 9 ACK", "Allow: INVITE, ACK", "Content-Length: 42", "Content-Type: application/sdp", "Expires: 0", "Max-Forwards: 255", "Accept: application/xml", "User-Agent: test", "Supported: a, b", "Route: <sip:edge;lr>, <sip:other>", "Record-Route: <sip:a>", "X-Camera: door", "From: <sip:a>;tag=1", "To: <sip:b>", "Contact: <sip:c>;expires=3600"} {
		fields, err := ParseHeader(raw)
		if err != nil || len(fields) != 1 || fields[0].String() != raw {
			t.Errorf("%q: %v %v", raw, fields, err)
			continue
		}
		h := fields[0]
		clone := h.Clone()
		if !h.Equals(clone) || h.Equals(nil) || clone.String() != raw {
			t.Errorf("clone or comparison: %q", raw)
		}
	}
}
