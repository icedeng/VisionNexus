//go:build windows

package upgrader

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const AgentPipe = `\\.\pipe\VisionNexus.Upgrade`

func DialAgent(ctx context.Context, socket string) (net.Conn, error) {
	if socket != AgentPipe {
		return nil, errors.New("仅允许本机升级管道")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return winio.DialPipeContext(ctx, socket)
}
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
func unlock(f *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
	_ = f.Close()
}
func freeBytes(dir string) (int64, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var n uint64
	err = windows.GetDiskFreeSpaceEx(p, &n, nil, nil)
	return int64(n), err
}

// Windows 的目录句柄不支持 FlushFileBuffers，具体文件写入已先调用 Sync。
func syncDirectory(string) error { return nil }
func currentNative(root string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "current.version"))
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "releases", strings.TrimSpace(string(b))), nil
}
func pointNative(root, dir string) error {
	return atomicWrite(filepath.Join(root, "current.version"), []byte(filepath.Base(dir)+"\n"))
}
func (a *Agent) nativeService(ctx context.Context, action string) error {
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(a.Deployment.Service)
	if err != nil {
		return err
	}
	defer service.Close()
	config, err := service.Config()
	if err != nil {
		return err
	}
	expected := filepath.Join(a.Root, "visionnexus-upgrader.exe")
	parts, err := windows.DecomposeCommandLine(config.BinaryPathName)
	if err != nil || len(parts) != 4 || !strings.EqualFold(parts[0], expected) || parts[1] != "-app-service" || parts[2] != "-root" || !strings.EqualFold(parts[3], a.Root) {
		return errors.New("服务未使用已登记的本机应用包装程序")
	}
	status, err := service.Query()
	if err != nil {
		return err
	}
	want := svc.Running
	switch action {
	case "check":
		if status.State != svc.Running {
			return errors.New("应用服务未运行")
		}
		return nil
	case "stop":
		want = svc.Stopped
		if status.State == svc.Running {
			_, err = service.Control(svc.Stop)
		}
	case "start":
		if status.State == svc.Stopped {
			err = service.Start()
		}
	}
	if err != nil {
		return err
	}
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	for status.State != want {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("应用未正常启停，请检查文件占用")
		case <-time.After(300 * time.Millisecond):
		}
		status, err = service.Query()
		if err != nil {
			return err
		}
	}
	if want == svc.Stopped {
		dir, err := currentNative(a.Root)
		if err != nil {
			return err
		}
		name, err := windows.UTF16PtrFromString(filepath.Join(dir, "visionnexus.exe"))
		if err != nil {
			return err
		}
		handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			return errors.New("旧版本文件仍被占用")
		}
		_ = windows.CloseHandle(handle)
	}
	return nil
}
