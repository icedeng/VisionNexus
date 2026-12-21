// 保留原 godddx 接口契约，兼容入口由 legacy_stream.go 独立注册。
package api

import (
	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/proxy"
	"github.com/icedeng/VisionNexus/internal/core/proxy/store/proxydb"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

type ProxyAPI struct {
	proxyCore *proxy.Core
}

func NewProxyCore(db *gorm.DB, uni uniqueid.Core) *proxy.Core {
	return proxy.NewCore(proxydb.NewDB(db).AutoMigrate(orm.GetEnabledAutoMigrate()), uni)
}

func NewProxyAPI(proxyCore *proxy.Core) ProxyAPI {
	return ProxyAPI{proxyCore: proxyCore}
}

// streamProxyIDInput 拉流代理 ID 路径参数
type streamProxyIDInput = resourceID[string]

// updateStreamProxyInput 更新拉流代理的请求参数（路径 ID + 请求体）
type updateStreamProxyInput struct {
	ID string `uri:"id" binding:"required"`
	proxy.EditStreamProxyInput
}

func registerProxy(g gin.IRouter, api ProxyAPI, handler ...gin.HandlerFunc) {
	registerStreamResource(g.Group("/stream_proxys", handler...), web.WrapH(api.listStreamProxys), web.WrapH(api.getStreamProxy), web.WrapH(api.updateStreamProxy), web.WrapH(api.createStreamProxy), web.WrapH(api.deleteStreamProxy))
}

func (a ProxyAPI) listStreamProxys(c *gin.Context, in *proxy.FindStreamProxyInput) (any, error) {
	return pageResult(a.proxyCore.ListStreamProxys(c.Request.Context(), in))
}

func (a ProxyAPI) getStreamProxy(c *gin.Context, in *streamProxyIDInput) (any, error) {
	return a.proxyCore.GetStreamProxy(c.Request.Context(), in.ID)
}

func (a ProxyAPI) updateStreamProxy(c *gin.Context, in *updateStreamProxyInput) (any, error) {
	return a.proxyCore.UpdateStreamProxy(c.Request.Context(), &in.EditStreamProxyInput, in.ID)
}

func (a ProxyAPI) createStreamProxy(c *gin.Context, in *proxy.AddStreamProxyInput) (any, error) {
	return a.proxyCore.CreateStreamProxy(c.Request.Context(), in)
}

func (a ProxyAPI) deleteStreamProxy(c *gin.Context, in *streamProxyIDInput) (any, error) {
	return a.proxyCore.DeleteStreamProxy(c.Request.Context(), in.ID)
}
