package gbs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"github.com/ixugo/goddd/pkg/orm"
)

func TestDeviceCatalogCompatibilityPersistsStatus(t *testing.T) {
	adapter, device, channel := newCascadeMediaCore(t)
	api, _ := newVersionGateAPI(GBVersion30)
	api.core, api.cfg = adapter, &conf.SIP{Domain: "3402000000"}
	api.catalogResponses = newMultiResponseCollector(func(item Channels) string { return item.ChannelID })
	const camera = "34020000001310000011"
	if err := adapter.Store().Channel().Update(t.Context(), channel, func(current *ipc.Channel) error {
		current.ChannelID, current.IsOnline = camera, false
		return nil
	}, orm.Where("id = ?", channel.ID)); err != nil {
		t.Fatal(err)
	}
	fixture := string(readGBVersionFixture(t, "3.0", "dahua-catalog.xml"))
	for _, test := range []struct {
		status, want string
	}{
		{"ON", "ON"}, {"OFF", "OFF"}, {" on ", "ON"}, {"Offline", "OFF"}, {"ONLINE", "ON"}, {"OK", "ON"},
	} {
		body := strings.Replace(fixture, ">ON<", ">"+test.status+"<", 1)
		key := buildMultiResponseKey(device.DeviceID, "Catalog", 501)
		api.catalogResponses.Start(key)
		assertFlowOK(t, runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "Catalog", []byte(body), api.sipMessageCatalog))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		result := api.catalogResponses.Wait(ctx, key)
		cancel()
		if !result.Complete || len(result.Items) != 1 || result.Items[0].Status != test.want {
			t.Fatalf("Catalog %q was not collected correctly", test.status)
		}
		if err := api.saveCatalogChannels(device.DeviceID, result.Items); err != nil {
			t.Fatal(err)
		}
		var stored ipc.Channel
		if err := adapter.Store().Channel().Get(t.Context(), &stored, orm.Where("id = ?", channel.ID)); err != nil {
			t.Fatal(err)
		}
		ext := stored.Ext.GBCatalog
		if stored.ChannelID != camera || stored.IsOnline != (test.want == "ON") || stored.PTZType != 1 ||
			ext == nil || ext.Status != test.want || ext.GrassrootsCode != "" || ext.PointType != 0 ||
			ext.StreamNumberList != "0/1" || ext.DownloadSpeed != "1/2/4/8" {
			t.Fatalf("unexpected stored channel for status %q: %+v", test.status, stored)
		}
	}
}

func TestDeviceDahuaQueryReplay(t *testing.T) {
	adapter, _, _ := newCascadeMediaCore(t)
	api, memory := newVersionGateAPI(GBVersion30)
	api.core = adapter
	for _, test := range []struct {
		cmd, fixture string
		sn           int
		handler      func(*sip.Context)
	}{
		{"DeviceInfo", "dahua-info.xml", 502, api.sipMessageDeviceInfo},
		{"ConfigDownload", "dahua-config.xml", 503, api.sipMessageConfigDownload},
	} {
		pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
		api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, test.cmd, test.sn), pending)
		body := readGBVersionFixture(t, "3.0", test.fixture)
		assertFlowOK(t, runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, test.cmd, body, test.handler))
		select {
		case result := <-pending.wait:
			if result.SN != test.sn || result.DeviceID != gb10DeviceID || !strings.Contains(result.XML, "Sample") ||
				strings.Contains(result.XML, "fixture-only") || strings.Contains(result.XML, "SIPServer") ||
				strings.Contains(result.XML, "<Port>") || strings.Contains(result.XML, "Password") {
				t.Fatalf("%s response not sanitized or incorrectly associated", test.cmd)
			}
		default:
			t.Fatalf("%s did not complete", test.cmd)
		}
	}
	var stored ipc.Device
	if err := adapter.Store().Device().Get(t.Context(), &stored, orm.Where("device_id = ?", gb10DeviceID)); err != nil ||
		stored.Ext.Manufacturer != "Dahua" || stored.Ext.Model != "DH-SD6423-AD2-i" {
		t.Fatalf("DeviceInfo not persisted: %v", err)
	}
	state, ok := api.GetQueryState(gb10DeviceID)
	if !ok || state.ConfigDownload == nil || state.ConfigDownload.BasicParam == nil {
		t.Fatal("missing BasicParam")
	}
	param := state.ConfigDownload.BasicParam
	if param.present.DeviceID || param.present.Password || param.present.SIPServerID || !param.present.PositionCapability ||
		strings.Contains(state.ConfigDownload.RawXML, "fixture-only") || memory.device.keepaliveInterval != 60 || memory.device.keepaliveTimeout != 3 {
		t.Fatal("unexpected registration fields or missing heartbeat and positioning values")
	}
}

func TestDeviceCatalogCapabilityCompatibilityBoundaries(t *testing.T) {
	body := string(readGBVersionFixture(t, "3.0", "dahua-catalog.xml"))
	body = strings.Replace(body, "<Owner>0</Owner>", "", 1)
	body = strings.Replace(body, "Dahua", "Other", 1)
	var msg MessageDeviceListResponse
	if err := sip.XMLDecode([]byte(body), &msg); err != nil {
		t.Fatal(err)
	}
	item := msg.Item[0]
	if err := validateDeviceCatalogItemValues(item, GBVersion30); err != nil {
		t.Fatal(err)
	}
	if err := validateCatalogItemValues(item, GBVersion30); err == nil || !strings.Contains(err.Error(), "GrassrootsCode") {
		t.Fatalf("strict point validation changed: %v", err)
	}
	for _, extra := range []string{
		"<GrassrootsCode/>", "<GrassrootsCode>123456</GrassrootsCode>", "<PointType>9</PointType>",
		"<GrassrootsCode>bad</GrassrootsCode><PointType>9</PointType>", "<InstallTime/>",
		"<GrassrootsCode>123456</GrassrootsCode><PointType>1</PointType>",
		"<GrassrootsCode>123456</GrassrootsCode><PointType>2</PointType>",
	} {
		if err := sip.XMLDecode([]byte(strings.Replace(body, "</Info>", extra+"</Info>", 1)), &msg); err != nil {
			t.Fatal(err)
		}
		if err := validateDeviceCatalogItemValues(msg.Item[0], GBVersion30); err == nil {
			t.Fatalf("accepted invalid or incomplete point data: %s", extra)
		}
	}
}

func TestDeviceNVRStatusCompatibility(t *testing.T) {
	for _, version := range []GBProtocolVersion{GBVersion20, GBVersion30} {
		api, _ := newVersionGateAPI(version)
		pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
		api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, "Catalog", 301), pending)
		body := string(readGBVersionFixture(t, "3.0", "device-compat-catalog.xml"))
		body = strings.Replace(body, "<Parental>0", "<Parental>65535", 1)
		body = strings.Replace(body, ">ON<", ">ONLINE<", 1)
		bad := strings.Replace(body, "Hikvision", "Other", 1)
		if !strings.Contains(runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "Catalog", []byte(bad), api.sipMessageCatalog), "SIP/2.0 400") {
			t.Fatal("unexpected Parental accepted for unknown manufacturer")
		}
		assertFlowOK(t, runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "Catalog", []byte(body), api.sipMessageCatalog))
		select {
		case result := <-pending.wait:
			items := result.Data.([]Channels)
			if len(items) != 1 || items[0].Status != "ON" || items[0].Parental != 1 {
				t.Fatalf("NVR Catalog not normalized: %+v", items)
			}
		default:
			t.Fatal("NVR Catalog query not completed")
		}
	}
}

func TestDeviceConfigListAliasRequiresExactRequestAndShape(t *testing.T) {
	const video = `<VendorList Num="1"><Item><StreamNumber>0</StreamNumber><VideoFormat>H.265</VideoFormat><Resolution>1920x1080</Resolution><FrameRate>25</FrameRate><BitRateType>1</BitRateType></Item></VendorList>`
	const osd = `<VendorOSD><Length>10</Length><Width>10</Width><TimeX>0</TimeX><TimeY>0</TimeY><SumNum>1</SumNum><Item><Text>Sample</Text><X>1</X><Y>2</Y></Item></VendorOSD>`
	for _, test := range []struct {
		name, request, section string
		valid                  bool
	}{
		{"video", "VideoParamAttribute", video, true},
		{"osd", "OSDConfig", osd, true},
		{"wrong type", "OSDConfig", video, false},
		{"multiple requests", "VideoParamAttribute,OSDConfig", video, false},
		{"wrong count", "VideoParamAttribute", strings.Replace(video, `Num="1"`, `Num="2"`, 1), false},
		{"two lists", "VideoParamAttribute", video + video, false},
		{"known section", "VideoParamAttribute", strings.ReplaceAll(video, "VendorList", "AudioParamConfig"), false},
		{"unexpected item", "VideoParamAttribute", strings.Replace(video, "</Item>", "<Other/></Item>", 1), false},
		{"duplicate SN", "VideoParamAttribute", video + "<SN>504</SN>", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			api, _ := newVersionGateAPI(GBVersion30)
			pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID, requestedConfig: map[string]struct{}{}}
			for _, name := range strings.Split(test.request, ",") {
				pending.requestedConfig[name] = struct{}{}
			}
			api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, CMDTypeConfigDownload, 504), pending)
			body := []byte(`<Response><CmdType>ConfigDownload</CmdType><SN>504</SN><DeviceID>` + gb10DeviceID + `</DeviceID><Result>OK</Result>` + test.section + `</Response>`)
			response := runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, CMDTypeConfigDownload, body, api.sipMessageConfigDownload)
			if !test.valid {
				if !strings.Contains(response, "SIP/2.0 400") || len(pending.wait) != 0 {
					t.Fatalf("invalid alias accepted: %s", response)
				}
				return
			}
			assertFlowOK(t, response)
			select {
			case result := <-pending.wait:
				if !strings.Contains(result.XML, "<"+test.request) || strings.Contains(result.XML, "Vendor") {
					t.Fatal("config section not normalized")
				}
			default:
				t.Fatal("config query not completed")
			}
		})
	}
}

// 夹具来自现场海康 2022 设备的三个响应，仅替换设备编号、IP 和查询序号。
func TestDevice2022CompatibilityResponseReplay(t *testing.T) {
	adapter, device, _ := newCascadeMediaCore(t)
	if err := adapter.Update(device.DeviceID, func(d *ipc.Device) {
		d.Ext.GBDeclaredVersion, d.Ext.GBEffectiveVersion = "3.0", "3.0"
	}); err != nil {
		t.Fatal(err)
	}
	api, memory := newVersionGateAPI(GBVersion30)
	api.core = adapter
	api.catalogResponses = newMultiResponseCollector(func(item Channels) string { return item.ChannelID })
	catalogKey := buildMultiResponseKey(gb10DeviceID, "Catalog", 301)
	api.catalogResponses.Start(catalogKey)
	for _, test := range []struct {
		cmd, fixture string
		sn           int
		handler      func(*sip.Context)
	}{
		{"Catalog", "device-compat-catalog.xml", 301, api.sipMessageCatalog},
		{"DeviceInfo", "device-compat-info.xml", 302, api.sipMessageDeviceInfo},
		{"ConfigDownload", "device-compat-config.xml", 303, api.sipMessageConfigDownload},
	} {
		pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
		key := buildPendingQueryKey(gb10DeviceID, test.cmd, test.sn)
		api.pendingDeviceQuery.Store(key, pending)
		body := readGBVersionFixture(t, "3.0", test.fixture)
		response := runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, test.cmd, body, test.handler)
		assertFlowOK(t, response)
		select {
		case out := <-pending.wait:
			if out.SN != test.sn || out.DeviceID != gb10DeviceID || out.CmdType != test.cmd {
				t.Fatalf("%s pending result = %+v", test.cmd, out)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s did not complete its query", test.cmd)
		}
		api.pendingDeviceQuery.Delete(key)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	result := api.catalogResponses.Wait(ctx, catalogKey)
	if !result.Complete || len(result.Items) != 1 || result.Items[0].ChannelID != gb10ChannelID ||
		result.Items[0].Owner != "Owner" || result.Items[0].CivilCode != "5001070000" {
		t.Fatalf("Catalog was not collected with its original metadata: %+v", result)
	}
	var stored ipc.Device
	if err := adapter.Store().Device().Get(t.Context(), &stored, orm.Where("device_id = ?", gb10DeviceID)); err != nil {
		t.Fatal(err)
	}
	if stored.Ext.Manufacturer != "Hikvision" || stored.Ext.Firmware != "V5.8.21" || stored.Ext.GBEffectiveVersion != "3.0" {
		t.Fatalf("persisted DeviceInfo or protocol changed: %+v", stored.Ext)
	}
	state, ok := api.GetQueryState(gb10DeviceID)
	if !ok || state.ConfigDownload == nil || state.ConfigDownload.BasicParam == nil ||
		!state.ConfigDownload.BasicParam.present.PositionCapability || state.ConfigDownload.BasicParam.PositionCapability != 0 {
		t.Fatalf("legacy positioning field was not retained: %+v", state)
	}
	if memory.device.GBVersion() != "3.0" || memory.device.keepaliveInterval != 60 || memory.device.keepaliveTimeout != 3 {
		t.Fatal("compatibility changed protocol version or lost heartbeat settings")
	}
}

func TestDevice2022CompatibilityRejectsInvalidResponses(t *testing.T) {
	for _, test := range []struct {
		name, cmd, fixture, old, replacement string
		sn                                   int
	}{
		{"duplicate owner", "Catalog", "device-compat-catalog.xml", "<Owner>Owner</Owner>", "<Owner>Owner</Owner><Owner>duplicate</Owner>", 301},
		{"invalid safety way", "Catalog", "device-compat-catalog.xml", "<SafetyWay>0</SafetyWay>", "<SafetyWay>9</SafetyWay>", 301},
		{"invalid civil code", "Catalog", "device-compat-catalog.xml", "5001070000", "500107000x", 301},
		{"mismatched count", "Catalog", "device-compat-catalog.xml", `Num="1"`, `Num="2"`, 301},
		{"duplicate name", "DeviceInfo", "device-compat-info.xml", "<DeviceName>IP CAMERA</DeviceName>", "<DeviceName>one</DeviceName><DeviceName>two</DeviceName>", 302},
		{"wrong target", "DeviceInfo", "device-compat-info.xml", gb10DeviceID, "34020000001320000999", 302},
		{"duplicate positioning", "ConfigDownload", "device-compat-config.xml", "<PositionCapability>0</PositionCapability>", "<PositionCapability>0</PositionCapability><PositionCapability>1</PositionCapability>", 303},
		{"invalid positioning", "ConfigDownload", "device-compat-config.xml", "<PositionCapability>0</PositionCapability>", "<PositionCapability>3</PositionCapability>", 303},
		{"nonfinite longitude", "ConfigDownload", "device-compat-config.xml", "</BasicParam>", "<Longitude>NaN</Longitude></BasicParam>", 303},
		{"bad status", "Catalog", "dahua-catalog.xml", ">ON<", ">UNKNOWN<", 501},
		{"bad stream", "Catalog", "dahua-catalog.xml", "0/1", "0/7", 501},
		{"bad speed", "Catalog", "dahua-catalog.xml", "1/2/4/8", "1/0", 501},
		{"bad port", "DeviceInfo", "dahua-info.xml", ">80<", ">65536<", 502},
		{"duplicate password", "DeviceInfo", "dahua-info.xml", "</Password>", "</Password><Password/>", 502},
		{"nested login", "DeviceInfo", "dahua-info.xml", "<LoginName>", "<LoginName><DeviceID/>", 502},
		{"bad server port", "ConfigDownload", "dahua-config.xml", ">5060<", ">65536<", 503},
		{"wrong registration", "ConfigDownload", "dahua-config.xml", "</Name>\n        <DeviceID>" + gb10DeviceID, "</Name><DeviceID>" + gb10ChannelID, 503},
		{"duplicate server", "ConfigDownload", "dahua-config.xml", "</SIPServerID>", "</SIPServerID><SIPServerID/>", 503},
		{"bad heartbeat", "ConfigDownload", "dahua-config.xml", ">60<", ">0<", 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			api, _ := newVersionGateAPI(GBVersion30)
			pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
			api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, test.cmd, test.sn), pending)
			handlers := map[string]func(*sip.Context){"Catalog": api.sipMessageCatalog, "DeviceInfo": api.sipMessageDeviceInfo, "ConfigDownload": api.sipMessageConfigDownload}
			body := strings.Replace(string(readGBVersionFixture(t, "3.0", test.fixture)), test.old, test.replacement, 1)
			response := runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, test.name, []byte(body), handlers[test.cmd])
			if !strings.Contains(response, "SIP/2.0 400") {
				t.Fatalf("invalid response accepted: %s", response)
			}
			select {
			case <-pending.wait:
				t.Fatal("invalid response completed a query")
			default:
			}
		})
	}
}

func TestDeviceReceiveCompatibility2016And2022(t *testing.T) {
	for _, version := range []GBProtocolVersion{GBVersion20, GBVersion30} {
		t.Run(string(version), func(t *testing.T) {
			api, _ := newVersionGateAPI(version)
			// 通过真实接收处理器确认顺序和普通扩展兼容，不仅验证结构函数。
			pending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
			api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, "DeviceStatus", 401), pending)
			body := `<Response><Status>OK</Status><Info>vendor extension</Info>` +
				`<DeviceID>` + gb10DeviceID + `</DeviceID><Online>ONLINE</Online><SN>401</SN>` +
				`<Alarmstatus Num="1"><Item><DutyStatus>ONDUTY</DutyStatus><DeviceID>` + gb10ChannelID +
				`</DeviceID></Item></Alarmstatus><Result>OK</Result><CmdType>DeviceStatus</CmdType></Response>`
			assertFlowOK(t, runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "compat-status", []byte(body), api.sipMessageQueryGeneric))
			select {
			case result := <-pending.wait:
				if result.SN != 401 || result.DeviceID != gb10DeviceID {
					t.Fatal("compatibility resolved a different query")
				}
			default:
				t.Fatal("compatible status did not complete pending query")
			}
			for _, bad := range []string{
				strings.Replace(body, `<SN>401</SN>`, `<SN>401</SN><SN>402</SN>`, 1),
				strings.Replace(body, `Num="1"`, `Num="1" num="1"`, 1),
				strings.Replace(body, `Num="1"`, `Num="2"`, 1),
				strings.Replace(body, `<Info>vendor extension</Info>`, `<Info>`+strings.Repeat("x", 1025)+`</Info>`, 1),
			} {
				if err := validateGenericQueryPayloadWithCompatibility(version, "DeviceStatus", []byte(bad), true); err == nil {
					t.Fatal("invalid compatible DeviceStatus accepted")
				}
			}
			for _, fixture := range []struct {
				file, cmd string
				rules     []notificationElementRule
			}{
				{"keepalive.xml", "Keepalive", keepaliveRules},
				{"record-info-response.xml", "RecordInfo", deviceRecordInfoRules(version)},
			} {
				data := string(readGBVersionFixture(t, string(version), fixture.file))
				cmd := "<CmdType>" + fixture.cmd + "</CmdType>"
				data = strings.Replace(data, cmd, "", 1)
				root := "Response"
				if fixture.cmd == "Keepalive" {
					root = "Notify"
				}
				data = strings.Replace(data, "</"+root+">", cmd+"</"+root+">", 1)
				if err := validateDeviceMANSCDPStructure([]byte(data), version, root, fixture.cmd, fixture.rules); err != nil {
					t.Fatalf("%s rejected reordered device response: %v", fixture.cmd, err)
				}
				// 验证兼容函数没有改写共享规则或放宽对外验证。
				if err := validateMANSCDPStructure([]byte(data), root, fixture.cmd, fixture.rules); err == nil {
					t.Fatal("receive compatibility modified strict validation")
				}
			}
			config := []byte(`<Response><Result>OK</Result><BasicParam><HeartBeatCount>3</HeartBeatCount><Expiration>3600</Expiration><Name>camera</Name><HeartBeatInterval>60</HeartBeatInterval></BasicParam><SN>402</SN><DeviceID>` + gb10DeviceID + `</DeviceID><CmdType>ConfigDownload</CmdType></Response>`)
			if err := validateConfigDownloadResponseSingletonsWithCompatibility(config, true); err != nil {
				t.Fatal(err)
			}
			if err := validateBasicParamResponseStructureWithCompatibility(config, version, true); err != nil {
				t.Fatal(err)
			}
			if err := validateBasicParamResponseStructure(config, version); err == nil {
				t.Fatal("strict ConfigDownload accepted reordered fields")
			}
			configPending := &pendingQueryWait{wait: make(chan *DeviceQueryOutput, 1), targetID: gb10DeviceID}
			api.pendingDeviceQuery.Store(buildPendingQueryKey(gb10DeviceID, "ConfigDownload", 402), configPending)
			assertFlowOK(t, runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "compat-config", config, api.sipMessageConfigDownload))
			select {
			case <-configPending.wait:
			default:
				t.Fatal("reordered ConfigDownload did not complete pending query")
			}
			alarm := string(readGBVersionFixture(t, string(version), "alarm-notify.xml"))
			alarm = strings.Replace(alarm, "<CmdType>Alarm</CmdType>", "", 1)
			alarm = strings.Replace(alarm, "</Notify>", "<CmdType>Alarm</CmdType></Notify>", 1)
			if err := validateAlarmStructureWithCompatibility([]byte(alarm), version, true); err != nil {
				t.Fatal("reordered Alarm rejected:", err)
			}
			position := `<Notify><SN>403</SN><CmdType>MobilePosition</CmdType><DeviceID>` + gb10DeviceID + `</DeviceID><Time>2026-11-11T12:00:00</Time>`
			if version == GBVersion20 {
				position += `<Latitude>30</Latitude><Longitude>120</Longitude>`
			} else {
				position += `<SumNum>1</SumNum><DeviceList Num="1"><Item><Latitude>30</Latitude><DeviceID>` + gb10ChannelID + `</DeviceID><Longitude>120</Longitude><CaptureTime>2026-11-11T12:00:00</CaptureTime></Item></DeviceList>`
			}
			if err := validateMobilePositionNotifyStructureWithCompatibility([]byte(position+`</Notify>`), version, true); err != nil {
				t.Fatal("reordered MobilePosition rejected:", err)
			}
		})
	}
}
