//go:build windows

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Microsoft/go-winio"
	"github.com/icedeng/VisionNexus/internal/upgrader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func listenAgent(string) (net.Listener, error) {
	acl := "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
	if sid := os.Getenv("VISIONNEXUS_APP_SID"); sid != "" {
		parsed, err := windows.StringToSid(sid)
		if err != nil {
			return nil, err
		}
		acl += "(A;;GRGW;;;" + parsed.String() + ")"
	}
	return winio.ListenPipe(upgrader.AgentPipe, &winio.PipeConfig{SecurityDescriptor: acl})
}

type service func(context.Context) error

func (run service) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for {
		select {
		case event := <-requests:
			switch event.Cmd {
			case svc.Interrogate:
				status <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending, WaitHint: 45000}
				status <- current
				cancel()
			}
		case err := <-done:
			if err != nil {
				return false, 1
			}
			return false, 0
		}
	}
}
func runService(fn func(context.Context) error) error {
	serviceMode, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !serviceMode {
		return fn(context.Background())
	}
	return svc.Run("VisionNexusUpgrader", service(fn))
}

// 服务账号、ACL、SCM 启动路径保持不变。应用正常退出后才能移动版本指针。
func runApplication(root string) error {
	return svc.Run("VisionNexus", service(func(ctx context.Context) error {
		exe, err := upgrader.NativeExecutable(root)
		if err != nil {
			return err
		}
		if ok, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("AllocConsole").Call(); ok == 0 && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		child := exec.Command(exe, "-conf", filepath.Join(root, "configs"))
		child.Dir = filepath.Dir(exe)
		child.Env = append(os.Environ(), "VISIONNEXUS_DEPLOYMENT=native", "VISIONNEXUS_UPGRADER_SOCKET="+upgrader.AgentPipe, "VISIONNEXUS_PROBE_TOKEN_FILE="+filepath.Join(root, "upgrader", "socket", "probe.token"), "VISIONNEXUS_UPDATE_KEY="+filepath.Join(root, "upgrader", "release-public.pem"))
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
		if err := child.Start(); err != nil {
			return err
		}
		done := make(chan error, 1)
		go func() { done <- child.Wait() }()
		select {
		case e := <-done:
			return e
		case <-ctx.Done():
		}
		if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(child.Process.Pid)); err != nil {
			return err
		}
		select {
		case e := <-done:
			return e
		case <-time.After(40 * time.Second):
			return errors.New("应用未在时限内正常停止")
		}
	}))
}
