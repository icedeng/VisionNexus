package onvifadapter

import (
	"context"
	"strings"
)

type DiscoverResponse struct {
	Addr string `json:"addr"`
}

func toDiscoverResponse(addr string) DiscoverResponse {
	if !strings.ContainsRune(addr, ':') {
		addr += ":80"
	}
	return DiscoverResponse{Addr: addr}
}

type cameraInfo struct{ Manufacturer, Model, FirmwareVersion string }
type profile struct{ Token, Name string }
type motion struct{ pan, tilt, zoom float64 }

// camera 仅描述平台实际调用的操作，设备状态及持久化由 Adapter 负责。
type camera interface {
	information(context.Context) (cameraInfo, error)
	profiles(context.Context) ([]profile, error)
	stream(context.Context, string) (string, error)
	preset(context.Context, string, string, int) error
	move(context.Context, string, motion) error
	stop(context.Context, string) error
	focus(context.Context, string, float64) error
	iris(context.Context, string, float64) error
}
