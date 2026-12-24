package api

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/upgrader"
	"github.com/ixugo/goddd/pkg/web"
)

// 旧应用按 v2.0.0 精确判断协议版本，使用可选能力字段兼容已部署的代理。
func preserveZLMFlow() bool {
	socket := os.Getenv("VISIONNEXUS_UPGRADER_SOCKET")
	mode := os.Getenv("VISIONNEXUS_DEPLOYMENT")
	if socket == "" || os.Getenv("VISIONNEXUS_SCHEMA_GUARD") == "" || (mode != "standalone" && mode != "production") {
		return false
	}
	client := upgradeClient(socket)
	client.Timeout = 3 * time.Second
	res, err := client.Get("http://upgrader/status")
	if err != nil {
		return true
	}
	defer res.Body.Close()
	var status upgrader.Status
	return res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&status) != nil || !status.ManagedZLMFlow
}

func upgradeClient(socket string) *http.Client {
	return &http.Client{Timeout: 20 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return upgrader.DialAgent(ctx, socket)
		},
		ResponseHeaderTimeout: 20 * time.Minute,
	}}
}

func (uc *Usecase) registerAppUpgrade(r gin.IRouter) {
	// 升级仅允许本平台管理员的Header JWT，不接受第三方鉴权或URL令牌。
	admin := func(c *gin.Context) {
		auth := c.GetHeader("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			c.AbortWithStatusJSON(401, gin.H{"msg": "请使用管理员账号登录"})
			return
		}
		claims, err := web.ParseToken(strings.TrimPrefix(auth, "Bearer "), uc.Conf.Server.HTTP.JwtSecret)
		if err != nil || claims.ExpiresAt == nil || claims.Valid() != nil {
			c.AbortWithStatusJSON(401, gin.H{"msg": "登录已失效，请重新登录"})
			return
		}
		username, _ := uc.sessionSnapshot()
		if claims.Data[web.KeyUsername] != username {
			c.AbortWithStatusJSON(403, gin.H{"msg": "仅本平台管理员可管理版本升级"})
			return
		}
		if !uc.validAdminSession(claims) {
			c.AbortWithStatusJSON(401, gin.H{"msg": "登录已失效，请重新登录"})
			return
		}
		c.Set("upgradeActor", username)
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
	socket := os.Getenv("VISIONNEXUS_UPGRADER_SOCKET")
	client := upgradeClient(socket)
	uc.upgrade = upgrader.NewCenter(uc.Conf.ConfigDir, socket, uc.upgradeTarget)
	r.POST("/app/upgrade/probe", uc.upgradeProbe)
	proxy := func(path string) gin.HandlerFunc {
		return func(c *gin.Context) {
			if socket == "" {
				c.JSON(503, gin.H{"msg": "宿主机升级服务尚未配置，请联系运维完成安装", "available": false})
				return
			}
			if path == "/install" {
				c.JSON(409, gin.H{"msg": "格式 1 缺少可信结构证明，请更新代理并重新预检"})
				return
			}
			if path == "/status" {
				status, state := uc.upgrade.Status(c.Request.Context(), uc.upgradeTarget(c.Request.Context()))
				if state == "unavailable" {
					c.JSON(503, gin.H{"msg": "升级服务暂不可用", "available": false})
					return
				}
				c.JSON(200, status)
				return
			}
			if path == "/preflight" || path == "/installations" {
				_, state := uc.upgrade.Status(c.Request.Context(), uc.upgradeTarget(c.Request.Context()))
				if state == "unavailable" {
					c.JSON(503, gin.H{"msg": "升级服务暂不可用，请稍后查询原任务"})
					return
				}
				if state != "ready" {
					c.JSON(409, gin.H{"msg": "请先升级宿主机代理并核对登记平台"})
					return
				}
			}
			if strings.HasPrefix(path, "/storage") {
				_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(2 * time.Minute))
			}
			if path == "/packages" || path == "/preflight" || path == "/installations" {
				rc := http.NewResponseController(c.Writer)
				_ = rc.SetWriteDeadline(time.Now().Add(20 * time.Minute))
			}
			if c.Request.Method == http.MethodPost && path == "/packages" {
				if c.Request.ContentLength <= 0 || c.Request.ContentLength > upgrader.MaxUpload {
					c.JSON(413, gin.H{"msg": "发布包为空或超过2GB"})
					return
				}
				rc := http.NewResponseController(c.Writer)
				_ = rc.SetReadDeadline(time.Now().Add(20 * time.Minute))
				_ = rc.SetWriteDeadline(time.Now().Add(20 * time.Minute))
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, upgrader.MaxUpload)
			}
			target := path
			if path == "/tasks" {
				target += "?" + c.Request.URL.Query().Encode()
			}
			if path == "/tasks/" {
				id := c.Param("id")
				if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
					c.JSON(404, gin.H{"msg": "任务不存在"})
					return
				}
				target += id
			}
			req, err := http.NewRequestWithContext(c.Request.Context(), c.Request.Method, "http://upgrader"+target, c.Request.Body)
			if err != nil {
				c.JSON(500, gin.H{"msg": "无法创建升级请求"})
				return
			}
			req.ContentLength = c.Request.ContentLength
			req.Header.Set("Content-Type", c.GetHeader("Content-Type"))
			req.Header.Set("X-Upgrade-Actor", c.GetString("upgradeActor"))
			req.Header.Set("Idempotency-Key", c.GetHeader("Idempotency-Key"))
			response, err := client.Do(req)
			if err != nil {
				c.JSON(503, gin.H{"msg": "宿主机升级服务暂不可用，安装期间请稍后刷新恢复进度", "available": false})
				return
			}
			defer response.Body.Close()
			c.Header("Content-Type", "application/json")
			c.Header("Cache-Control", "no-store")
			c.Status(response.StatusCode)
			_, _ = io.Copy(c.Writer, io.LimitReader(response.Body, 2<<20))
		}
	}

	uc.registerUpgradeCenter(r, admin, proxy)

	// @Summary 读取签名发布库和最近升级任务
	// @Description 仅接受本平台管理员 Authorization: Bearer JWT。
	// @Tags System
	// @Security BearerAuth
	// @Produce json
	// @Success 200 {object} UpgradeStatus
	// @Failure 401 {object} SwaggerErrorResponse "需要登录"
	// @Failure 403 {object} SwaggerErrorResponse "仅本平台管理员"
	// @Failure 503 {object} SwaggerErrorResponse "升级服务未配置或不可用"
	// @Router /app/upgrade/status [get]
	r.GET("/app/upgrade/status", admin, proxy("/status"))

	// @Summary 上传并校验签名发布包
	// @Description 仅本平台管理员可上传原始 .visionnexus-release.tar.gz 文件。必须提供 Content-Length，最大 2 GiB。服务校验签名、摘要和架构，上传不会触发安装。
	// @Tags System
	// @Security BearerAuth
	// @Accept application/octet-stream
	// @Produce json
	// @Param package body string true "签名发布包原始字节" format(binary)
	// @Success 200 {object} UpgradeRelease "已存在相同发布包"
	// @Success 201 {object} UpgradeRelease "发布包已保存"
	// @Failure 400 {object} SwaggerErrorResponse "发布包校验失败"
	// @Failure 401 {object} SwaggerErrorResponse "需要登录"
	// @Failure 403 {object} SwaggerErrorResponse "仅本平台管理员"
	// @Failure 409 {object} SwaggerErrorResponse "已有上传或安装任务"
	// @Failure 413 {object} SwaggerErrorResponse "发布包长度无效或超过上限"
	// @Failure 500 {object} SwaggerErrorResponse "发布包保存失败"
	// @Failure 503 {object} SwaggerErrorResponse "升级服务未配置或不可用"
	// @Failure 507 {object} SwaggerErrorResponse "升级磁盘空间不足"
	// @Router /app/upgrade/packages [post]
	r.POST("/app/upgrade/packages", admin, proxy("/packages"))

	// @Summary 旧版安装兼容入口
	// @Description 缺少结构证明时返回 409，需使用预检及确认接口。
	// @Tags System
	// @Security BearerAuth
	// @Accept json
	// @Produce json
	// @Param body body UpgradeInstallInput true "已上传的发布包编号"
	// @Success 202 {object} upgrader.Task "已受理安装任务"
	// @Failure 400 {object} SwaggerErrorResponse "请求或发布包编号无效"
	// @Failure 401 {object} SwaggerErrorResponse "需要登录"
	// @Failure 403 {object} SwaggerErrorResponse "仅本平台管理员"
	// @Failure 404 {object} SwaggerErrorResponse "发布包不存在"
	// @Failure 409 {object} SwaggerErrorResponse "版本不兼容或任务冲突"
	// @Failure 500 {object} SwaggerErrorResponse "任务记录保存失败"
	// @Failure 503 {object} SwaggerErrorResponse "升级服务未配置或不可用"
	// @Router /app/upgrade/install [post]
	r.POST("/app/upgrade/install", admin, proxy("/install"))

	// @Summary 兼容入口，读取本平台发布库状态
	// @Description 仅本平台管理员。与 /app/upgrade/status 返回相同结构，不再查询上游 GitHub。
	// @Tags System
	// @Security BearerAuth
	// @Produce json
	// @Success 200 {object} UpgradeStatus
	// @Failure 401 {object} SwaggerErrorResponse "需要登录"
	// @Failure 403 {object} SwaggerErrorResponse "仅本平台管理员"
	// @Failure 503 {object} SwaggerErrorResponse "升级服务未配置或不可用"
	// @Router /app/version/check [get]
	r.GET("/app/version/check", admin, proxy("/status"))

	// @Summary 旧升级入口已停用
	// @Description 旧 SSE 下载入口已停用，请改用签名发布包上传与安装接口。
	// @Tags System
	// @Security BearerAuth
	// @Produce json
	// @Deprecated
	// @Failure 401 {object} SwaggerErrorResponse "需要登录"
	// @Failure 403 {object} SwaggerErrorResponse "仅本平台管理员"
	// @Failure 410 {object} SwaggerErrorResponse "旧下载接口已停用"
	// @Router /app/upgrade [post]
	r.POST("/app/upgrade", admin, func(c *gin.Context) {
		c.JSON(410, gin.H{"msg": "旧下载接口已停用，请上传签名发布包并确认安装"})
	})
}
