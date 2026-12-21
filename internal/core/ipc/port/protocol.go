// Package port 保留早期不绑定领域模型的协议接口，运行中的驱动使用 ipc.Protocoler。
package port

import "context"

type Device any
type Channel any
type Protocol interface {
	ValidateDevice(context.Context, Device) error
	InitDevice(context.Context, Device) error
	QueryCatalog(context.Context, Device) error
	StartPlay(context.Context, Device, Channel) (*PlayResponse, error)
	StopPlay(context.Context, Device, Channel) error
}
type PlayResponse struct{ SSRC, Stream, RTSP string }
