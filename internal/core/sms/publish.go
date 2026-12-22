package sms

import (
	"net"
	"strings"

	"github.com/ixugo/goddd/pkg/reason"
)

// PublishSettings 独立于驱动探测到的内部端口，重连时不能用监听端口覆盖 NAT 映射。
type PublishSettings struct {
	RTMPPublishHost     string `gorm:"column:rtmp_publish_host;not null;default:''" json:"rtmp_publish_host"`
	RTMPPublishPort     int    `gorm:"column:rtmp_publish_port;not null;default:0" json:"rtmp_publish_port"`
	RTMPSPublishEnabled bool   `gorm:"column:rtmps_publish_enabled;not null;default:false" json:"rtmps_publish_enabled"`
	RTMPSPublishPort    int    `gorm:"column:rtmps_publish_port;not null;default:0" json:"rtmps_publish_port"`
}

func (in *EditMediaServerInput) applyPublishSettings(server *MediaServer) {
	if in.RTMPPublishHost != nil {
		server.RTMPPublishHost = *in.RTMPPublishHost
	}
	if in.RTMPPublishPort != nil {
		server.RTMPPublishPort = *in.RTMPPublishPort
	}
	if in.RTMPSPublishEnabled != nil {
		server.RTMPSPublishEnabled = *in.RTMPSPublishEnabled
	}
	if in.RTMPSPublishPort != nil {
		server.RTMPSPublishPort = *in.RTMPSPublishPort
	}
}

// 允许显式指定局域网地址，拒绝回环、容器短名称和通配监听地址。
func ValidPublishHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsGlobalUnicast()
	}
	return validMediaHost(host) && strings.Contains(host, ".") && !strings.HasSuffix(strings.ToLower(host), ".localhost") && strings.Trim(host, "0123456789.") != ""
}

func (p *PublishSettings) normalize() error {
	p.RTMPPublishHost = strings.TrimSpace(p.RTMPPublishHost)
	if *p == (PublishSettings{}) {
		return nil
	}
	if !ValidPublishHost(p.RTMPPublishHost) {
		return reason.ErrBadRequest.WithMsg("请填写编码器可访问的推流域名或 IP，不含协议和端口")
	}
	if p.RTMPPublishPort < 1 || p.RTMPPublishPort > 65535 {
		return reason.ErrBadRequest.WithMsg("RTMP 对外端口须为 1–65535")
	}
	if p.RTMPSPublishPort < 0 || p.RTMPSPublishPort > 65535 || p.RTMPSPublishEnabled && (p.RTMPSPublishPort == 0 || p.RTMPSPublishPort == p.RTMPPublishPort) {
		return reason.ErrBadRequest.WithMsg("RTMPS 对外端口须为 1–65535，且与 RTMP 端口不同")
	}
	return nil
}

// PublishHookVerified 只信任当前在线、连接配置一致的节点在配置下发后的回读结果。
func (c Core) PublishHookVerified(node *MediaServer) bool {
	if node == nil || node.Disabled || c.NodeManager == nil {
		return false
	}
	state, ok := c.cacheServers.Load(node.ID)
	if !ok {
		return false
	}
	online, _, current := state.status()
	return online && current != nil && current.publishHookVerified && current.Type == node.Type && current.IP == node.IP && current.Ports.HTTP == node.Ports.HTTP && current.Secret == node.Secret && current.HookIP == node.HookIP
}
