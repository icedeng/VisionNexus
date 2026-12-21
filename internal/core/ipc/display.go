package ipc

import "cmp"

// 展示名称只使用非空字段，不对用户输入做裁剪。
func ChannelDisplayName(ch *Channel) string {
	if ch == nil {
		return ""
	}
	return cmp.Or(ch.Name, ch.ChannelID, ch.ID)
}

func ProfileDisplayName(ch *Channel, deviceName string) string {
	return profileLabel(ch, deviceName, "")
}

func profileLabel(ch *Channel, deviceName, suffix string) string {
	return ChannelDisplayName(ch) + "-" + deviceName + suffix
}

func ChannelReachable(ch *Channel, deviceOnline bool) bool {
	return deviceOnline && ch != nil && ch.IsOnline
}

func ONVIFProfileName(ch *Channel, deviceName string, deviceOnline bool) string {
	if ChannelReachable(ch, deviceOnline) || (ch != nil && ch.IsRTSP()) {
		return ProfileDisplayName(ch, deviceName)
	}
	return profileLabel(ch, deviceName, " (离线)")
}
