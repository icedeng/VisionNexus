package ipc

import (
	"encoding/json"
	"strings"
)

// 仅在请求省略模式时使用默认值，显式传入的 UDP（0）必须保留。
func (in *AddDeviceInput) UnmarshalJSON(data []byte) error {
	type input AddDeviceInput
	fields := struct {
		*input
		Mode *int `json:"stream_mode"`
	}{input: (*input)(in)}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	in.StreamMode = DefaultGBStreamMode
	if fields.Mode != nil {
		in.StreamMode = *fields.Mode
	} else if strings.EqualFold(in.Type, TypeOnvif) {
		in.StreamMode = 1 // 保持 ONVIF 原有的缺省值
	}
	return nil
}

// 保留请求中出现的字段，等持久层锁定当前记录后再合并，避免全量回写覆盖其他配置。
func (in *EditChannelInput) UnmarshalJSON(data []byte) error {
	type input EditChannelInput
	if err := json.Unmarshal(data, (*input)(in)); err != nil {
		return err
	}
	in.patch = append([]byte(nil), data...)
	return nil
}
func (in *EditChannelInput) merge(ch *Channel) error {
	type input EditChannelInput
	v := input{DeviceID: ch.DeviceID, Name: ch.Name, PTZType: ch.PTZType, IsOnline: ch.IsOnline, Ext: ch.Ext, App: ch.App, Stream: ch.Stream, Config: ch.Config}
	if err := json.Unmarshal(in.patch, &v); err != nil {
		return err
	}
	// 旧客户端可能在普通编辑请求中带回升级前的录像模式。
	if v.Ext.RecordMode == "ai" {
		v.Ext.RecordMode = normalizeRecordMode(v.Ext.RecordMode)
	}
	ch.DeviceID, ch.Name, ch.PTZType, ch.IsOnline, ch.Ext = v.DeviceID, v.Name, v.PTZType, v.IsOnline, v.Ext
	ch.App, ch.Stream, ch.Config = v.App, v.Stream, v.Config
	return nil
}
func (in *EditDeviceInput) UnmarshalJSON(data []byte) error {
	type input EditDeviceInput
	if err := json.Unmarshal(data, (*input)(in)); err != nil {
		return err
	}
	in.patch = append([]byte(nil), data...)
	return nil
}
func (in *EditDeviceInput) merged(d *Device) (*EditDeviceInput, error) {
	if in.patch == nil {
		return in, nil
	}
	type input EditDeviceInput
	v := input{DeviceID: d.DeviceID, Name: d.Name, StreamMode: int(d.StreamMode), IP: d.IP, Port: d.Port, Username: d.Username}
	if err := json.Unmarshal(in.patch, &v); err != nil {
		return nil, err
	}
	return (*EditDeviceInput)(&v), nil
}
