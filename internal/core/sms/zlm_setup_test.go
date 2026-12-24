package sms

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/icedeng/VisionNexus/internal/conf"
)

// 仅在已知旧监听端口不同且设置成功后，允许发出一次重启请求。
func TestZLMSetupPortChange(t *testing.T) {
	for _, tc := range []struct {
		name, node, span, previous, rtc, remaining string
		readError, writeError, restart             bool
	}{
		{"unchanged", "branch", "41000-41009", "41000", "41000", "41001-41009", false, false, false},
		{"changed", "branch", "41000-41009", "40000", "41000", "41001-41009", false, false, true},
		{"local_override", DefaultMediaServerID, "41000-41009", "35000", "35000", "35001-35010", false, false, false},
		{"unknown", "branch", "41000-41009", "", "41000", "41001-41009", false, false, false},
		{"invalid_range", "branch", "bogus", "40000", "", "bogus", false, false, false},
		{"read_failed", "branch", "41000-41009", "40000", "41000", "41001-41009", true, false, false},
		{"write_failed", "branch", "41000-41009", "40000", "41000", "41001-41009", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, writes, restarts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/index/api/getServerConfig":
					count := reads.Add(1)
					if tc.readError {
						fmt.Fprint(w, `{"code":-1}`)
						return
					}
					port := tc.previous
					if count > 1 {
						port = tc.rtc
					}
					fmt.Fprintf(w, `{"code":0,"data":[{"rtc.port":%q}]}`, port)
				case "/index/api/setServerConfig":
					writes.Add(1)
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
						return
					}
					for key, want := range map[string]string{"rtc.externIP": "192.0.2.20,127.0.0.1", "rtp_proxy.port_range": tc.remaining, "protocol.enable_mp4": "0", "protocol.mp4_as_player": "1", "rtp.lowLatency": "1", "general.mergeWriteMS": "100", "general.unready_frame_cache": "50", "hook.on_flow_report": "http://localhost/webhook/on_flow_report", "general.flowThreshold": "0"} {
						if payload[key] != want {
							t.Errorf("%s=%v, want %s", key, payload[key], want)
						}
					}
					for _, key := range []string{"rtc.port", "rtc.tcpPort"} {
						v, ok := payload[key]
						if ok != (tc.rtc != "") || ok && v != tc.rtc {
							t.Errorf("%s=%v", key, v)
						}
					}
					if tc.writeError {
						fmt.Fprint(w, `{"code":-1}`)
						return
					}
					fmt.Fprint(w, `{"code":0}`)
				case "/index/api/restartServer":
					restarts.Add(1)
					fmt.Fprint(w, `{"code":0}`)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			d := NewZLMDriver()
			d.legacy.Store(&conf.LegacyAPI{RTCPort: 35000, RTPRange: "35001-35010"})
			addr := srv.Listener.Addr().(*net.TCPAddr)
			ms := &MediaServer{ID: tc.node, IP: addr.IP.String(), SDPIP: "192.0.2.20", Ports: MediaServerPorts{HTTP: addr.Port}, RTPPortRange: tc.span}
			if err := d.Setup(t.Context(), ms, "http://localhost/webhook"); (err != nil) != tc.writeError {
				t.Fatal(err)
			}
			var expected int32
			if tc.restart {
				expected = 1
			}
			if reads.Load() != 1+expected || writes.Load() != 1 || restarts.Load() != expected {
				t.Fatalf("get=%d set=%d restart=%d", reads.Load(), writes.Load(), restarts.Load())
			}
		})
	}
}

func TestLegacyAgentPreservesLocalFlowSettings(t *testing.T) {
	n := NewNodeManager(nil)
	defer n.Close()
	n.PreserveZLMFlow()
	d := n.drivers[ProtocolZLMediaKit].(*ZLMDriver)
	local := d.serverSettings(&MediaServer{ID: DefaultMediaServerID}, "http://localhost/webhook")
	if local.GeneralFlowThreshold != nil || local.HookOnFlowReport != nil || local.HookOnPlay == nil {
		t.Fatal("旧代理下应保留本地流量设置")
	}
	other := d.serverSettings(&MediaServer{ID: "remote"}, "http://localhost/webhook")
	if other.GeneralFlowThreshold == nil || other.HookOnFlowReport == nil {
		t.Fatal("远端节点不受本机代理影响")
	}
}
