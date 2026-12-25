package upgrader

import (
	"net"
	"os"
	"os/user"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func gatewayStateOwner(info os.FileInfo, name string) bool {
	v, ok := info.Sys().(*syscall.Stat_t)
	account, e := user.Lookup(name)
	return ok && e == nil && v.Uid != 0 && strconv.Itoa(int(v.Uid)) == account.Uid
}

func gatewayPeer(conn net.Conn, pid int, name string) bool {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	account, e := user.Lookup(name)
	if e != nil || account.Uid == "0" {
		return false
	}
	raw, e := c.SyscallConn()
	if e != nil {
		return false
	}
	allowed := false
	e = raw.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		allowed = err == nil && int(peer.Pid) == pid && strconv.Itoa(int(peer.Uid)) == account.Uid
	})
	return e == nil && allowed
}

func gatewayProtected(info os.FileInfo) bool {
	v, ok := info.Sys().(*syscall.Stat_t)
	return ok && v.Uid == 0 && info.Mode().Perm()&0022 == 0
}
