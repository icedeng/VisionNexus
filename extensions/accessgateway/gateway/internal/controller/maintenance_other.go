//go:build !linux

package controller

import "net"

func rootPeer(*net.UnixConn) bool { return false }
