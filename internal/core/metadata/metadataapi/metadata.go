package metadataapi

import (
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/metadata"
	"github.com/icedeng/VisionNexus/internal/core/metadata/store/metadatadb"
	"github.com/ixugo/goddd/pkg/reason"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

// MetadataAPI 为 http 提供通用数据持久化的业务方法
type MetadataAPI struct {
	metadataCore metadata.Core
}

func NewMetadataCore(db *gorm.DB) metadata.Core {
	return metadata.NewCore(metadatadb.NewDB(db))
}

func NewMetadataAPI(core metadata.Core) MetadataAPI {
	return MetadataAPI{metadataCore: core}
}

// metadataIDInput 元数据 ID 路径参数
type metadataIDInput struct {
	ID string `uri:"id" binding:"required"`
}

// saveMetadataInput 保存元数据的请求参数（路径 ID + 请求体）
type saveMetadataInput struct {
	ID string `uri:"id" binding:"required"`
	metadata.SaveMetadataInput
}

// RegisterMetadata 注册通用数据持久化路由
// GET 读取不鉴权：登录页需要在未认证状态下加载页面配置（login_page 等），
// 鉴权会导致 401→重定向→登录页→再请求→401 死循环。
func RegisterMetadata(g gin.IRouter, api MetadataAPI, handler ...gin.HandlerFunc) {
	g.GET("/metadatas/:id", web.WrapH(api.getMetadata))
	group := g.Group("/metadatas", handler...)
	group.POST("/:id", web.WrapH(api.saveMetadata))
}

// 登录页允许匿名读取，缺失记录返回携带原 ID 的空对象。
func (api MetadataAPI) getMetadata(c *gin.Context, in *metadataIDInput) (*metadata.Metadata, error) {
	item, err := api.metadataCore.GetMetadata(c.Request.Context(), in.ID)
	if errors.Is(err, reason.ErrNotFound) {
		return &metadata.Metadata{ID: in.ID}, nil
	}
	return item, err
}

func (api MetadataAPI) saveMetadata(c *gin.Context, in *saveMetadataInput) (*metadata.Metadata, error) {
	actor := web.GetUsername(c)
	in.CreatedBy, in.LastUpdatedBy = actor, actor
	return api.metadataCore.SaveMetadata(c.Request.Context(), &in.SaveMetadataInput, in.ID)
}
