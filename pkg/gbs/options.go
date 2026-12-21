package gbs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"github.com/ixugo/goddd/pkg/orm"
)

var errOptionsProbeRegistrationChanged = errors.New("device registration changed during options probe")

// OptionsProbeInput OPTIONS 探测参数。
type OptionsProbeInput struct {
	DeviceID string
	Timeout  time.Duration
}

// sipOptionsGeneric 处理入向 OPTIONS 探测，按 RFC 返回 200。
func (g *GB28181API) sipOptionsGeneric(ctx *sip.Context) {
	resp := sip.NewResponseFromRequest("", ctx.Request, 200, "OK", nil)
	resp.AppendHeader(sip.AllowHeader{
		sip.MethodInvite,
		sip.MethodACK,
		sip.MethodCancel,
		sip.MethodOptions,
		sip.MethodBYE,
		sip.MethodMessage,
		sip.MethodRegister,
		sip.MethodSubscribe,
		sip.MethodNotify,
		sip.MethodInfo,
	})
	_ = ctx.Tx.Respond(resp)
}

// ProbeOptions 对设备发起 OPTIONS 探测。
// 探测成功后会刷新设备 Keepalive 时间，避免被离线扫描误判。
func (g *GB28181API) ProbeOptions(ctx context.Context, in *OptionsProbeInput) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if in == nil || in.DeviceID == "" {
		return fmt.Errorf("invalid options probe request")
	}
	ipcDev, ok := g.svr.memoryStorer.Load(in.DeviceID)
	if !ok || ipcDev == nil {
		return ErrDeviceOffline
	}
	state := ipcDev.runtimeSnapshot()
	if !registeredRuntimeActive(state, time.Now()) {
		return ErrDeviceOffline
	}
	binding := inboundRegistrationBinding{
		device:         ipcDev,
		lastRegisterAt: state.LastRegisterAt,
		expires:        state.Expires,
	}
	operation, releaseOperation := g.trackPendingDeviceRequest(ctx, in.DeviceID, in.DeviceID)
	defer releaseOperation()
	requestCtx := operation.Context(ctx)
	tx, err := g.svr.wrapRequestContext(requestCtx, ipcDev, sip.MethodOptions, nil, nil)
	if err != nil {
		return operation.ErrorOr(err)
	}
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	resp, err := sipResponseWithTimeout(requestCtx, tx, timeout)
	if err != nil {
		return operation.ErrorOr(err)
	}
	if resp.StatusCode() != 200 {
		return fmt.Errorf("options failed: %d %s", resp.StatusCode(), resp.Reason())
	}
	var persistErr error
	if !operation.Deliver(func() {
		persistErr = g.persistOptionsProbeActivityForBinding(in.DeviceID, &binding)
	}) {
		return operation.Cause()
	}
	return persistErr
}

func (g *GB28181API) persistOptionsProbeActivity(deviceID string) error {
	return g.persistOptionsProbeActivityForBinding(deviceID, nil)
}

func (g *GB28181API) persistOptionsProbeActivityForBinding(deviceID string, expected *inboundRegistrationBinding) error {
	unlockActivity := g.lockRegisterOperation(deviceID)
	defer unlockActivity()
	if expected != nil && !g.inboundRegistrationBindingMatchesLocked(deviceID, *expected) {
		return errOptionsProbeRegistrationChanged
	}
	observedAt := time.Now()
	if err := g.svr.changeMemory(ipc.WithDeviceStatusReason(g.serviceContext(), "options_probe"), deviceID, func(d *ipc.Device) error {
		d.KeepaliveAt = orm.Time{Time: observedAt}
		d.IsOnline = true
		setPersistedRegistrationClosed(d, false)
		return nil
	}, func(d *Device) {
		d.IsOnline = true
		d.LastKeepaliveAt = observedAt
		d.offlinePersistencePending = false
		d.registrationClosed = false
		clearPendingDeviceStatusLocked(d)
		clearPendingKeepaliveLocked(d)
	}); err != nil {
		return fmt.Errorf("persist options probe activity: %w", err)
	}
	return nil
}

func sipResponseWithTimeout(ctx context.Context, tx *sip.Transaction, timeout time.Duration) (*sip.Response, error) {
	if tx == nil {
		return nil, sip.NewError(nil, "SIP transaction is unavailable")
	}
	defer tx.Close()
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, err := tx.GetResponseContext(waitCtx)
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || response == nil {
		return nil, sip.NewError(nil, "response timeout", "tx key:", tx.Key())
	}
	return response, nil
}

// confirmRestoredUDP 只确认返回路径，不续注册或心跳，也不重发业务指令。
func (s *Server) confirmRestoredUDP(ctx context.Context, target Targeter) error {
	d := requestDevice(target)
	if d == nil || !d.restoredUDP.Load() {
		return nil
	}
	return s.probeRestoredUDP(ctx, d)
}
func requestDevice(target Targeter) *Device {
	var d *Device
	switch t := target.(type) {
	case *Device:
		d = t
	case *Channel:
		if t != nil {
			d = t.device
		}
	}
	return d
}
func (s *Server) probeRestoredUDP(ctx context.Context, d *Device) error {
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.restoreProbe.LockContext(wait); err != nil {
		return err
	}
	defer d.restoreProbe.Unlock()
	if !d.restoredUDP.Load() {
		return nil
	}
	state := d.runtimeSnapshot()
	if !registeredRuntimeActive(state, time.Now()) {
		return ErrDeviceOffline
	}
	tx, err := s.wrapRequestContext(wait, d, sip.MethodOptions, nil, nil)
	if err != nil {
		return fmt.Errorf("UDP 地址探测失败: %w", err)
	}
	defer tx.Close()
	resp, err := tx.GetResponseContext(wait)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// 新心跳或 REGISTER 已经更新路径，业务发送时会重新取快照。
	if !d.restoredUDP.Load() {
		return nil
	}
	// 405/501 等最终应答也能证明设备可达，不能据此判定业务能力。
	if err != nil || resp == nil || resp.Source() == nil || state.Source == nil || resp.Source().String() != state.Source.String() {
		return fmt.Errorf("UDP 地址尚未确认，请在设备下一次心跳或注册后重试")
	}
	d.restoredUDP.Store(false)
	return nil
}
