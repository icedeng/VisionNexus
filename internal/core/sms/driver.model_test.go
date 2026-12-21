package sms

import (
	"encoding/json"
	"testing"
)

func TestStreamLiveAddrJSONFieldNames(t *testing.T) {
	for _, sample := range []struct {
		addr     StreamLiveAddr
		http, ws string
	}{
		{StreamLiveAddr{FLV: "http", WSFLV: "websocket"}, "http", "websocket"},
		{StreamLiveAddr{HTTPFLV: "legacy"}, "legacy", ""},
		{StreamLiveAddr{FLV: "new", HTTPFLV: "old"}, "new", ""},
	} {
		encoded, err := json.Marshal(sample.addr)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]string
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"flv": sample.http, "http_flv": sample.http, "ws-flv": sample.ws, "ws_flv": sample.ws} {
			if got, ok := fields[key]; !ok || got != want {
				t.Errorf("%s 缺失或不一致，得到 %q，期望 %q", key, got, want)
			}
		}
	}
}
