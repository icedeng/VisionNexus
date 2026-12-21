package sms

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestNodesKeepIndependentControlAndStreamState(t *testing.T) {
	manager := NewNodeManager(&nodeManagerTestStore{})
	t.Cleanup(manager.Close)
	for _, id := range []string{"east", "west"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			secret := "test+&=" + id
			simulated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var fields map[string]any
				if err := json.NewDecoder(r.Body).Decode(&fields); err != nil || fields["secret"] != secret {
					t.Error("节点凭据不匹配", err)
				}
				switch r.URL.Path {
				case "/index/api/getServerConfig":
					fmt.Fprint(w, `{"code":0,"data":[{"rtc.port":"30000"}]}`)
				case "/index/api/setServerConfig":
					if fields["general.mediaServerId"] != id || fields["rtc.port"] != "30000" || fields["rtc.tcpPort"] != "30000" || fields["rtp_proxy.port_range"] != "30001-30010" {
						t.Error("节点或端口不匹配")
					}
					for _, name := range []string{"on_server_keepalive", "on_play", "on_record_mp4", "on_stream_changed"} {
						hook, err := url.Parse(fmt.Sprint(fields["hook."+name]))
						if err != nil || hook.Host != "[::1]:9090" || hook.Path != "/webhook/"+name || hook.Query().Get("media_server_id") != id || hook.Query().Get("secret") != secret {
							t.Errorf("回调归属错误 %s", name)
						}
					}
					fmt.Fprint(w, `{"code":0}`)
				case "/index/api/getMediaList":
					if fields["app"] != "live" || fields["stream"] != "same" || fields["schema"] != "rtsp" {
						t.Error("查询范围错误")
					}
					fmt.Fprintf(w, `{"code":0,"data":[{"stream":"same","originTypeStr":%q}]}`, id)
				default:
					t.Errorf("未预期的节点请求 %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer simulated.Close()
			addr := simulated.Listener.Addr().(*net.TCPAddr)
			server := &MediaServer{ID: id, IP: addr.IP.String(), HookIP: "::1", Secret: secret, RTPPortRange: "30000-30010", Ports: MediaServerPorts{HTTP: addr.Port}}
			if err := manager.connection(server, 9090); err != nil {
				t.Fatal(err)
			}
			if !manager.IsOnline(id) {
				t.Fatal("配置成功后节点仍离线")
			}
			for range 4 {
				items, err := manager.GetMediaInfo(server, "live", "same")
				if err != nil || len(items) != 1 || items[0].OriginTypeStr != id {
					t.Fatal("同名流归属错误", err)
				}
			}
		})
	}
}
