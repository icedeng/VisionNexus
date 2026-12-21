package lalmax

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestKeyFrameWireResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/stat/key_frame" {
			t.Errorf("unexpected snapshot call")
		}
		switch r.URL.RawQuery {
		case "stream_name=live/test&type=image":
			w.Write([]byte{0x89, 'P', 'N', 'G', 13, 10, 26, 10})
		case "stream_name=live/test":
			w.Write([]byte{0, 0, 0, 1, 0x65})
		case "stream_name=busy&type=image":
			w.WriteHeader(429)
		case "stream_name=missing&type=image":
			w.WriteHeader(404)
		case "stream_name=bad&type=image":
			fmt.Fprint(w, `{"code":11001,"msg":"absent"}`)
		default:
			t.Errorf("unexpected query %q", r.URL.RawQuery)
		}
	}))
	defer server.Close()
	engine := NewEngine().SetConfig(Config{URL: server.URL, Secret: "mock"})
	if img, err := engine.GetSnapshot(t.Context(), "live/test"); err != nil || string(img) != "\x89PNG\r\n\x1a\n" {
		t.Errorf("image %x %v", img, err)
	}
	if frame, err := engine.GetKeyFrameData(t.Context(), "live/test"); err != nil || string(frame) != "\x00\x00\x00\x01\x65" {
		t.Errorf("frame %x %v", frame, err)
	}
	for stream, want := range map[string]string{"": "stream_name is required", "missing": "stream not found: missing", "busy": "keyframe is being generated, please try again later", "bad": "absent"} {
		if result, err := engine.GetSnapshot(t.Context(), stream); result != nil || err == nil || err.Error() != "lalmax: "+want {
			t.Errorf("stream %q: %v %v", stream, result, err)
		}
	}
}
