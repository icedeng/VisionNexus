package notify

import "sync/atomic"

type deviceCallback = func(string, string, string)

var (
	warning                   atomic.Pointer[func(string)]
	deviceWarning, deviceInfo atomic.Pointer[deviceCallback]
)

func SetWarnFunc(fn func(string))      { warning.Store(&fn) }
func SetIPCWarnFunc(fn deviceCallback) { deviceWarning.Store(&fn) }
func SetIPCInfoFunc(fn deviceCallback) { deviceInfo.Store(&fn) }

func Warn(msg string) {
	if handler := warning.Load(); handler != nil && *handler != nil {
		(*handler)(msg)
	}
}
func send(handler *deviceCallback, msg, id, name string) {
	if handler != nil && *handler != nil {
		(*handler)(msg, id, name)
	}
}
func IPCWarn(msg, deviceID, name string) { send(deviceWarning.Load(), msg, deviceID, name) }
func IPCInfo(msg, deviceID, name string) { send(deviceInfo.Load(), msg, deviceID, name) }
