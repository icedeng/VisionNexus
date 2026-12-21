// 保留原 godddx 接口契约，兼容入口由 legacy_stream.go 独立注册。
package api

import (
	"fmt"
	"log/slog"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/push"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/web"
)

type PushAPI struct {
	pushCore push.Core
	smsCore  sms.Core
	conf     *conf.Bootstrap
}

// NewPushAPI 媒体相关接口
func NewPushAPI(mc push.Core, sc sms.Core, conf *conf.Bootstrap) PushAPI {
	return PushAPI{pushCore: mc, smsCore: sc, conf: conf}
}

// streamPushIDInput 推流 ID 路径参数
type streamPushIDInput = resourceID[string]

// updateStreamPushInput 更新推流的请求参数（路径 ID + 请求体）
type updateStreamPushInput struct {
	ID string `uri:"id" binding:"required"`
	push.EditStreamPushInput
}

func registerPushAPI(g gin.IRouter, api PushAPI, handler ...gin.HandlerFunc) {
	registerStreamResource(g.Group("/stream_pushs", handler...), web.WrapH(api.listStreamPushs), web.WrapH(api.getStreamPush), web.WrapH(api.updateStreamPush), web.WrapH(api.createStreamPush), web.WrapH(api.deleteStreamPush))
}

func (a PushAPI) listStreamPushs(c *gin.Context, in *push.FindStreamPushInput) (*web.PageOutput[*push.FindStreamPushOutputItem], error) {
	items, total, err := a.pushCore.ListStreamPushs(c.Request.Context(), in)
	if err != nil {
		return nil, err
	}

	page := &web.PageOutput[*push.FindStreamPushOutputItem]{Total: total, Items: make([]*push.FindStreamPushOutputItem, len(items))}
	for i, source := range items {
		page.Items[i] = &push.FindStreamPushOutputItem{StreamPush: *source, PushAddrs: []string{a.pushAddress(c, source)}}
	}
	return page, nil
}
func (a PushAPI) pushAddress(c *gin.Context, source *push.StreamPush) string {
	id := source.MediaServerID
	if id == "" {
		id = sms.DefaultMediaServerID
	}
	node, err := a.smsCore.GetMediaServer(c.Request.Context(), id)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "GetMediaServer", "err", err)
	}
	if node == nil {
		return "unknow"
	}
	port := node.Ports.RTMP
	if port == 0 {
		port = 1935
	}
	addr := fmt.Sprintf("rtmp://%s:%d/%s/%s", web.GetHost(c.Request), port, source.App, source.Stream)
	if source.IsAuthDisabled {
		return addr
	}
	return addr + "?sign=" + hook.MD5(a.conf.Server.RTMPSecret)
}

func (a PushAPI) getStreamPush(c *gin.Context, in *streamPushIDInput) (*push.StreamPush, error) {
	return a.pushCore.GetStreamPush(c.Request.Context(), in.ID)
}

func (a PushAPI) updateStreamPush(c *gin.Context, in *updateStreamPushInput) (*push.StreamPush, error) {
	return a.pushCore.UpdateStreamPush(c.Request.Context(), &in.EditStreamPushInput, in.ID)
}

func (a PushAPI) createStreamPush(c *gin.Context, in *push.AddStreamPushInput) (*push.StreamPush, error) {
	return a.pushCore.CreateStreamPush(c.Request.Context(), in)
}

func (a PushAPI) deleteStreamPush(c *gin.Context, in *streamPushIDInput) (*push.StreamPush, error) {
	return a.pushCore.DeleteStreamPush(c.Request.Context(), in.ID)
}
