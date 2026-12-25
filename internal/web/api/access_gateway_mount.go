package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"encoding/json"
	"github.com/gin-gonic/gin"
	aghost "github.com/icedeng/VisionNexus/extensions/accessgateway/integration/visionnexus"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/localstatus"
	agplatform "github.com/icedeng/VisionNexus/extensions/accessgateway/platform"
	agcore "github.com/icedeng/VisionNexus/extensions/accessgateway/platform/core"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/httpapi"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipccache"
	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/ixugo/goddd/domain/version"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
	"time"
)

func NewAccessGatewayHost(db *gorm.DB) *aghost.Host { return aghost.New(db, nil, nil) }

// version.Core 确保先完成所有模块的迁移和校验，再恢复设备。
func NewIPCStoreWithGateway(db *gorm.DB, cfg *conf.Bootstrap, _ version.Core, host *aghost.Host) (ipc.Storer, error) {
	cache := NewIPCStore(db, cfg)
	value, ok := cache.(*ipccache.Cache)
	if !ok {
		return nil, fmt.Errorf("国标设备缓存不支持入口事务")
	}
	value.SetIngressGuard(host)
	if os.Getenv("VISIONNEXUS_OPEN_PLATFORM_ENABLED") == "true" {
		if err := op.CheckNotificationSchema(db); err != nil {
			// 与 HTTP 开放平台入口一致：迁移缺失时保持设备服务，但不启用订阅能力。
			slog.Error("设备状态通知尚未就绪", "err", err)
		} else {
			value.SetDeviceStatusHandler(op.EnqueueDeviceStatusChange)
		}
	}
	return cache, nil
}
func NewAccessGatewayModule(ctx context.Context, cfg *conf.Bootstrap, db *gorm.DB, server *gbs.Server, host *aghost.Host, media sms.Core) (*agplatform.Module, func(), error) {
	host.AttachSIP(server)
	host.AttachMedia(media)
	c := cfg.AccessGateway
	dir := c.CredentialDir
	if dir == "" {
		dir = "access-gateway/credentials"
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(cfg.ConfigDir, dir)
	}
	config := agcore.Config{BuildVersion: cfg.BuildVersion, Enabled: c.Enabled, PlatformID: c.PlatformID, CredentialDir: dir, MaxConnections: c.MaxConnections, MaxMediaSessions: c.MaxMediaSessions, MaxTransferSessions: c.MaxTransferSessions}
	m, e := agplatform.New(ctx, config, db, host, host, host.BindRuntime)
	if e != nil {
		return nil, nil, e
	}
	return m, func() { _ = m.Close() }, nil
}
func mountAccessGateway(router gin.IRouter, uc *Usecase) {
	uc.AccessGatewayHost.SetFaultSink(func(ctx context.Context, id, name, incident, label string, recovered bool) error {
		key := "gateway-fault:" + incident
		if !recovered {
			body, _ := json.Marshal(map[string]string{"gateway_id": id, "gateway_name": name, "description": label})
			_, err := uc.EventAPI.eventCore.CreateEventAndNotify(ctx, &event.AddEventInput{StartedAt: orm.Now(), EndedAt: orm.Now(), Label: label, Score: 1, Model: "AccessGateway", SourceKey: &key, Zones: string(body), GatewayID: id, GatewayName: name})
			return err
		}
		var e event.Event
		if err := uc.EventAPI.eventCore.Workflow().DBEventBySource(ctx, key, &e); err != nil {
			return err
		}
		if e.Status == "resolved" || e.Status == "ignored" {
			return nil
		}
		return uc.EventAPI.eventCore.Workflow().Process(ctx, event.ProcessInput{Items: []event.ProcessTarget{{ID: e.ID, Revision: e.Revision}}, Status: "resolved", Note: "系统检测到网关故障已恢复"}, "system:gateway")
	})
	uc.AccessGatewayHost.SetAlarmSink(func(ctx context.Context, a protocol.AlarmRecord, did, cid string) error {
		received, err := time.Parse(time.RFC3339Nano, a.ReceivedAt)
		if err != nil {
			return err
		}
		alarm := gbs.AlarmEvent{AlarmTime: a.AlarmTime}
		started := received
		if t, ok := alarm.ParseTime(); ok {
			started = t
		}
		body, err := json.Marshal(a)
		if err != nil {
			return err
		}
		key := "gateway-alarm:" + a.ID
		_, err = uc.EventAPI.eventCore.CreateAlarmAndNotify(ctx, &event.AddEventInput{DID: did, CID: cid, StartedAt: orm.Time{Time: started}, EndedAt: orm.Time{Time: started}, Label: "gb_alarm_" + a.Method, Score: 1, Zones: string(body), Model: "GB28181", SourceKey: &key, Historical: a.Historical, ReceivedAt: &received}, event.AlarmIdentity{DeviceCode: a.DeviceCode, ChannelCode: a.ChannelCode, Method: a.Method, Type: a.Type, Priority: a.Priority, Description: a.Description, EventType: a.EventType, Longitude: a.Longitude, Latitude: a.Latitude})
		return err
	})
	uc.AccessGatewayHost.SetSnapshotSink(uc.GB28181API.persistGatewaySnapshot)
	admin := func(c *gin.Context) {
		deny := func() {
			httpapi.Failure(c, agcore.Fail(401, "ADMIN_REQUIRED", "需要有效的平台管理员 Bearer 身份"))
		}
		query := c.Request.URL.Query()
		if _, ok := query["token"]; ok {
			deny()
			return
		}
		if _, ok := query["access_token"]; ok {
			deny()
			return
		}
		auth := c.GetHeader("Authorization")
		if len(c.Request.Header.Values("Authorization")) != 1 || !strings.HasPrefix(auth, "Bearer ") {
			deny()
			return
		}
		claims, e := web.ParseToken(strings.TrimPrefix(auth, "Bearer "), uc.Conf.Server.HTTP.JwtSecret)
		if e != nil || claims.Valid() != nil || claims.ExpiresAt == nil {
			deny()
			return
		}
		if !uc.validAdminSession(claims) {
			deny()
			return
		}
		c.Set("access_gateway_admin", claims.Data[web.KeyUsername])
		c.Next()
	}
	router.GET("/admin/access-gateway/status", admin, uc.gatewayStatus)
	uc.AccessGateway.Register(router, admin, func(c *gin.Context) string { return c.GetString("access_gateway_admin") })
}

// 同机运行的公网网关可能由其他平台管理。查看本机摘要不依赖本平台开启接入模块。
func (uc *Usecase) gatewayStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	cfg := uc.Conf.AccessGateway
	enabled := uc.AccessGateway.Service != nil
	view := gin.H{"enabled": enabled, "local_state": "unconfigured"}
	if enabled {
		view["platform_id"] = cfg.PlatformID
	}
	dir := filepath.Join(uc.Conf.ConfigDir, "public-gateway")
	if _, err := os.Lstat(dir); os.IsNotExist(err) && cfg.LocalGatewayConsoleURL == "" {
		c.JSON(http.StatusOK, view)
		return
	}
	snapshot, err := localstatus.Read(dir)
	if err != nil {
		view["local_state"] = "unavailable"
	} else {
		view["local"] = snapshot
		view["local_state"] = "current"
		if age := time.Since(snapshot.SampledAt); age > 15*time.Second || age < -5*time.Second {
			view["local_state"] = "stale"
		}
		// 跳转来源仅信任本站运维配置，不能由共享文件指定。
		u, err := url.Parse(cfg.LocalGatewayConsoleURL)
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" &&
			u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
			u.Path = strings.TrimRight(u.Path, "/") + "/"
			u.Fragment = "/access-gateways/" + snapshot.GatewayID
			view["console_url"] = u.String()
		}
	}
	c.JSON(http.StatusOK, view)
}

type accessGatewayHandler struct {
	http.Handler
	module *agplatform.Module
}

func (h *accessGatewayHandler) Close() error {
	e := h.module.Close()
	if closer, ok := h.Handler.(interface{ Close() error }); ok {
		if closeErr := closer.Close(); e == nil {
			e = closeErr
		}
	}
	return e
}
