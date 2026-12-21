// Package bz 定义设备和通道在数据库与媒体回调中共用的协议标识。
package bz

const (
	TypeGB28181 = "GB28181"
	TypeOnvif   = "ONVIF"
	TypeRTMP    = "RTMP"
	TypeRTSP    = "RTSP"

	IDPrefixGB           = "gb"
	IDPrefixGBChannel    = "ch"
	IDPrefixOnvif        = "on"
	IDPrefixOnvifChannel = "pr"
	// 推拉流的父设备和通道共用各自的前缀。
	IDPrefixRTMP = "mp"
	IDPrefixRTSP = "sp"
)

// ProtocolForID 按原始 ID 的前两个字节识别协议。旧 ID 不要求分隔符或后缀。
func ProtocolForID(id string) string {
	if len(id) < 2 {
		return ""
	}
	switch id[:2] {
	case IDPrefixGB, IDPrefixGBChannel:
		return TypeGB28181
	case IDPrefixOnvif, IDPrefixOnvifChannel:
		return TypeOnvif
	case IDPrefixRTMP:
		return TypeRTMP
	case IDPrefixRTSP:
		return TypeRTSP
	}
	return ""
}

func IsStreamType(protocol string) bool {
	return protocol == TypeRTMP || protocol == TypeRTSP
}

func IsStreamID(id string) bool {
	return IsStreamType(ProtocolForID(id))
}

func IsGB28181(id string) bool { return ProtocolForID(id) == TypeGB28181 }
func IsOnvif(id string) bool   { return ProtocolForID(id) == TypeOnvif }
func IsRTMP(id string) bool    { return ProtocolForID(id) == TypeRTMP }
func IsRTSP(id string) bool    { return ProtocolForID(id) == TypeRTSP }
