package controller

import (
	"golang.org/x/sys/unix"
	"net"
)

func rootPeer(c *net.UnixConn) bool {
	raw, e := c.SyscallConn()
	if e != nil {
		return false
	}
	allowed := false
	e = raw.Control(func(fd uintptr) {
		peer, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		allowed = err == nil && peer.Uid == 0
	})
	return e == nil && allowed
}
