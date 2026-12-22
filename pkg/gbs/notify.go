package gbs

import (
	"net/url"

	"github.com/icedeng/VisionNexus/pkg/gbs/m"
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
	notifyWithConfig(legacyConfig(), event)
}

func notifyWithConfig(cfg *m.Config, event *Notify) {
	if event == nil || cfg == nil {
		return
	}
	if endpoint, exists := cfg.NotifyMap[event.Method]; exists {
		_ = sip.PostJSONNotification(endpoint, event)
	}
}

func notifyRecordStop(cfg *m.Config, path string, args url.Values) *Notify {
	if cfg == nil {
		return nil
	}
	fields := map[string]any{"url": cfg.Media.HTTP + "/" + path}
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
