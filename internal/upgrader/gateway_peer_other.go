//go:build !linux

package upgrader

import (
	"net"
	"os"
)

func gatewayPeer(net.Conn, int, string) bool { return false }

func gatewayProtected(os.FileInfo) bool          { return false }
func gatewayStateOwner(os.FileInfo, string) bool { return false }
