package lalmax

import (
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/icedeng/VisionNexus/pkg/zlm"
)

func TestCompatFallbackAndStatus(t *testing.T) {
	const publish = "http://localhost/webhook/on_publish"
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(404)
			return
		}
		var in map[string]any
		if json.NewDecoder(r.Body).Decode(&in) != nil || in["secret"] != "test-only" || r.URL.Query().Get("token") != "test-only" {
			t.Error("缺少节点凭据")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/index/api/getServerConfig":
			fmt.Fprintf(w, `{"code":0,"data":[{"hook.enable":"1","general.mediaServerId":"edge","hook.on_publish":%q,"rtsp.port":"554","rtmp.port":1935}]}`, publish)
		case "/index/api/setServerConfig":
			if in["hook.on_publish"] != publish || in["general.mediaServerId"] != "edge" {
				t.Error("回调配置错误")
			}
			fmt.Fprint(w, `{"code":0}`)
		case "/index/api/getSnap":
			if in["url"] != "rtsp://127.0.0.1/live/test" {
				t.Error("快照地址错误")
			}
			if err := jpeg.Encode(w, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
				t.Error(err)
			}
		case "/index/api/startRecord", "/index/api/stopRecord":
			fmt.Fprint(w, `{"code":0,"result":true}`)
		case "/index/api/close_streams":
			fmt.Fprint(w, `{"code":0,"count_hit":1,"count_closed":1}`)
		case "/index/api/getMediaList":
			fmt.Fprint(w, `{"code":0,"data":[{"app":"live","stream":"test","isRecordingMP4":true}]}`)
		case "/index/api/startSendRtp", "/index/api/startSendRtpTalk":
			fmt.Fprint(w, `{"code":0,"local_port":12000}`)
		case "/index/api/stopSendRtp":
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer service.Close()
	e := NewEngine().SetConfig(Config{URL: service.URL, Secret: "test-only"})
	ctx := t.Context()
	cfg, err := e.GetServerConfig(ctx)
	if err != nil || cfg.RtmpConfig.Addr != ":1935" || cfg.RtspConfig.Addr != ":554" {
		t.Fatal(err)
	}
	if err = e.SetCompatHooks(ctx, "edge", HttpNotifyConfig{}, "", publish); err != nil || !e.PublishHookMatches(ctx, "edge", publish) || e.PublishHookMatches(ctx, "other", publish) {
		t.Fatal("鉴权回调验证失败", err)
	}
	if img, err := e.DriverSnapshot(ctx, "test", zlm.GetSnapRequest{URL: "rtsp://127.0.0.1/live/test"}); err != nil || len(img) == 0 {
		t.Fatal(err)
	}
	if reply, err := e.StartRecord(ctx, StartRecordRequest{Stream: "test", Type: 1}); err != nil || !reply.Result {
		t.Fatal("兼容启录失败", err)
	}
	if reply, err := e.StopRecord(ctx, StopRecordRequest{Stream: "test", Type: 1}); err != nil || !reply.Result {
		t.Fatal("兼容停录失败", err)
	}
	if reply, err := e.CloseStreams(ctx, CloseStreamsRequest{Stream: "test"}); err != nil || reply.CountClosed != 1 {
		t.Fatal("兼容关流失败", err)
	}
	if list, err := e.MediaList(ctx); err != nil || len(list.Data) != 1 || !list.Data[0].IsRecordingMP4 {
		t.Fatal(err)
	}
	if reply, err := e.StartSendRTP(ctx, &zlm.StartSendRTPRequest{Stream: "test"}); err != nil || reply.LocalPort != 12000 {
		t.Fatal(err)
	}
	if reply, err := e.StartSendRTPTalk(ctx, &zlm.StartSendRTPTalkRequest{Stream: "test"}); err != nil || reply.LocalPort != 12000 {
		t.Fatal(err)
	}
	if _, err := e.StopSendRTP(ctx, &zlm.StopSendRTPRequest{Stream: "test"}); err != nil {
		t.Fatal(err)
	}
}

func TestCompatIdleFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name, list, ports string
		idle, failed      bool
	}{
		{"idle", `{"code":0,"data":[]}`, `{"code":0,"data":[]}`, true, false},
		{"active", `{"code":0,"data":[{"stream":"test"}]}`, "", false, false},
		{"waiting", `{"code":0,"data":[]}`, `{"code":0,"data":[{}]}`, false, false},
		{"unknown", `{"code":0}`, "", false, true},
		{"missing", `{"data":[]}`, "", false, true},
		{"failed", `{"code":0,"data":[]}`, `{"error_code":-1,"data":[]}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index/api/getMediaList":
					fmt.Fprint(w, tc.list)
				case "/index/api/listRtpServer":
					fmt.Fprint(w, tc.ports)
				default:
					t.Error(r.URL.Path)
				}
			}))
			defer server.Close()
			e := NewEngine().SetConfig(Config{URL: server.URL})
			idle, err := e.Idle(t.Context())
			if idle != tc.idle || (err != nil) != tc.failed {
				t.Fatal(idle, err)
			}
			if tc.name == "active" {
				if _, err = e.MediaList(t.Context()); err == nil {
					t.Fatal("未报告录像状态时不能推断未录制")
				}
			}
		})
	}
}
