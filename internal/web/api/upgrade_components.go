package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/localstatus"
	"github.com/icedeng/VisionNexus/internal/upgrader"
	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

var planIdentity = regexp.MustCompile(`^[a-f0-9]{32}$`)
var instanceIdentity = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,100}$`)

func (uc *Usecase) listUpgradeComponents(c *gin.Context, checkSight bool) {
	ctx := c.Request.Context()
	view := uc.upgrade.Components(ctx, c.GetString("upgradeActor"))
	dir := filepath.Join(uc.Conf.ConfigDir, "public-gateway")
	if _, err := os.Stat(dir); err == nil || uc.Conf.AccessGateway.LocalGatewayConsoleURL != "" {
		snapshot, e := localstatus.Read(dir)
		if !slices.ContainsFunc(view.Items, func(v upgrader.Component) bool {
			return v.Component == "gateway" && (snapshot == nil || v.GatewayID == snapshot.GatewayID || v.GatewayID == "")
		}) {
			item := upgrader.NewComponent("local-gateway", "gateway", "公网接入网关")
			item.Blocked = []string{"需首次接入，请运维登记实际网关服务并与所属平台协商维护能力"}
			if e == nil {
				item.GatewayID = snapshot.GatewayID
				item.Owner = snapshot.PlatformID
				item.Build = snapshot.Build
				item.Version = snapshot.Build
				item.CheckedAt = &snapshot.SampledAt
				if time.Since(snapshot.SampledAt) > 15*time.Second || time.Until(snapshot.SampledAt) > 5*time.Second {
					item.Error = "网关运行摘要已过期"
				}
			} else {
				item.Error = "网关运行摘要不可读"
			}
			view.Items = append(view.Items, item)
		}
	}
	view.Items = appendSightComponents(view.Items, uc.sightComponents(ctx, checkSight))
	c.JSON(200, view)
}
func (uc *Usecase) registerComponents(r gin.IRouter, admin gin.HandlerFunc, proxy func(string) gin.HandlerFunc) {
	base := r.Group("/app/upgrade", admin)
	base.GET("/components", func(c *gin.Context) { uc.listUpgradeComponents(c, false) })
	base.POST("/components/check", func(c *gin.Context) {
		var in upgradeCheckInput
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		if c.Request.ContentLength != 0 && c.ShouldBindJSON(&in) != nil || in.Policy != nil {
			c.JSON(400, gin.H{"msg": "检查参数无效"})
			return
		}
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		err := uc.upgrade.CheckComponents(c.Request.Context(), in.InstanceIDs)
		sight := len(in.InstanceIDs) == 0 || slices.Contains(in.InstanceIDs, "sightcore")
		if err != nil {
			if sight {
				_ = uc.sightComponents(c.Request.Context(), true)
			}
			c.JSON(409, gin.H{"msg": err.Error()})
			return
		}
		uc.listUpgradeComponents(c, sight)
	})
	base.POST("/components/:id/download", func(c *gin.Context) {
		var in struct {
			Artifact string `json:"artifact_id"`
			SHA256   string `json:"sha256"`
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		if !instanceIdentity.MatchString(c.Param("id")) || c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"msg": "组件下载参数无效"})
			return
		}
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(20 * time.Minute))
		if err := uc.upgrade.DownloadComponent(c.Request.Context(), c.GetString("upgradeActor"), c.Param("id"), in.Artifact, in.SHA256); err != nil {
			c.JSON(409, gin.H{"msg": err.Error()})
			return
		}
		c.JSON(200, gin.H{"ok": true})
	})
	base.POST("/components/import", func(c *gin.Context) {
		if c.Request.ContentLength <= 0 || c.Request.ContentLength > cp.MaxImagePackage {
			c.JSON(413, gin.H{"msg": "组件包为空或超过 6 GiB + 1 MiB"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, cp.MaxImagePackage)
		rc := http.NewResponseController(c.Writer)
		_ = rc.SetReadDeadline(time.Now().Add(20 * time.Minute))
		_ = rc.SetWriteDeadline(time.Now().Add(20 * time.Minute))
		proxy("/components/import")(c)
	})
	action := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) {
			id := c.Param("id")
			var in any
			path := "/plans"
			code := 200
			if name != "create" && name != "policy" && !planIdentity.MatchString(id) {
				c.JSON(404, gin.H{"msg": "计划不存在"})
				return
			}
			switch name {
			case "policy":
				if !instanceIdentity.MatchString(id) || id == "auto" {
					c.JSON(400, gin.H{"msg": "无效实例"})
					return
				}
				path = "/components/" + id + "/policy"
				in = &upgrader.ComponentPolicy{}
			case "create":
				in = &upgrader.ComponentRequest{}
				code = 201
			case "get":
				path += "/" + id
			case "execute":
				in = &upgrader.ComponentConfirm{}
				code = 202
				path += "/" + id + "/execute"
			default:
				in = &struct{}{}
				path += "/" + id + "/" + name
			}
			if in != nil {
				c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
				if c.Request.ContentLength != 0 && c.ShouldBindJSON(in) != nil {
					c.JSON(400, gin.H{"msg": "计划参数无效"})
					return
				}
			}
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(20 * time.Minute))
			out, err := uc.upgrade.ComponentAction(c.Request.Context(), path, c.GetString("upgradeActor"), c.GetHeader("Idempotency-Key"), in)
			if err != nil {
				c.JSON(409, gin.H{"msg": err.Error()})
				return
			}
			c.JSON(code, out)
		}
	}
	base.POST("/plans", action("create"))
	base.GET("/plans/:id", action("get"))
	base.PUT("/components/:id/policy", action("policy"))
	for _, name := range []string{"preflight", "execute", "cancel"} {
		base.POST("/plans/:id/"+name, action(name))
	}
}
