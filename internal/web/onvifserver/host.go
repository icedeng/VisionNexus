package onvifserver

import "github.com/icedeng/VisionNexus/internal/conf"

// 宣告地址沿用 SDP、SIP、回调、媒体节点的优先顺序。
func advertiseHost(cfg *conf.Bootstrap) string {
	if cfg == nil {
		return ""
	}
	return firstLANHost(cfg.Media.SDPIP, cfg.Sip.Host, cfg.Media.WebHookIP, cfg.Media.IP)
}
func firstLANHost(addresses ...string) string {
	for _, addr := range addresses {
		if isLANHost(addr) {
			return addr
		}
	}
	return ""
}
func isLANHost(addr string) bool {
	switch addr {
	case "", "localhost", "127.0.0.1", "::1":
		return false
	}
	return true
}
