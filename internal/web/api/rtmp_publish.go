package api

import (
	"net"
	"net/url"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
)

// 地址只来自节点发布配置或默认节点的旧站点配置，不能信任管理端请求头。
func publishSettings(node *sms.MediaServer, legacy conf.LegacyAPI) sms.PublishSettings {
	p := node.PublishSettings
	if p == (sms.PublishSettings{}) && node.ID == sms.DefaultMediaServerID && legacy.Enabled && legacy.PublicRTMP > 0 {
		if u, err := url.Parse(legacy.PublicURL); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil {
			p.RTMPPublishHost, p.RTMPPublishPort = u.Hostname(), legacy.PublicRTMP
		}
	}
	return p
}

func fillPublishAddresses(ch *ipc.Channel, node *sms.MediaServer, cfg *conf.Bootstrap) {
	out := &ch.Config
	out.PushAddr, out.PushTLSAddr, out.PushNotice = "", "", ""
	if node == nil || node.Disabled {
		out.PushNotice = "媒体节点不存在或已停用"
		return
	}
	if node.Type == sms.ProtocolLalmax && !out.IsAuthDisabled {
		out.PushNotice = "当前 Lalmax 驱动不支持推流鉴权回调，请使用支持鉴权的媒体节点"
		return
	}
	p := publishSettings(node, cfg.LegacyAPI)
	if !sms.ValidPublishHost(p.RTMPPublishHost) || p.RTMPPublishPort < 1 || p.RTMPPublishPort > 65535 {
		out.PushNotice = "请先在媒体节点配置 RTMP 对外地址和端口"
		return
	}
	if ch.App == "" || ch.Stream == "" {
		out.PushNotice = "请先配置应用名和流标识"
		return
	}
	path := "/" + url.PathEscape(ch.App) + "/" + url.PathEscape(ch.Stream)
	if !out.IsAuthDisabled {
		key := ch.RTMPPublishKey(cfg.Server.RTMPSecret)
		if key == "" {
			out.PushNotice = "推流鉴权密钥不可用"
			return
		}
		path += "?sign=" + key
	}
	address := func(scheme string, port int) string {
		return scheme + "://" + net.JoinHostPort(p.RTMPPublishHost, strconv.Itoa(port)) + path
	}
	out.PushAddr = address("rtmp", p.RTMPPublishPort)
	if p.RTMPSPublishEnabled && p.RTMPSPublishPort > 0 && p.RTMPSPublishPort <= 65535 && p.RTMPSPublishPort != p.RTMPPublishPort {
		out.PushTLSAddr = address("rtmps", p.RTMPSPublishPort)
	}
}

func publishAddressList(ch *ipc.Channel) []string {
	if ch.Config.PushAddr == "" {
		return []string{}
	}
	addrs := []string{ch.Config.PushAddr}
	if ch.Config.PushTLSAddr != "" {
		addrs = append(addrs, ch.Config.PushTLSAddr)
	}
	return addrs
}

func (a IPCAPI) fillRTMPPushAddr(c *gin.Context, items []*ipc.Channel) {
	if a.uc == nil || a.uc.Conf == nil {
		return
	}
	servers := make(map[string]*sms.MediaServer)
	for _, ch := range items {
		if ch == nil || ch.GetType() != ipc.TypeRTMP {
			continue
		}
		id := channelMediaServerID(ch)
		node, ok := servers[id]
		if !ok {
			node, _ = a.uc.SMSAPI.smsCore.GetMediaServer(c.Request.Context(), id)
			servers[id] = node
		}
		fillPublishAddresses(ch, node, a.uc.Conf)
		c.Header("Cache-Control", "no-store")
	}
}

// resetRTMPKey godoc
// @Summary 重置单个 RTMP 通道的串流密钥，已有连接不强制断开
// @Tags Channel
// @Security BearerAuth
// @Produce json
// @Param id path string true "通道 ID"
// @Success 200 {object} ipc.Channel
// @Failure 400 {object} SwaggerErrorResponse
// @Router /channels/{id}/rtmp_key/reset [post]
func (a IPCAPI) resetRTMPKey(c *gin.Context, _ *struct{}) (any, error) {
	unlock := ipc.LockStreamChanges()
	defer unlock()
	ch, err := a.ipc.ResetRTMPPublishKey(c.Request.Context(), c.Param("id"))
	if err != nil {
		return nil, err
	}
	a.fillRTMPPushAddr(c, []*ipc.Channel{ch})
	return ch, nil
}
