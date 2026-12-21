package onvifadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/pkg/conc"
	"github.com/ixugo/goddd/pkg/orm"
)

var _ ipc.Protocoler = (*Adapter)(nil)

// Adapter ONVIF 协议适配器
//
// 设计说明:
// - 适配器实现 ipc.Protocol 接口（Port 在 ipc 包内）
// - 适配器直接依赖领域模型 (ipc.Device, ipc.Channel)
// - 适配器依赖 ipc.Adapter 来访问存储和通用功能
// - 这符合清晰架构: 外层（适配器）依赖内层（领域）
type Adapter struct {
	devices conc.Map[string, *Device] // ONVIF 设备连接缓存
	adapter ipc.Adapter               // 通用适配器，提供 SaveChannels 等方法
	client  *http.Client
	sms     sms.Core
	cancel  context.CancelFunc
	// 固定分片锁保护每设备的连接、心跳、目录、编辑和删除，避免锁表随设备增删无限增长。
	deviceLocks [64]sync.Mutex
	connectFn   func(context.Context, deviceConfig) (camera, error)
}
type Device struct {
	Device          camera
	KeepaliveAt     orm.Time // 最近一次成功探测，所有字段均由设备操作锁保护
	IsOnline        bool     // 已成功落库的在线状态
	config          deviceConfig
	statusSynced    bool
	syncedKeepalive orm.Time
	profilesPending bool
	profileIDs      []string
	profiles        []Profile
}

// DeleteDevice implements ipc.Protocoler.
func (a *Adapter) DeleteDevice(ctx context.Context, device *ipc.Device) error {
	a.devices.Delete(device.ID)
	return nil
}

// NewAdapter 保留旧构造入口；宿主应使用 NewAdapterContext 绑定服务生命周期。
func NewAdapter(adapter ipc.Adapter, smsCore sms.Core) *Adapter {
	return NewAdapterContext(context.Background(), adapter, smsCore)
}

func NewAdapterContext(ctx context.Context, adapter ipc.Adapter, smsCore sms.Core) *Adapter {
	ctx, cancel := context.WithCancel(ctx)
	cli := *http.DefaultClient
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cli.Timeout = 3 * time.Second
	transport := cli.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	cli.Transport = lifecycleTransport{ctx: ctx, base: transport}
	a := &Adapter{adapter: adapter, client: &cli, sms: smsCore, cancel: cancel}
	a.startHealthCheck(ctx)
	return a
}

func (a *Adapter) Close() {
	if a.cancel != nil {
		a.cancel()
	}
}

// ValidateDevice 实现 ipc.Protocol 接口 - ONVIF 设备验证
func (a *Adapter) ValidateDevice(ctx context.Context, dev *ipc.Device) error {
	cfg := configFor(dev)
	conn, err := a.connect(ctx, cfg)
	if err != nil {
		return fmt.Errorf("IP 或 PORT 错误: %w", err)
	}
	info, err := conn.information(ctx)
	if err != nil {
		return fmt.Errorf("账号或密码错误: %w", err)
	}
	dev.Address, dev.IsOnline, dev.Transport = cfg.address, true, "tcp"
	dev.Ext.Model, dev.Ext.Manufacturer, dev.Ext.Firmware = info.Model, info.Manufacturer, info.FirmwareVersion
	return nil
}

// InitDevice 实现 ipc.Protocol 接口 - 初始化 ONVIF 设备
// ONVIF 设备初始化时，自动查询 Profiles 并创建为通道
func (a *Adapter) InitDevice(ctx context.Context, dev *ipc.Device) error {
	unlock := a.lockDevice(dev.ID)
	defer unlock()
	return a.initDeviceLocked(ctx, dev.ID, false)
}

// InitEditedDevice 在 Core 已持有编辑锁时调用，避免重复加锁。
func (a *Adapter) InitEditedDevice(ctx context.Context, dev *ipc.Device) error {
	return a.initDeviceLocked(ctx, dev.ID, false)
}

// QueryCatalog 始终读取已提交的设备配置，旧请求不能恢复已删除的设备或旧凭据。
func (a *Adapter) QueryCatalog(ctx context.Context, dev *ipc.Device) error {
	unlock := a.lockDevice(dev.ID)
	defer unlock()
	return a.initDeviceLocked(ctx, dev.ID, true)
}

// StartPlay 实现 ipc.Protocol 接口 - ONVIF 播放
func (a *Adapter) StartPlay(ctx context.Context, dev *ipc.Device, ch *ipc.Channel) (*ipc.PlayResponse, error) {
	unlock := a.lockDevice(dev.ID)
	defer unlock()
	uri, err := a.streamURILocked(ctx, dev.ID, ch.ChannelID)
	if err != nil {
		return nil, err
	}
	return &ipc.PlayResponse{RTSP: uri}, nil
}
func (*Adapter) StopPlay(context.Context, *ipc.Device, *ipc.Channel) error { return nil }

func (a *Adapter) queryAndSaveProfiles(ctx context.Context, device *ipc.Device, onvifDev *Device) error {
	list, err := onvifDev.Device.profiles(ctx)
	if err != nil {
		return fmt.Errorf("账号或密码错误: %w", err)
	}
	if len(list) == 0 {
		return fmt.Errorf("没有找到 ONVIF 通道")
	}
	channels := make([]*ipc.Channel, len(list))
	for i, item := range list {
		channels[i] = &ipc.Channel{DID: device.ID, DeviceID: device.ID, Type: ipc.TypeOnvif, Name: item.Name, ChannelID: item.Token, IsOnline: true}
	}

	// 使用请求上下文保存目录，失败由后续心跳重试。
	if err := a.adapter.SaveChannelSnapshot(ctx, device.ID, channels); err != nil {
		return fmt.Errorf("保存 ONVIF 通道失败: %w", err)
	}

	onvifDev.profiles = list
	onvifDev.profileIDs = make([]string, 0, len(channels))
	for _, channel := range channels {
		onvifDev.profileIDs = append(onvifDev.profileIDs, channel.ChannelID)
	}
	onvifDev.profilesPending = false
	onvifDev.statusSynced = false

	slog.InfoContext(ctx, "ONVIF Profiles 同步完成",
		"device_id", device.ID,
		"profile_count", len(channels))

	return nil
}

// 调用方持有设备锁，保证读取地址和凭据时使用同一份运行配置。
func (a *Adapter) streamURILocked(ctx context.Context, deviceID, id string) (string, error) {
	runtime, ok := a.devices.Load(deviceID)
	if !ok || runtime.Device == nil {
		return "", fmt.Errorf("ONVIF 设备未初始化")
	}
	uri, err := runtime.Device.stream(ctx, id)
	if err != nil {
		return "", err
	}
	return buildPlayURL(uri, runtime.config.username, runtime.config.password), nil
}
func buildPlayURL(raw, username, password string) string {
	if username == "" || password == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "rtsp" && u.Scheme != "rtsps") || u.Host == "" {
		return ""
	}
	u.User = url.UserPassword(username, password)
	return u.String()
}

func (a *Adapter) PTZControl(ctx context.Context, dev *ipc.Device, ch *ipc.Channel, in *ipc.PTZControlInput) error {
	unlock := a.lockDevice(dev.ID)
	defer unlock()
	onvifDev, ok := a.devices.Load(dev.ID)
	if !ok || onvifDev.Device == nil {
		return fmt.Errorf("ONVIF 设备未初始化")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if in.Speed == 0 {
		in.Speed = 40
	}
	if in.Timeout <= 0 {
		in.Timeout = 6
	}
	conn, id := onvifDev.Device, ch.ChannelID
	speed := float64(in.Speed) / 255
	var preset string
	switch action {
	case "preset_set", "set_preset":
		preset = "set"
	case "preset_call", "goto_preset":
		preset = "goto"
	case "preset_delete", "del_preset", "remove_preset":
		preset = "remove"
	case "focus_add", "focus_near", "focus_plus":
		return conn.focus(ctx, id, speed)
	case "focus_sub", "focus_far", "focus_minus":
		return conn.focus(ctx, id, -speed)
	case "iris_add", "iris_open", "aperture_add":
		return conn.iris(ctx, id, speed)
	case "iris_sub", "iris_close", "aperture_sub":
		return conn.iris(ctx, id, -speed)
	case "stop":
		return conn.stop(ctx, id)
	default:
		direction, ok := directions[action]
		if !ok {
			return fmt.Errorf("unsupported ptz action: %s", action)
		}
		return conn.move(ctx, id, motion{pan: direction.pan * speed, tilt: direction.tilt * speed, zoom: direction.zoom * speed})
	}
	if in.Preset < 1 || in.Preset > 255 {
		return fmt.Errorf("preset must be in [1,255]")
	}
	return conn.preset(ctx, id, preset, in.Preset)
}

var directions = map[string]motion{
	"left": {pan: -1}, "right": {pan: 1}, "up": {tilt: 1}, "down": {tilt: -1},
	"left_up": {pan: -1, tilt: 1}, "left_down": {pan: -1, tilt: -1}, "right_up": {pan: 1, tilt: 1}, "right_down": {pan: 1, tilt: -1},
	"zoom_in": {zoom: 1}, "zoom_out": {zoom: -1},
}

func (a *Adapter) knownAddress(address string) bool {
	found := false
	a.devices.Range(func(id string, device *Device) bool {
		unlock := a.lockDevice(id)
		found = device.config.address == address
		unlock()
		return !found
	})
	return found
}
func (a *Adapter) Discover(ctx context.Context, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	addresses, err := discoverAddresses(ctx)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(3 * time.Second):
			return nil
		case addr, ok := <-addresses:
			if !ok {
				return nil
			}
			if !a.knownAddress(addr) {
				data, _ := json.Marshal(toDiscoverResponse(addr))
				_, _ = w.Write(data)
			}
		}
	}
}
