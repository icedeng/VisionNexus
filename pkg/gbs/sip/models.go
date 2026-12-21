package sip

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	DefaultProtocol   = "udp"
	DefaultSipVersion = "SIP/2.0"
	ContentTypeSDP    = ContentType("application/sdp")
	ContentTypeXML    = ContentType("Application/MANSCDP+xml")
)

type Port uint16

func NewPort(number int) *Port        { value := Port(number); return &value }
func (p *Port) Clone() *Port          { return cloneValue(p) }
func (p *Port) Equals(value any) bool { return equalPointer(p, value) }
func (p *Port) String() string {
	if p == nil {
		return ""
	}
	return strconv.FormatUint(uint64(*p), 10)
}

type MaybeString interface {
	fmt.Stringer
	Equals(any) bool
}
type String struct{ Str string }

func (s String) String() string        { return s.Str }
func (s String) Equals(value any) bool { right, ok := value.(String); return ok && s == right }

// 保留公开格式串和换行。设备端校验使用编码后的原始字节。
func queryPattern(command, fields string) string {
	return `<?xml version="1.0" encoding="GB2312"?>` + "\n<Query>\n<CmdType>" + command + "</CmdType>\n" +
		"<SN>%d</SN>\n<DeviceID>%s</DeviceID>\n" + fields + "</Query>\n"
}

var (
	CatalogXML    = queryPattern("Catalog", "")
	DeviceInfoXML = queryPattern("DeviceInfo", "")
	RecordInfoXML = queryPattern("RecordInfo", "<StartTime>%s</StartTime>\n<EndTime>%s</EndTime>\n<Secrecy>0</Secrecy>\n<Type>%s</Type>\n")
)

// GetDeviceInfoXML 获取设备详情指令
func GetDeviceInfoXML(id string) []byte {
	return GetDeviceInfoXMLWithSN(id, RandInt(100000, 999999))
}

// GetDeviceInfoXMLWithSN 使用调用方生成的序列号构造设备信息查询。
func GetDeviceInfoXMLWithSN(id string, sn int) []byte {
	return fmt.Appendf(nil, DeviceInfoXML, sn, id)
}

// GetCatalogXML 获取NVR下设备列表指令
func GetCatalogXML(id string) []byte {
	return fmt.Appendf(nil, CatalogXML, RandInt(100000, 999999), id)
}

// GetRecordInfoXML 获取录像文件列表指令
func GetRecordInfoXML(id string, sceqNo int, start, end int64) []byte {
	return GetRecordInfoXMLWithFilters(id, sceqNo, start, end, RecordInfoQueryFilters{})
}

// RecordInfoQueryFilters 对应各版本文件目录检索的可选字段。
type RecordInfoQueryFilters struct {
	OmitStartTime   bool
	OmitEndTime     bool
	FilePath        string
	Address         string
	Secrecy         *int
	Type            string
	RecorderID      string
	IndistinctQuery *int
	StreamNumber    *int
	AlarmMethod     string
	AlarmType       string
}

// GetRecordInfoXMLWithFilters 获取带版本化过滤条件的录像文件列表指令。
func GetRecordInfoXMLWithFilters(id string, sceqNo int, start, end int64, filters RecordInfoQueryFilters) []byte {
	recordType := strings.ToLower(strings.TrimSpace(filters.Type))
	if recordType == "" {
		recordType = "time"
	}
	var body strings.Builder
	body.WriteString("<?xml version=\"1.0\" encoding=\"GB2312\"?>\n<Query>\n")
	appendFilter := func(name, value string) {
		body.WriteByte('\t')
		body.WriteByte('<')
		body.WriteString(name)
		body.WriteByte('>')
		_ = xml.EscapeText(&body, []byte(value))
		body.WriteString("</")
		body.WriteString(name)
		body.WriteString(">\n")
	}
	appendFilter("CmdType", "RecordInfo")
	appendFilter("SN", fmt.Sprintf("%d", sceqNo))
	appendFilter("DeviceID", id)
	if !filters.OmitStartTime {
		appendFilter("StartTime", FormatGBTime(time.Unix(start, 0), "2006-01-02T15:04:05"))
	}
	if !filters.OmitEndTime {
		appendFilter("EndTime", FormatGBTime(time.Unix(end, 0), "2006-01-02T15:04:05"))
	}
	if filters.FilePath != "" {
		appendFilter("FilePath", filters.FilePath)
	}
	if filters.Address != "" {
		appendFilter("Address", filters.Address)
	}
	secrecy := 0
	if filters.Secrecy != nil {
		secrecy = *filters.Secrecy
	}
	appendFilter("Secrecy", fmt.Sprintf("%d", secrecy))
	appendFilter("Type", recordType)
	if filters.RecorderID != "" {
		appendFilter("RecorderID", filters.RecorderID)
	}
	if filters.IndistinctQuery != nil {
		appendFilter("IndistinctQuery", fmt.Sprintf("%d", *filters.IndistinctQuery))
	}
	if filters.StreamNumber != nil {
		appendFilter("StreamNumber", fmt.Sprintf("%d", *filters.StreamNumber))
	}
	if value := strings.TrimSpace(filters.AlarmMethod); value != "" {
		appendFilter("AlarmMethod", value)
	}
	if value := strings.TrimSpace(filters.AlarmType); value != "" {
		appendFilter("AlarmType", value)
	}
	body.WriteString("</Query>\n")
	return []byte(body.String())
}

// RFC3261BranchMagicCookie RFC3261BranchMagicCookie
const RFC3261BranchMagicCookie = "z9hG4bK"

func GenerateBranch() string { return RFC3261BranchMagicCookie + RandString(32) }
