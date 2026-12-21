package sip

import "testing"

// 无尖括号的设备 Contact 中，expires 属于头参数。
func TestParseHeader(t *testing.T) {
	fields, err := ParseHeader("Contact: sip:1678@192.0.2.14;expires=3600")
	if err != nil || len(fields) != 1 {
		t.Fatalf("single Contact: %v %v", fields, err)
	}
	contact, ok := fields[0].(*ContactHeader)
	if !ok || contact.Address.String() != "sip:1678@192.0.2.14" {
		t.Fatalf("address: %v", fields)
	}
	if expires, found := contact.Params.Get("expires"); !found || expires == nil || expires.String() != "3600" {
		t.Fatalf("expires: %v", contact.Params)
	}
}
