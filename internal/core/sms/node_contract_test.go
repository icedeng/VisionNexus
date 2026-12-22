package sms

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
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

func TestLalmaxPublishHookRequiresCurrentConnection(t *testing.T) {
	core := NewCore(&nodeManagerTestStore{})
	defer core.Close()
	var published atomic.Value
	published.Store("")
	simulated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config/svr_config", "/api/config/set_server_config":
			w.WriteHeader(404)
		case "/index/api/getServerConfig":
			fmt.Fprintf(w, `{"code":0,"data":[{"rtmp.port":"1935","rtsp.port":"554","general.mediaServerId":"edge","hook.enable":"1","hook.on_publish":%q}]}`, published.Load())
		case "/index/api/setServerConfig":
			var fields map[string]any
			if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
				t.Error(err)
			}
			target, _ := fields["hook.on_publish"].(string)
			published.Store(target)
			hook, err := url.Parse(target)
			if err != nil || hook.Path != "/webhook/on_publish" || hook.Query().Get("media_server_id") != "edge" || hook.Query().Get("secret") != "test-only" {
				t.Error("推流回调未绑定节点")
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer simulated.Close()
	addr := simulated.Listener.Addr().(*net.TCPAddr)
	ms := &MediaServer{ID: "edge", Type: ProtocolLalmax, IP: addr.IP.String(), HookIP: "127.0.0.1", Secret: "test-only", Ports: MediaServerPorts{HTTP: addr.Port}}
	if core.PublishHookVerified(ms) {
		t.Fatal("尚未连接时误报可用")
	}
	if err := core.connection(ms, 9090); err != nil {
		t.Fatal(err)
	}
	if !core.PublishHookVerified(ms) {
		t.Fatal("已应用的鉴权回调未生效")
	}
	changed := *ms
	changed.Secret = "rotated"
	if core.PublishHookVerified(&changed) {
		t.Fatal("密钥轮换沿用了旧回调")
	}
	core.cacheServers.Delete(ms.ID)
	if core.PublishHookVerified(ms) {
		t.Fatal("断开后仍允许签发地址")
	}
}
