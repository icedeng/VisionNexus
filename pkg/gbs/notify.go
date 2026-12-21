package gbs

import (
	"net/url"
	"time"

	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

const (
	NotifyMethodAlarm          = "events.alarm"
	NotifyMethodRecordStop     = "records.stop"
	NotifyMethodChannelsActive = "channels.active"
	NotifyMethodDevicesActive  = "devices.active"
	// 外部订阅使用历史拼写。
	NotifyMethodDevicesRegister = "devices.regiester"
)

type Notify struct {
	Method string `json:"method"`
	Data   any    `json:"data"`
}

// 兼容通知不参与报警入库结果判定，不重试，避免重复投递。
func notify(event *Notify) {
	if event == nil || config == nil {
		return
	}
	if endpoint, exists := config.NotifyMap[event.Method]; exists {
		_ = sip.PostJSONNotification(endpoint, event)
	}
}

func activityEvent(method, key, id string, status any) *Notify {
	fields := map[string]any{key: id, "time": time.Now().Unix(), "status": status}
	return &Notify{Method: method, Data: fields}
}
func notifyDevicesAcitve(id, status string) *Notify {
	return activityEvent(NotifyMethodDevicesActive, "deviceid", id, status)
}
func notifyChannelsActive(ch Channels) *Notify {
	return activityEvent(NotifyMethodChannelsActive, "channelid", ch.ChannelID, ch.Status)
}
func notifyDevicesRegister(device Devices) *Notify {
	device.Sys = *config.GB28181
	return &Notify{Data: device, Method: NotifyMethodDevicesRegister}
}
func notifyRecordStop(path string, args url.Values) *Notify {
	fields := map[string]any{"url": config.Media.HTTP + "/" + path}
	for key := range args {
		fields[key] = args.Get(key)
	}
	return &Notify{Data: fields, Method: NotifyMethodRecordStop}
}

func notifyAlarm(event *AlarmEvent) *Notify {
	// 统一报警通知事件，便于外部系统订阅。
	return &Notify{
		Method: NotifyMethodAlarm,
		Data:   event,
	}
}
