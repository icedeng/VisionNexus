package ipc

import "testing"

func TestDeviceAndProfileNames(t *testing.T) {
	device := Device{ID: "id", DeviceID: "external", Ext: DeviceExt{Name: "上报名"}, Name: "自定义"}
	for _, want := range []string{"自定义", "上报名", "external", "id"} {
		if got := device.GetName(); got != want {
			t.Fatalf("设备名称 %q，期望 %q", got, want)
		}
		switch want {
		case "自定义":
			device.Name = ""
		case "上报名":
			device.Ext.Name = ""
		case "external":
			device.DeviceID = ""
		}
	}
	for _, sample := range []struct {
		channel                 *Channel
		deviceOnline, reachable bool
		name, profile           string
	}{
		{&Channel{Name: "通道1", IsOnline: true}, true, true, "通道1", "通道1-一楼NVR"},
		{&Channel{ChannelID: "second", IsOnline: true}, false, false, "second", "second-一楼NVR (离线)"},
		{&Channel{ID: "third"}, true, false, "third", "third-一楼NVR (离线)"},
		{&Channel{ID: "sp1", Type: TypeRTSP, Name: "拉流1"}, false, false, "拉流1", "拉流1-一楼NVR"},
		{nil, true, false, "", "-一楼NVR (离线)"},
	} {
		if ProfileDisplayName(sample.channel, "一楼NVR") != sample.name+"-一楼NVR" || ChannelReachable(sample.channel, sample.deviceOnline) != sample.reachable || ONVIFProfileName(sample.channel, "一楼NVR", sample.deviceOnline) != sample.profile {
			t.Errorf("展示不符 %+v", sample)
		}
	}
}
