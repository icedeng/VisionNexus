package api

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/upgrader"
)

type upgradeCheckInput struct {
	InstanceIDs []string         `json:"instance_ids,omitempty"`
	Policy      *upgrader.Policy `json:"policy,omitempty"`
}

func (uc *Usecase) registerUpgradeCenter(r gin.IRouter, admin gin.HandlerFunc, proxy func(string) gin.HandlerFunc) {
	uc.registerComponents(r, admin, proxy)
	center := uc.upgrade
	reject := func(c *gin.Context, e error) { c.JSON(409, gin.H{"msg": e.Error()}) }
	bind := func(c *gin.Context, dst any) bool {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		if c.ShouldBindJSON(dst) != nil {
			c.JSON(400, gin.H{"msg": "请求格式无效"})
			return false
		}
		return true
	}
	// @Summary 读取现场环境、更新能力和上次检查结果，不访问外部更新源
	// @Tags System
	// @Security BearerAuth
	// @Produce json
	// @Success 200 {object} upgrader.Environment
	// @Router /app/upgrade/environment [get]
	r.GET("/app/upgrade/environment", admin, func(c *gin.Context) { c.JSON(200, center.Environment(c.Request.Context())) })
	// @Summary 仅读取已验签的可用更新提示
	// @Tags System
	// @Security BearerAuth
	// @Produce json
	// @Success 200 {object} upgrader.Notice
	// @Router /app/upgrade/notice [get]
	r.GET("/app/upgrade/notice", admin, func(c *gin.Context) {
		n, _ := center.Notice(c.Request.Context(), c.GetString("upgradeActor"), nil)
		c.JSON(200, n)
	})
	// @Summary 领取登录提醒或忽略指定版本
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Produce json
	// @Param body body upgrader.NoticeAction true "claim 领取，ignore 忽略指定版本"
	// @Success 200 {object} upgrader.Notice
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/notice [post]
	r.POST("/app/upgrade/notice", admin, func(c *gin.Context) {
		var in upgrader.NoticeAction
		if !bind(c, &in) {
			return
		}
		n, err := center.Notice(c.Request.Context(), c.GetString("upgradeActor"), &in)
		if err != nil {
			reject(c, err)
			return
		}
		c.JSON(200, n)
	})
	// @Summary 检查并验证通道索引，传入草稿策略时仅测试连接
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param body body upgradeCheckInput false "可选策略"
	// @Success 200 {object} map[string]bool
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/check [post]
	r.POST("/app/upgrade/check", admin, func(c *gin.Context) {
		var in upgradeCheckInput
		if c.Request.ContentLength != 0 && !bind(c, &in) {
			return
		}
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(time.Minute))
		if in.Policy == nil && len(in.InstanceIDs) > 0 {
			_ = center.CheckComponents(c.Request.Context(), in.InstanceIDs)
			uc.listUpgradeComponents(c, slices.Contains(in.InstanceIDs, "sightcore"))
			return
		}
		if in.Policy == nil {
			_ = uc.sightComponents(c.Request.Context(), true)
		}
		if e := center.Check(c.Request.Context(), in.Policy); e != nil {
			reject(c, e)
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
	// @Summary 下载已签名索引中的手动文件或创建代理下载任务
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Produce json,application/octet-stream
	// @Param body body upgrader.DownloadInput true "发布文件编号与用途"
	// @Success 200 {file} binary
	// @Success 202 {object} upgrader.Download
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/download [post]
	r.POST("/app/upgrade/download", admin, func(c *gin.Context) {
		var in upgrader.DownloadInput
		if !bind(c, &in) {
			return
		}
		if in.Purpose == "manual" {
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(40 * time.Minute))
			if e := center.Local(c.Request.Context(), in, c.Writer); e != nil {
				reject(c, e)
			}
			return
		}
		d, e := center.Start(c.Request.Context(), in)
		if e != nil {
			reject(c, e)
			return
		}
		c.JSON(202, d)
	})
	// @Summary 对发布包执行只读预检
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param body body UpgradeInstallInput true "发布包编号"
	// @Success 200 {object} upgrader.Preflight
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/preflight [post]
	r.POST("/app/upgrade/preflight", admin, proxy("/preflight"))
	// @Summary 确认并幂等受理安装
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param Idempotency-Key header string true "本次请求标识"
	// @Param body body upgrader.Installation true "已确认的发布包和预检凭据"
	// @Success 202 {object} upgrader.Task
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/installations [post]
	r.POST("/app/upgrade/installations", admin, proxy("/installations"))
	// @Summary 查询安装历史或按本管理员的请求标识找回任务
	// @Tags System
	// @Security BearerAuth
	// @Param Idempotency-Key header string false "原安装请求标识"
	// @Param page query int false "页码"
	// @Param size query int false "每页条数"
	// @Param from query string false "开始时间 RFC3339"
	// @Param to query string false "截止时间 RFC3339，不包含"
	// @Param phase query string false "执行结果"
	// @Success 200 {object} upgrader.TaskPage
	// @Router /app/upgrade/tasks [get]
	r.GET("/app/upgrade/tasks", admin, proxy("/tasks"))
	// @Summary 读取安装或下载任务详情，下载编号以 d- 开头
	// @Tags System
	// @Security BearerAuth
	// @Param id path string true "任务编号"
	// @Success 200 {object} upgrader.Task
	// @Failure 404 {object} SwaggerErrorResponse
	// @Router /app/upgrade/tasks/{id} [get]
	r.GET("/app/upgrade/tasks/:id", admin, func(c *gin.Context) {
		id := c.Param("id")
		if strings.HasPrefix(id, "d-") {
			if d, ok := center.Download(id); ok {
				c.JSON(200, d)
			} else {
				c.JSON(404, gin.H{"msg": "下载任务已结束或不存在"})
			}
			return
		}
		proxy("/tasks/")(c)
	})
	// @Summary 查看本站升级存储用量和清理预览
	// @Tags System
	// @Security BearerAuth
	// @Success 200 {object} upgrader.StorageReport
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/storage [get]
	r.GET("/app/upgrade/storage", admin, proxy("/storage"))
	// @Summary 按已保存的策略确认清理
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param body body upgrader.CleanupInput true "本次预览凭据"
	// @Success 200 {object} upgrader.CleanupResult
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/storage/cleanup [post]
	r.POST("/app/upgrade/storage/cleanup", admin, proxy("/storage/cleanup"))
	// @Summary 保存升级存储保留数量
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param body body upgrader.StoragePolicyInput true "当前策略版本与各类资源保留数"
	// @Success 200 {object} upgrader.Policy
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/storage/policy [put]
	r.PUT("/app/upgrade/storage/policy", admin, func(c *gin.Context) {
		var in upgrader.StoragePolicyInput
		if !bind(c, &in) {
			return
		}
		if err := center.SetStoragePolicy(c.Request.Context(), in, c.GetString("upgradeActor")); err != nil {
			reject(c, err)
			return
		}
		c.JSON(200, center.Policy())
	})
	// @Summary 读取更新策略
	// @Tags System
	// @Security BearerAuth
	// @Success 200 {object} upgrader.Policy
	// @Router /app/upgrade/policy [get]
	r.GET("/app/upgrade/policy", admin, func(c *gin.Context) { c.JSON(200, center.Policy()) })
	// @Summary 更新策略并使旧版授权失效
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Param body body upgrader.Policy true "含当前策略版本"
	// @Success 200 {object} upgrader.Policy
	// @Failure 409 {object} SwaggerErrorResponse
	// @Router /app/upgrade/policy [put]
	r.PUT("/app/upgrade/policy", admin, func(c *gin.Context) {
		var p upgrader.Policy
		if !bind(c, &p) {
			return
		}
		if err := center.SetPolicy(c.Request.Context(), p, c.GetString("upgradeActor")); err != nil {
			reject(c, err)
			return
		}
		c.JSON(200, center.Policy())
	})
}
