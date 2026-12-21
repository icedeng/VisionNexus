package onvifadapter

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/beevik/etree"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
)

// GetCapabilities 可能仅列出旧版 Media。连接发布前补查可选服务，失败仍可使用原目录。
func (c *soapCamera) discoverOptionalServices(ctx context.Context) {
	res, err := c.call(ctx, "tds:GetServices", func(op *etree.Element) { wire.Field(op, "tds:IncludeCapability", "false") })
	if err != nil {
		return
	}
	ns := map[string]string{"http://www.onvif.org/ver20/media/wsdl": "tr2", wire.Media: "trt", wire.Events: "tev", wire.Recording: "trc", wire.Search: "tse", wire.Replay: "trp", wire.PTZ: "tptz"}
	for _, service := range res.SelectElements("Service") {
		key := ns[strings.TrimSpace(wire.Text(service, "Namespace"))]
		if key == "" || c.endpoints[key] != "" {
			continue
		}
		addr, err := url.Parse(strings.TrimSpace(wire.Text(service, "XAddr")))
		if err != nil || addr.Scheme != "http" && addr.Scheme != "https" {
			continue
		}
		addr.Host, addr.User = c.config.address, nil
		c.endpoints[key] = addr.String()
	}
}

// 部分设备的旧版接口固定返回 H264。仅以相同 token、相同视频源的 Media2 配置更新显示信息。
func (c *soapCamera) enrichMedia2(ctx context.Context, profiles []Profile) {
	if c.endpoints["tr2"] == "" {
		return
	}
	res, err := c.call(ctx, "tr2:GetProfiles", func(op *etree.Element) { wire.Field(op, "tr2:Type", "All") })
	if err != nil {
		return
	}
	byToken := make(map[string]*etree.Element)
	for _, item := range res.SelectElements("Profiles") {
		if t := item.SelectAttrValue("token", ""); t != "" {
			byToken[t] = item
		}
	}
	for i, p := range profiles {
		item := byToken[p.Token]
		if item == nil {
			continue
		}
		source := wire.Text(item, "Configurations/VideoSource/SourceToken")
		if source != "" && p.Source != "" && source != p.Source {
			continue
		}
		enc := item.FindElement("Configurations/VideoEncoder")
		if enc == nil {
			continue
		}
		codec := wire.Text(enc, "Encoding")
		if codec != "" {
			profiles[i].Codec = codec
		}
		w, _ := strconv.Atoi(wire.Text(enc, "Resolution/Width"))
		h, _ := strconv.Atoi(wire.Text(enc, "Resolution/Height"))
		if w > 0 && h > 0 {
			profiles[i].Width, profiles[i].Height = w, h
		}
	}
}
