package gbs

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net"
	"strings"

	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

// 只在设备接收入口兼容字段顺序和扩展位置；不改变必选项、次数、值域及对外标准校验。
func validateDeviceMANSCDPStructure(body []byte, version GBProtocolVersion, root, cmd string, rules []notificationElementRule) error {
	if version != GBVersion20 && version != GBVersion30 {
		return validateMANSCDPStructure(body, root, cmd, rules)
	}
	rule := notificationElementRule{name: root, children: rules}
	return validateMANSCDPStructureRule(body, cmd, deviceReceiveRule(rule, deviceReceiveFieldNames(rule)))
}

func deviceReceiveFieldNames(rule notificationElementRule) []string {
	names := []string{rule.name}
	for _, child := range rule.children {
		names = append(names, deviceReceiveFieldNames(child)...)
	}
	return names
}

func deviceReceiveRule(rule notificationElementRule, known []string) notificationElementRule {
	// 克隆规则树，避免污染全局切片和并发使用的严格发送规则。
	rule.children = append([]notificationElementRule(nil), rule.children...)
	if len(rule.children) > 0 {
		rule.allowKnownAnyOrder = true
	}
	if rule.allowUnknownTail {
		// 标准字段错放到其他层级不能伪装为厂商扩展。
		rule.knownChildren = append(append([]string(nil), rule.knownChildren...), known...)
	}
	for i := range rule.children {
		rule.children[i] = deviceReceiveRule(rule.children[i], known)
	}
	return rule
}

// 声明 2022、但仍上报旧版字段的固件不降级协议版本。
func validateDeviceCatalogStructure(body []byte, version GBProtocolVersion, notification bool) error {
	if version != GBVersion30 && version != GBVersion20 {
		return validateCatalogStructure(body, version, notification)
	}

	rules := catalogEnvelopeRules(version, notification)
	for index := range rules {
		if rules[index].name != "DeviceList" {
			continue
		}
		item := &rules[index].children[0]
		if version == GBVersion30 {
			for _, name := range []string{"Owner", "SafetyWay", "CertNum", "Certifiable", "ErrCode", "EndTime"} {
				item.children = append(item.children, notificationElementRule{name: name, maxOccurs: 1})
			}
		}
		for child := range item.children {
			info := &item.children[child]
			if info.name == "Info" && version == GBVersion30 {
				for _, name := range []string{"PositionType", "UseType"} {
					info.children = append(info.children, notificationElementRule{name: name, maxOccurs: 1})
				}
				info.allowKnownAnyOrder = true
			}
		}
	}
	root := "Response"
	if notification {
		root = "Notify"
	}
	if version == GBVersion30 {
		rules = append(rules, notificationElementRule{name: "Info", maxOccurs: maxNotificationOccurs, maxRunes: 1024})
	}
	return validateDeviceMANSCDPStructure(body, version, root, "Catalog", rules)
}

func validateDeviceCatalogItemValues(item Channels, version GBProtocolVersion) error {
	return validateCatalogItemValuesWithCompatibility(item, version, version == GBVersion30)
}

// 部分 NVR 使用 ONLINE/OFFLINE 或 OK。只规范化设备上报的已知状态，未知值交给原校验拒绝。
func normalizeDeviceCatalogItems(items []Channels, version GBProtocolVersion) {
	if version != GBVersion20 && version != GBVersion30 {
		return
	}
	for i := range items {
		item := &items[i]
		switch strings.ToUpper(strings.TrimSpace(item.Status)) {
		case "ON", "ONLINE", "OK":
			item.Status = "ON"
		case "OFF", "OFFLINE":
			item.Status = "OFF"
		}
		if item.Parental == 65535 && strings.EqualFold(strings.TrimSpace(item.Manufacturer), "Hikvision") {
			item.Parental = 1
		}
	}
}

// 大华等摄像机的 Info 只报告云台、下载和码流能力。点位字段必须同时缺省，
// 显式空值、部分点位数据和其他 2022 扩展仍走完整校验。只检查副本，不补造点位。
func deviceCatalogCapabilityOnly(info CatalogItemInfo) bool {
	if info.hasGrassrootsCode || (info.PTZTypeList == "" && info.DownloadSpeed == "" &&
		info.StreamNumberList == "" && strings.TrimSpace(info.Resolution) == "") {
		return false
	}
	info.StreamNumberList = ""
	return !hasCatalog30Info(info)
}

func validateDeviceInfoStructure(body []byte, version GBProtocolVersion) error {
	if version != GBVersion30 && version != GBVersion20 {
		return validateDeviceInfoResponseStructure(body, version)
	}
	rules := append([]notificationElementRule(nil), deviceInfo2014Rules...)
	if version == GBVersion30 {
		rules = append([]notificationElementRule(nil), deviceInfo2022Rules...)
		for _, name := range []string{"DeviceType", "MaxCamera", "MaxAlarm"} {
			rules = append(rules, notificationElementRule{name: name, maxOccurs: 1})
		}
	}
	for _, name := range []string{"Port", "LoginName", "Password"} {
		rules = append(rules, notificationElementRule{name: name, maxOccurs: 1})
	}
	return validateDeviceMANSCDPStructure(body, version, "Response", "DeviceInfo", rules)
}

// 部分设备在查询应答中回显登录信息或整组旧版注册参数。结构和目标校验通过后，
// 在生成查询结果、缓存和订阅通知前删除这些节点，保留原有字段及显式零值。
func filterDeviceReply(body []byte, cmd string) ([]byte, error) {
	if cmd == "DeviceInfo" && !bytes.Contains(body, []byte("<Port")) &&
		!bytes.Contains(body, []byte("<LoginName")) && !bytes.Contains(body, []byte("<Password")) {
		return body, nil
	}
	decoder := sip.NewGBXMLDecoder(body)
	var buffer bytes.Buffer
	encoder := xml.NewEncoder(&buffer)
	depth := 0
	inBasic := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch element := token.(type) {
		case xml.ProcInst, xml.Comment:
			// 解码后为 UTF-8，不复用原始字符集声明。
			continue
		case xml.StartElement:
			name := element.Name.Local
			if cmd == "DeviceInfo" && depth == 1 {
				switch name {
				case "Port":
					var port int
					if err := decoder.DecodeElement(&port, &element); err != nil || port < 1 || port > 65535 {
						return nil, fmt.Errorf("invalid DeviceInfo Port")
					}
					continue
				case "LoginName", "Password":
					if err := decoder.Skip(); err != nil {
						return nil, err
					}
					continue
				}
			}
			if depth == 1 {
				inBasic = cmd == CMDTypeConfigDownload && name == "BasicParam"
			}
			if inBasic && depth == 2 {
				if _, supported := basicParamResponseFieldOrder(GBVersion20, name); !supported {
					if err := decoder.Skip(); err != nil {
						return nil, err
					}
					continue
				}
			}
			depth++
		case xml.EndElement:
			depth--
		}
		if err := encoder.EncodeToken(token); err != nil {
			return nil, err
		}
	}
	if err := encoder.Flush(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func deviceConfigResponseBody(body []byte, msg *ConfigDownloadResponse, version GBProtocolVersion) ([]byte, error) {
	param := msg.BasicParam
	if (version != GBVersion20 && version != GBVersion30) || param == nil || !param.present.DeviceID {
		return body, nil
	}
	// 仅兼容完整的旧版注册组，绝不使用设备回显的服务器地址或密码更新本地注册配置。
	if strings.TrimSpace(param.DeviceID) != msg.DeviceID || !isGBDeviceIdentifier(strings.TrimSpace(param.SIPServerID)) ||
		net.ParseIP(strings.TrimSpace(param.SIPServerIP)) == nil || param.SIPServerPort < 1 || param.SIPServerPort > 65535 ||
		strings.TrimSpace(param.DomainName) == "" {
		return nil, fmt.Errorf("invalid ConfigDownload BasicParam registration fields")
	}
	filtered, err := filterDeviceReply(body, CMDTypeConfigDownload)
	var sanitized ConfigDownloadResponse
	if err != nil || sip.XMLDecode(filtered, &sanitized) != nil || sanitized.BasicParam == nil {
		return nil, fmt.Errorf("invalid ConfigDownload BasicParam response")
	}
	msg.BasicParam = sanitized.BasicParam
	return filtered, nil
}

// 部分宇视固件使用与 ConfigType 不同的列表节点名。仅对单项在途查询，
// 在外层只有一个未知节点、Item 结构能明确对应请求时更名，再走正常校验。
func (g *GB28181API) normalizeDeviceConfigList(deviceID string, version GBProtocolVersion, sn int, body []byte) []byte {
	value, ok := g.pendingDeviceQuery.Load(buildPendingQueryKey(deviceID, CMDTypeConfigDownload, sn))
	pending, valid := value.(*pendingQueryWait)
	if !ok || !valid || pending == nil {
		return nil
	}
	pending.mu.Lock()
	var expected string
	if len(pending.requestedConfig) == 1 {
		for name := range pending.requestedConfig {
			expected = name
		}
	}
	pending.mu.Unlock()
	if !configTypeSupported(version, expected) {
		return nil
	}
	var fields []string
	var section notificationElementRule
	switch expected {
	case "VideoParamAttribute":
		fields = []string{"StreamNumber", "VideoFormat", "Resolution", "FrameRate", "BitRateType"}
		section.attributes = []notificationAttributeRule{{name: "Num", minOccurs: 1, maxOccurs: 1}}
	case "OSDConfig":
		fields = []string{"Text", "X", "Y"}
		for _, name := range []string{"Length", "Width", "TimeX", "TimeY", "TimeEnable", "TimeType", "TextEnable", "SumNum"} {
			section.children = append(section.children, notificationElementRule{name: name, maxOccurs: 1})
		}
	default:
		return nil
	}
	var reply struct {
		XMLName  xml.Name `xml:"Response"`
		CmdType  string
		SN       int
		DeviceID string
		Result   string
		Sections []struct {
			XMLName xml.Name
			Num     *int   `xml:"Num,attr,omitempty"`
			Inner   string `xml:",innerxml"`
		} `xml:",any"`
	}
	if sip.XMLDecode(body, &reply) != nil || len(reply.Sections) != 1 || !strings.EqualFold(strings.TrimSpace(reply.Result), "OK") {
		return nil
	}
	name := reply.Sections[0].XMLName.Local
	if _, known := configDownloadResponseSingletons[name]; known || name == "Info" || name == "ExtraInfo" || name == "ExtralInfo" || isAppendixA4Type(name) {
		return nil
	}
	item := notificationElementRule{name: "Item", minOccurs: 1, maxOccurs: maxNotificationOccurs}
	for _, field := range fields {
		item.children = append(item.children, notificationElementRule{name: field, minOccurs: 1, maxOccurs: 1})
	}
	section.name, section.minOccurs, section.maxOccurs = name, 1, 1
	section.children = append(section.children, item)
	rules := append(genericQueryResponseRules(), notificationElementRule{name: "Result", minOccurs: 1, maxOccurs: 1}, section)
	if validateDeviceMANSCDPStructure(body, version, "Response", CMDTypeConfigDownload, rules) != nil {
		return nil
	}
	reply.Sections[0].XMLName.Local = expected
	normalized, err := xml.Marshal(reply)
	if err != nil {
		return nil
	}
	return normalized
}

func validateDeviceVersionedInfo(version GBProtocolVersion, cmd string, info []versionedInfoXML, extra []string) error {
	if version != GBVersion30 {
		return validateVersionedInfo(version, cmd, info, extra)
	}
	for _, value := range info {
		if len(value.Children) == 0 {
			if err := validateVersionedInfo(GBVersion20, cmd, []versionedInfoXML{value}, nil); err != nil {
				return err
			}
		} else if err := validateVersionedInfo(version, cmd, []versionedInfoXML{value}, nil); err != nil {
			return err
		}
	}
	return validateVersionedInfo(version, cmd, nil, extra)
}

func validateResponseInfo(version GBProtocolVersion, cmd string, info []versionedInfoXML, extra []string, compatible bool) error {
	if compatible {
		return validateDeviceVersionedInfo(version, cmd, info, extra)
	}
	return validateVersionedInfo(version, cmd, info, extra)
}

func deviceStatusReceiveRules(version GBProtocolVersion, compatible bool) []notificationElementRule {
	rules := deviceStatusResponseRules(version)
	if !compatible {
		return rules
	}
	for i := range rules {
		if rules[i].name == "Alarmstatus" {
			// Num/num 在各版示例和厂商固件中混用；业务层仍拒绝同时出现及数量不符。
			rules[i].attributes = []notificationAttributeRule{{name: "Num", maxOccurs: 1}, {name: "num", maxOccurs: 1}}
		}
	}
	return rules
}

func deviceRecordInfoRules(version GBProtocolVersion) []notificationElementRule {
	rules := recordInfoResponseRules(version)
	if version == GBVersion30 {
		rules = append(rules, notificationElementRule{name: "Info", maxOccurs: maxNotificationOccurs, maxRunes: 1024})
	}
	return rules
}

func validateDeviceBasicParamResponse(param *BasicParam, version GBProtocolVersion) error {
	if param == nil || version != GBVersion30 {
		return validateBasicParamResponse(param, version)
	}
	if param.present.PositionCapability && (param.PositionCapability < 0 || param.PositionCapability > 2) {
		return fmt.Errorf("ConfigDownload BasicParam PositionCapability must be 0, 1 or 2")
	}
	if param.present.Longitude && (math.IsNaN(param.Longitude) || math.IsInf(param.Longitude, 0) || param.Longitude < -180 || param.Longitude > 180) ||
		param.present.Latitude && (math.IsNaN(param.Latitude) || math.IsInf(param.Latitude, 0) || param.Latitude < -90 || param.Latitude > 90) {
		return fmt.Errorf("ConfigDownload BasicParam positioning coordinates are invalid")
	}
	// 只放行旧版定位字段；注册身份、口令等其他版本字段继续由标准规则拒绝。
	value := *param
	value.present.PositionCapability, value.present.Longitude, value.present.Latitude = false, false, false
	return validateBasicParamResponse(&value, version)
}
