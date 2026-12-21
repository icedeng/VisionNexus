package onvifserver

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/beevik/etree"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

func fields(parent *etree.Element, prefix string, pairs ...string) {
	for i := 0; i < len(pairs); i += 2 {
		wire.Field(parent, prefix+":"+pairs[i], pairs[i+1])
	}
}
func attributes(parent *etree.Element, pairs ...string) *etree.Element {
	for i := 0; i < len(pairs); i += 2 {
		parent.CreateAttr(pairs[i], pairs[i+1])
	}
	return parent
}
func (s service) respond(op, body *etree.Element, host string) bool {
	var profiles []streamProfile
	action := op.Tag
	prefix := "tds:"
	if strings.HasPrefix(action, "GetVideo") || strings.HasPrefix(action, "GetAudio") {
		prefix = "trt:"
	}
	switch action {
	case "GetServiceCapabilities", "GetProfile", "GetProfiles", "GetStreamUri", "GetSnapshotUri":
		prefix = "trt:"
	}
	result := body.CreateElement(prefix + action + "Response")
	if prefix == "trt:" {
		profiles = s.ListStreamProfiles()
		return s.media(op, result, profiles, host)
	}
	device := "http://" + host + "/onvif/device_service"
	media := "http://" + host + "/onvif/media_service"
	switch action {
	case "GetDeviceInformation":
		fields(result, "tds", "Manufacturer", "VisionNexus", "Model", "VisionNexus", "FirmwareVersion", s.version, "SerialNumber", s.serial, "HardwareId", "1.00")
	case "GetServices":
		entries := [][2]string{{wire.Device, device}, {wire.Media, media}}
		for _, e := range s.services(host) {
			entries = append(entries, [2]string{e.namespace, e.addr})
		}
		for _, entry := range entries {
			svc := result.CreateElement("tds:Service")
			fields(svc, "tds", "Namespace", entry[0], "XAddr", entry[1])
			fields(svc.CreateElement("tds:Version"), "tt", "Major", "2", "Minor", "5")
		}
	case "GetCapabilities":
		caps := result.CreateElement("tds:Capabilities")
		wire.Field(caps.CreateElement("tt:Device"), "tt:XAddr", device)
		streaming := caps.CreateElement("tt:Media")
		wire.Field(streaming, "tt:XAddr", media)
		fields(streaming.CreateElement("tt:StreamingCapabilities"), "tt", "RTPMulticast", "false", "RTP_TCP", "false", "RTP_RTSP_TCP", "true")
		for _, e := range s.services(host) {
			parent := caps
			if e.name == "Recording" || e.name == "Search" {
				parent = caps.SelectElement("Extension")
				if parent == nil {
					parent = caps.CreateElement("tt:Extension")
				}
			}
			item := parent.CreateElement("tt:" + e.name)
			wire.Field(item, "tt:XAddr", e.addr)
			if e.name == "Events" {
				fields(item, "tt", "WSSubscriptionPolicySupport", "false", "WSPullPointSupport", "true", "WSPausableSubscriptionManagerInterfaceSupport", "false")
			}
		}
	case "GetScopes":
		items := strings.Fields(wire.Scopes)
		// 保留旧客户端可能用于筛选设备的位置标识。
		for _, scope := range []string{items[0], "onvif://www.onvif.org/location/gowvp", items[1], items[2]} {
			fields(result.CreateElement("tds:Scopes"), "tt", "ScopeDef", "Fixed", "ScopeItem", scope)
		}
	case "GetSystemDateAndTime":
		systemTime(result, time.Now())
	case "GetDiscoveryMode":
		wire.Field(result, "tds:DiscoveryMode", "Discoverable")
	case "GetDNS", "GetHostname", "GetNTP":
		result.CreateElement("tds:" + strings.TrimPrefix(action, "Get") + "Information")
	case "GetNetworkDefaultGateway":
		result.CreateElement("tds:NetworkGateway")
	case "GetNetworkInterfaces", "GetNetworkProtocols", "SetSystemDateAndTime": // 兼容应答，不修改系统配置。
	case "SystemReboot":
		wire.Field(result, "tds:Message", "OK")
	default:
		return false
	}
	return true
}
func systemTime(parent *etree.Element, now time.Time) {
	settings := parent.CreateElement("tds:SystemDateAndTime")
	fields(settings, "tt", "DateTimeType", "NTP", "DaylightSavings", "true")
	zone := now
	if zone.IsDST() {
		_, end := zone.ZoneBounds()
		zone = end.Add(25 * time.Hour)
	}
	_, offset := zone.Zone()
	sign := "-"
	if offset < 0 {
		sign = "+"
		offset = -offset
	}
	wire.Field(settings.CreateElement("tt:TimeZone"), "tt:TZ", fmt.Sprintf("GMT%s%02d:%02d", sign, offset/3600, offset/60%60))
	write := func(tag string, t time.Time) {
		item := settings.CreateElement(tag)
		fields(item.CreateElement("tt:Time"), "tt", "Hour", strconv.Itoa(t.Hour()), "Minute", strconv.Itoa(t.Minute()), "Second", strconv.Itoa(t.Second()))
		fields(item.CreateElement("tt:Date"), "tt", "Year", strconv.Itoa(t.Year()), "Month", strconv.Itoa(int(t.Month())), "Day", strconv.Itoa(t.Day()))
	}
	write("tt:UTCDateTime", now.UTC())
	write("tt:LocalDateTime", now)
}
