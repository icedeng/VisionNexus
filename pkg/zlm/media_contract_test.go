package zlm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestMediaControlWire(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("not a JSON POST")
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
			return
		}
		want := map[string]any{"secret": "demo", "stream": "s", "app": "live", "vhost": "v"}
		switch r.URL.Path {
		case "/index/api/startRecord":
			want["type"] = float64(1)
			fmt.Fprint(w, `{"code":0,"result":true}`)
		case "/index/api/stopRecord":
			want["type"] = float64(1)
			fmt.Fprint(w, `{"code":-100,"msg":"denied"}`)
		case "/index/api/getMediaList":
			want["schema"] = "rtsp"
			fmt.Fprint(w, `{"code":0,"data":[{"stream":"s","isRecordingMP4":true}]}`)
		case "/index/api/close_streams":
			want["force"] = true
			fmt.Fprint(w, `{"code":0,"count_hit":2,"count_closed":1}`)
		case "/index/api/addStreamProxy":
			want["url"] = "rtsp://device.test/stream"
			want["retry_count"] = float64(-1)
			want["rtp_type"] = float64(0)
			want["timeout_sec"] = float64(0)
			want["enable_audio"] = false
			fmt.Fprint(w, `{"code":0,"data":{"key":"stream-key"}}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: unexpected fields: %v", r.URL.Path, got)
		}
	}))
	defer srv.Close()
	e := NewEngine().SetConfig(Config{URL: srv.URL, Secret: "demo"})
	if result, err := e.StartRecord(StartRecordRequest{Type: 1, Vhost: "v", App: "live", Stream: "s", MaxSecond: -1}); err != nil || !result.Result {
		t.Fatalf("start: %v %v", result, err)
	}
	if result, err := e.StopRecord(StopRecordRequest{Type: 1, Vhost: "v", App: "live", Stream: "s"}); result != nil || err == nil || err.Error() != "zlm 鉴权失败: denied" {
		t.Fatalf("stop: %v %v", result, err)
	}
	if result, err := e.GetMediaInfo(GetMediaInfoRequest{Vhost: "v", App: "live", Stream: "s", Schema: "rtsp"}); err != nil || len(result.Data) != 1 || !result.Data[0].IsRecordingMP4 {
		t.Fatalf("media: %v %v", result, err)
	}
	if result, err := e.CloseStreams(CloseStreamsRequest{Vhost: "v", App: "live", Stream: "s", Force: true}); err != nil || result.CountHit != 2 || result.CountClosed != 1 {
		t.Fatalf("close: %v %v", result, err)
	}
	disabled := false
	if result, err := e.AddStreamProxy(AddStreamProxyRequest{Vhost: "v", App: "live", Stream: "s", URL: "rtsp://device.test/stream", RetryCount: -1, EnableAudio: &disabled}); err != nil || result.Data.Key != "stream-key" {
		t.Fatalf("proxy: %v %v", result, err)
	}
}
