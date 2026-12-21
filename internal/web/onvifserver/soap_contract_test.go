package onvifserver

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/icedeng/VisionNexus/internal/conf"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

type sampleCatalog struct{}

func (sampleCatalog) ListStreamProfiles() []streamProfile {
	return []streamProfile{{"cam1", "门口 & 东侧"}, {"cam2", "门口 & 东侧"}}
}
func (sampleCatalog) GetStreamURI(token, host string) string {
	if token != "cam1" {
		return ""
	}
	return "rtsp://" + host + "/live/a?x=1&y=2"
}
func (sampleCatalog) GetSnapshotURI(token, host string) string {
	return "http://" + host + "/snapshot/" + token
}

func TestServiceOperations(t *testing.T) {
	cfg := conf.DefaultConfig()
	cfg.BuildVersion = "v1.0.0"
	cfg.Server.ONVIF = conf.ServerONVIF{Username: "lab", Password: "test-pass"}
	h := soapHandler(sampleCatalog{}, &cfg, "demo", "192.0.2.2")
	list := strings.Fields(`GetServiceCapabilities GetNetworkInterfaces GetSystemDateAndTime SetSystemDateAndTime GetDiscoveryMode GetDNS GetHostname GetNetworkDefaultGateway GetNetworkProtocols GetNTP GetScopes GetAudioEncoderConfigurations GetAudioSources GetAudioSourceConfigurations GetVideoEncoderConfiguration GetVideoEncoderConfigurations GetVideoEncoderConfigurationOptions GetCapabilities GetServices GetDeviceInformation SystemReboot GetVideoSources GetProfiles GetProfile GetVideoSourceConfigurations GetVideoSourceConfiguration GetStreamUri GetSnapshotUri`)
	for _, name := range append(list, "Unknown", "MissingStream", "BadCredentials") {
		t.Run(name, func(t *testing.T) {
			req := wire.New()
			action, token, key, want := name, "cam1", "test-pass", 200
			switch name {
			case "Unknown":
				want = 400
			case "MissingStream":
				action, token, want = "GetStreamUri", "missing", 400
			case "BadCredentials":
				action, key, want = "GetProfiles", "wrong", 401
			}
			req.Sign("lab", key)
			op := req.Body.CreateElement("trt:" + action)
			wire.Field(op, "trt:ProfileToken", token)
			wire.Field(op, "trt:ConfigurationToken", token)
			data, err := req.Doc.WriteToBytes()
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest("POST", "http://127.0.0.1:15123/onvif/media_service", strings.NewReader(string(data)))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != want {
				t.Fatalf("%s: %d want %d", name, rec.Code, want)
			}
			if want != 200 {
				if !strings.Contains(rec.Body.String(), map[int]string{401: "unauthorized", 400: "unsupported operation"}[want]) {
					t.Fatal(rec.Body.String())
				}
				return
			}
			if rec.Header().Get("Content-Type") != wire.ContentType {
				t.Fatal("content type")
			}
			response, err := wire.Parse(rec.Body.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			result := response.Operation()
			if result == nil || result.Tag != name+"Response" {
				t.Fatal(name, "响应操作不匹配")
			}
			switch name {
			case "GetScopes":
				var scopes []string
				for _, row := range result.SelectElements("Scopes") {
					scopes = append(scopes, wire.Text(row, "ScopeItem"))
				}
				if got := strings.Join(scopes, " "); got != wire.Scopes {
					t.Fatalf("GetScopes 与设备发现不一致，返回 %q，期望 %q", got, wire.Scopes)
				}
			case "GetDeviceInformation":
				if wire.Text(result, "Manufacturer") != "VisionNexus" || wire.Text(result, "SerialNumber") != "demo" {
					t.Fatal("设备信息")
				}
			case "GetProfiles":
				rows := result.SelectElements("Profiles")
				if len(rows) != 2 || rows[1].SelectAttrValue("token", "") != "cam2" || wire.Text(rows[0], "Name") != "门口 & 东侧" {
					t.Fatal("同名 Profile")
				}
			case "GetStreamUri":
				if wire.Text(result, "MediaUri/Uri") != "rtsp://192.0.2.2:15123/live/a?x=1&y=2" {
					t.Fatal("取流地址")
				}
			case "GetSnapshotUri":
				if wire.Text(result, "MediaUri/Uri") != "http://192.0.2.2:15123/snapshot/cam1" {
					t.Fatal("快照地址")
				}
			case "GetCapabilities":
				if wire.Text(result, "Capabilities/Media/XAddr") != "http://192.0.2.2:15123/onvif/media_service" {
					t.Fatal("服务地址")
				}
			}

		})
	}
}

// 两个通道共享前缀，截断标识也可能返回成功，须核对实际响应内容。
type tokenCatalog struct{}

func (tokenCatalog) ListStreamProfiles() []streamProfile {
	return []streamProfile{{"cam1", "东门"}, {"cam12", "西门"}}
}
func (tokenCatalog) GetStreamURI(token, host string) string {
	if token != "cam1" && token != "cam12" {
		return ""
	}
	return "rtsp://" + host + "/" + token
}
func (tokenCatalog) GetSnapshotURI(token, host string) string {
	return "http://" + host + "/" + token + ".jpg"
}

func TestMediaTokenText(t *testing.T) {
	cfg := conf.DefaultConfig()
	cfg.Server.ONVIF = conf.ServerONVIF{Username: "lab", Password: "test-pass"}
	h := soapHandler(tokenCatalog{}, &cfg, "demo", "")
	for _, tc := range []struct {
		name, action, value, want string
		status                    int
	}{
		{"prefix", "GetProfile", "cam1", "东门", 200},
		{"profile", "GetProfile", "cam1<!--备注-->2", "西门", 200},
		{"stream", "GetStreamUri", "cam1<?lab test?>2", "rtsp://example.invalid/cam12", 200},
		{"snapshot", "GetSnapshotUri", "<!--备注-->cam1<![CDATA[2]]>", "http://example.invalid/cam12.jpg", 200},
		{"source", "GetVideoSourceConfiguration", "cam1<!--备注-->&#50;", "cam12", 200},
		{"unknown", "GetStreamUri", "cam1<!--备注-->3", "", 400},
		{"whitespace", "GetStreamUri", "cam1<!--备注--> ", "", 400},
		{"empty", "GetStreamUri", "", "", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := wire.New()
			req.Sign("lab", "test-pass")
			key := "trt:ProfileToken"
			if tc.action == "GetVideoSourceConfiguration" {
				key = "trt:ConfigurationToken"
			}
			wire.Field(req.Body.CreateElement("trt:"+tc.action), key, "TOKEN_XML")
			data, err := req.Doc.WriteToString()
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Replace(data, "TOKEN_XML", tc.value, 1)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("POST", "http://example.invalid/onvif/media_service", strings.NewReader(body)))
			if rec.Code != tc.status {
				t.Fatalf("HTTP %d, want %d", rec.Code, tc.status)
			}
			if tc.status != 200 {
				return
			}
			reply, err := wire.Parse(rec.Body.Bytes())
			if err != nil || reply.Operation() == nil {
				t.Fatalf("无效响应 %v", err)
			}
			op := reply.Operation()
			var got string
			switch tc.action {
			case "GetProfile":
				got = wire.Text(op, "Profile/Name")
			case "GetVideoSourceConfiguration":
				source := op.SelectElement("Configuration")
				if source == nil || source.SelectAttrValue("token", "") != tc.want {
					t.Fatalf("配置标识不匹配，预期 %q", tc.want)
				}
				got = wire.Text(source, "SourceToken")
			default:
				got = wire.Text(op, "MediaUri/Uri")
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
