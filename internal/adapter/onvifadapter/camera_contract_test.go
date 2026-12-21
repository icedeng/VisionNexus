package onvifadapter

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/beevik/etree"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
)

// 模拟设备故意宣告另一个主机。客户端应只使用服务路径，保留管理员配置的设备地址。
func TestCameraOperations(t *testing.T) {
	type request struct {
		Header struct {
			Username string `xml:"Security>UsernameToken>Username"`
			Password string `xml:"Security>UsernameToken>Password"`
		}
		Body struct {
			Op struct {
				XMLName    xml.Name
				Profile    string  `xml:"ProfileToken"`
				Preset     string  `xml:"PresetToken"`
				Source     string  `xml:"VideoSourceToken"`
				Brightness int     `xml:"ImagingSettings>Brightness"`
				Iris       float64 `xml:"ImagingSettings>Exposure>Iris"`
				Mode       string  `xml:"ImagingSettings>Exposure>Mode"`
				Speed      float64 `xml:"Focus>Continuous>Speed"`
				Timeout    string
				Velocity   struct {
					X float64 `xml:"x,attr"`
					Y float64 `xml:"y,attr"`
				} `xml:"Velocity>PanTilt"`
			} `xml:",any"`
		}
	}
	var actions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q request
		if err := xml.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.Method != "POST" || q.Header.Username != "viewer" || q.Header.Password == "" || q.Header.Password == "test-pass" {
			t.Error("设备请求缺少摘要认证")
		}
		op := q.Body.Op
		name := op.XMLName.Local
		actions = append(actions, name)
		path := "/control"
		data := ""
		switch name {
		case "GetCapabilities":
			path = "/onvif/device_service"
			data = `<Capabilities><Device><XAddr>http://192.0.2.1/info</XAddr></Device><Media><XAddr>http://192.0.2.1/media</XAddr></Media><PTZ><XAddr>http://192.0.2.1/control</XAddr></PTZ><Imaging><XAddr>http://192.0.2.1/image</XAddr></Imaging></Capabilities>`
		case "GetDeviceInformation":
			path = "/info"
			data = `<Manufacturer>Lab</Manufacturer><Model>A</Model><FirmwareVersion>7</FirmwareVersion>`
		case "GetProfiles":
			path = "/media"
			data = `<Profiles token="p1"><Name>主码流</Name></Profiles><Profiles token="p2"><Name>子码流</Name></Profiles>`
		case "GetProfile":
			path = "/media"
			data = `<Profile token="p1"><VideoSourceConfiguration><SourceToken>src</SourceToken></VideoSourceConfiguration></Profile>`
			if len(actions) > 11 {
				data = `<trt:Profile xmlns:trt="http://www.onvif.org/ver10/media/wsdl" xmlns:tt="http://www.onvif.org/ver10/schema" token="p1"><tt:VideoSourceConfiguration><tt:SourceToken>src</tt:SourceToken></tt:VideoSourceConfiguration></trt:Profile>`
			}
		case "GetStreamUri":
			path = "/media"
			data = `<MediaUri><Uri>rtsp://example.invalid/live</Uri></MediaUri>`
		case "SetPreset", "GotoPreset", "RemovePreset":
			if op.Preset != "7" {
				t.Error("预置位编号变化")
			}
		case "ContinuousMove":
			if op.Timeout != "PT1S" || op.Velocity.X != -1 || op.Velocity.Y != 1 {
				t.Error("移动参数变化")
			}
		case "Stop":
		case "Move":
			path = "/image"
			if op.Speed != -1 {
				t.Error("聚焦速度变化")
			}
		case "GetImagingSettings":
			path = "/image"
			data = `<ImagingSettings><Brightness>43</Brightness><Exposure><Mode>AUTO</Mode><Iris>0.6</Iris></Exposure></ImagingSettings>`
		case "SetImagingSettings":
			path = "/image"
			if op.Brightness != 43 || op.Mode != "MANUAL" || op.Iris < 0.899 || op.Iris > 0.901 {
				t.Error("光圈参数变化", op.Mode, op.Iris)
			}
		default:
			t.Errorf("unexpected operation %s", name)
		}
		if path != r.URL.Path {
			t.Error(name, r.URL.Path)
		}
		if (path == "/control" || path == "/media" && name != "GetProfiles") && op.Profile != "p1" {
			t.Error(name, "profile")
		}
		if path == "/image" && op.Source != "src" {
			t.Error(name, "source")
		}
		w.Header().Set("Content-Type", "application/soap+xml")
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><%sResponse>%s</%sResponse></s:Body></s:Envelope>`, name, data, name)
	}))
	defer srv.Close()
	ctx := t.Context()
	cfg := deviceConfig{address: strings.TrimPrefix(srv.URL, "http://"), username: "viewer", password: "test-pass"}
	conn, err := openCamera(ctx, cfg, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	info, err := conn.information(ctx)
	if err != nil || info != (cameraInfo{Manufacturer: "Lab", Model: "A", FirmwareVersion: "7"}) {
		t.Fatal(info, err)
	}
	profiles, err := conn.profiles(ctx)
	if err != nil || len(profiles) != 2 || profiles[0].Token != "p1" || profiles[1].Name != "子码流" {
		t.Fatal(profiles, err)
	}
	a := new(Adapter)
	device := &ipc.Device{ID: "cam"}
	ch := &ipc.Channel{ChannelID: "p1"}
	a.devices.Store("cam", &Device{Device: conn, config: cfg})
	result, err := a.StartPlay(ctx, device, ch)
	if err != nil || result.RTSP != "rtsp://viewer:test-pass@example.invalid/live" {
		t.Fatal("播放地址异常", err)
	}
	for _, action := range []string{"set_preset", "preset_call", "remove_preset", "left_up", "stop", "focus_far", "iris_open"} {
		if err := a.PTZControl(ctx, device, ch, &ipc.PTZControlInput{Action: action, Speed: 255, Preset: 7}); err != nil {
			t.Fatal(action, err)
		}
	}
	srv.Close()
	if got := strings.Join(actions, " "); got != "GetCapabilities GetDeviceInformation GetProfiles GetStreamUri SetPreset GotoPreset RemovePreset ContinuousMove Stop GetProfile Move GetProfile GetImagingSettings SetImagingSettings" {
		t.Fatal(got)
	}
}

func TestCameraRejectsFailedResponses(t *testing.T) {
	for _, code := range []int{200, 401, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte(`<Envelope><Body><Fault/></Body></Envelope>`))
		}))
		_, err := openCamera(t.Context(), deviceConfig{address: strings.TrimPrefix(srv.URL, "http://")}, srv.Client())
		srv.Close()
		if err == nil {
			t.Errorf("unexpected connection success on failure %d", code)
		}
	}
}

func TestCameraServiceAliases(t *testing.T) {
	const primary = `<Media><XAddr>http://192.0.2.1/primary</XAddr></Media>`
	const alternate = `<MediaService><XAddr>http://192.0.2.1/alternate</XAddr></MediaService>`
	for _, tc := range []struct{ capabilities, path string }{
		{primary + alternate, "/primary"},
		{alternate + primary, "/primary"},
		{`<Extension>` + alternate + `</Extension>`, "/alternate"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `<Envelope><Body><GetCapabilitiesResponse><Capabilities>%s<PTZService><XAddr>http://192.0.2.1/control</XAddr></PTZService><ImagingService><XAddr>http://192.0.2.1/image</XAddr></ImagingService></Capabilities></GetCapabilitiesResponse></Body></Envelope>`, tc.capabilities)
		}))
		conn, err := openCamera(t.Context(), deviceConfig{address: strings.TrimPrefix(srv.URL, "http://")}, srv.Client())
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		for key, path := range map[string]string{"trt": tc.path, "tptz": "/control", "timg": "/image", "tds": "/onvif/device_service"} {
			if got := conn.(*soapCamera).endpoints[key]; got != srv.URL+path {
				t.Errorf("服务 %s 端点为 %s，预期路径 %s", key, got, path)
			}
		}
	}
}

func TestCameraStreamAcrossXMLComments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `<Envelope><Body><GetStreamUriResponse><MediaUri>
			<Uri><!--path-->rtsp://camera/<!--part-->east<?lab value?><![CDATA[?a=1]]>&amp;b=2</Uri>
		</MediaUri></GetStreamUriResponse></Body></Envelope>`)
	}))
	defer srv.Close()
	cam := soapCamera{http: srv.Client(), endpoints: map[string]string{"trt": srv.URL}}
	got, err := cam.stream(t.Context(), "main")
	if err != nil || got != "rtsp://camera/east?a=1&b=2" {
		t.Fatalf("取流地址异常 %q，错误 %v", got, err)
	}
}

func TestIrisPreservesImagingNamespaces(t *testing.T) {
	const schema = "http://www.onvif.org/ver10/schema"
	const imaging = "http://www.onvif.org/ver20/imaging/wsdl"
	type field struct {
		XMLName xml.Name
		Text    string  `xml:",chardata"`
		Fields  []field `xml:",any"`
	}
	for _, tc := range []struct{ name, exposure, iris string }{
		{"existing", `<Exposure><Mode>AUTO</Mode><Iris>0.5</Iris></Exposure>`, "0.75"},
		{"absent", "", "0.25"},
		{"split", `<Exposure><Mode>AU<!--mode-->TO</Mode><Iris>0.<?lab value?>5</Iris></Exposure>`, "0.75"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 设备在上层声明默认命名空间，同时将 tt 用于厂商自定义字段。
			input := fmt.Sprintf(`<Response xmlns:img="%s" xmlns="%s" xmlns:tt="urn:camera:extra"><img:ImagingSettings><Brightness>34</Brightness>%s<Sharpness>26</Sharpness><tt:Extra>keep</tt:Extra></img:ImagingSettings></Response>`, imaging, schema, tc.exposure)
			doc := etree.NewDocument()
			if err := doc.ReadFromString(input); err != nil {
				t.Fatal(err)
			}
			settings := doc.Root().SelectElement("ImagingSettings")
			if err := adjustIris(settings, 0.25); err != nil {
				t.Fatal(err)
			}
			// 移到新文档，以独立的 XML 解码器检查写回内容。
			out := etree.NewDocument()
			out.SetRoot(settings)
			data, err := out.WriteToBytes()
			if err != nil {
				t.Fatal(err)
			}
			var updated field
			if err := xml.Unmarshal(data, &updated); err != nil {
				t.Fatal(err)
			}
			want := field{XMLName: xml.Name{Space: imaging, Local: "ImagingSettings"}, Fields: []field{
				{XMLName: xml.Name{Space: schema, Local: "Brightness"}, Text: "34"},
				{XMLName: xml.Name{Space: schema, Local: "Exposure"}, Fields: []field{
					{XMLName: xml.Name{Space: schema, Local: "Mode"}, Text: "MANUAL"},
					{XMLName: xml.Name{Space: schema, Local: "Iris"}, Text: tc.iris},
				}},
				{XMLName: xml.Name{Space: schema, Local: "Sharpness"}, Text: "26"},
				{XMLName: xml.Name{Space: "urn:camera:extra", Local: "Extra"}, Text: "keep"},
			}}
			if !reflect.DeepEqual(updated, want) {
				t.Errorf("写回成像配置异常，得到 %v，预期 %v", updated, want)
			}
		})
	}
}
