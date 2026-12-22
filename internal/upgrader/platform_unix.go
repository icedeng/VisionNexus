//go:build unix

package upgrader

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func DialAgent(ctx context.Context, socket string) (net.Conn, error) {
	return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", socket)
}

func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
func unlock(f *os.File)         { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }
func freeBytes(dir string) (int64, error) {
	var stat syscall.Statfs_t
	err := syscall.Statfs(dir, &stat)
	return int64(stat.Bavail) * int64(stat.Bsize), err
}
func syncDirectory(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func currentNative(root string) (string, error) {
	link, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(root, link)
	}
	return filepath.Clean(link), nil
}
func pointNative(root, dir string) error {
	tmp := filepath.Join(root, ".current-"+newID())
	if err := os.Symlink(dir, tmp); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Rename(tmp, filepath.Join(root, "current")); err != nil {
		return err
	}
	return syncDirectory(root)
}
func (a *Agent) nativeService(ctx context.Context, action string) error {
	name := a.Deployment.Service
	arg := []string{"systemctl", action, name}
	if runtime.GOOS == "darwin" {
		switch action {
		case "stop":
			if _, err := a.run(ctx, nil, nil, "launchctl", "print", "system/"+name); err != nil {
				// 仅当系统域仍可读取且明确无此服务时，才允许继续中断恢复。
				domain, e := a.run(ctx, nil, nil, "launchctl", "print", "system")
				if e != nil || len(domain) == 0 || strings.Contains(string(domain), name) {
					return errors.New("无法确认 launchd 服务是否已卸载")
				}
				return nil
			}
			arg = []string{"launchctl", "bootout", "system/" + name}
		case "start":
			arg = []string{"launchctl", "bootstrap", "system", "/Library/LaunchDaemons/" + name + ".plist"}
		case "check":
			arg = []string{"launchctl", "print", "system/" + name}
		}
	} else if action == "check" {
		arg = []string{"systemctl", "show", "--property=ExecStart", "--property=ActiveState", name}
	}
	data, err := a.run(ctx, nil, nil, arg...)
	if err != nil {
		return errors.New("无法查询或切换已登记的应用服务")
	}
	if action == "check" {
		s := string(data)
		if !strings.Contains(s, filepath.Join(a.Root, "current", "visionnexus")) || !strings.Contains(s, filepath.Join(a.Root, "configs")) || (runtime.GOOS == "linux" && !strings.Contains(s, "ActiveState=active")) || (runtime.GOOS == "darwin" && !strings.Contains(s, "state = running")) {
			return errors.New("服务未运行或启动路径与登记不符")
		}
	}
	return nil
}
