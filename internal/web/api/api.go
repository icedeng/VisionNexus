package api

import (
	"context"
	"expvar"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	docs "github.com/icedeng/VisionNexus/docs"
	"github.com/icedeng/VisionNexus/internal/core/metadata/metadataapi"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/web/onvifserver"
	"github.com/icedeng/VisionNexus/internal/web/openapi"
	"github.com/icedeng/VisionNexus/plugin/stat/statapi"
	"github.com/ixugo/goddd/domain/version/versionapi"
	"github.com/ixugo/goddd/pkg/queue"
	"github.com/ixugo/goddd/pkg/system"
	"github.com/ixugo/goddd/pkg/web"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

var startRuntime = time.Now()

// expvar 按进程注册。路由重建时复用计数器，历史队列读写使用同一把锁。
var goroutines = queue.NewCirQueue[web.GoroutineNum](20)
var goroutineMu sync.Mutex
var requestMetrics = sync.OnceValue(func() gin.HandlerFunc {
	expvar.Publish("goroutine_num", expvar.Func(func() any {
		goroutineMu.Lock()
		defer goroutineMu.Unlock()
		return goroutines.Range()
	}))
	return web.Metrics()
})

func sampleGoroutines(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		goroutineMu.Lock()
		goroutines.Push(web.GoroutineNum{Time: time.Now().Format(time.DateTime), Num: runtime.NumGoroutine()})
		goroutineMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func setupRouter(r *gin.Engine, uc *Usecase) {
	uc.GB28181API.uc, uc.SMSAPI.uc, uc.WebHookAPI.uc = uc, uc, uc
	const staticPrefix = "/web"

	r.Use(
		// 先进入计数中间件，异常恢复后仍能扣减在途请求并记录 500。
		requestMetrics(),
		gin.CustomRecovery(func(c *gin.Context, err any) {
			slog.ErrorContext(c.Request.Context(), "panic", "err", err, "stack", string(debug.Stack()))
			c.AbortWithStatus(http.StatusInternalServerError)
		}),
		requestLogger(web.IgnorePrefix(staticPrefix),
			web.IgnoreMethod(http.MethodOptions),
			web.IgnorePrefix("/openapi/"), web.IgnorePrefix("/openmedia/"), web.IgnorePrefix("/admin/open-platform"),
			web.IgnorePrefix("/events/image"),
			web.IgnorePrefix("/recordings/channels"), // m3u8 播放列表
			web.IgnorePrefix("/static/recordings"),   // 录像文件
		),
	)

	corsHandler := cors.New(cors.Config{
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
		AllowHeaders: []string{
			"Accept", "Content-Length", "Content-Type", "Range", "Accept-Language",
			"Origin", "Authorization", "Referer", "User-Agent",
			"Accept-Encoding",
			"Cache-Control", "Pragma", "X-Requested-With",
			"If-Match", "Idempotency-Key",
			"Sec-Fetch-Mode", "Sec-Fetch-Site", "Sec-Fetch-Dest",
			"Sec-Ch-Ua", "Sec-Ch-Ua-Mobile", "Sec-Ch-Ua-Platform",
			"Dnt", "X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host",
			"X-Real-IP", "X-Request-ID", "X-Request-Start", "X-Request-Time",
		},
		AllowCredentials: true,
		ExposeHeaders:    []string{"ETag", "X-Content-SHA256"},
		MaxAge:           12 * time.Hour,
		AllowOriginFunc: func(_ string) bool {
			return true
		},
	})
	r.Use(func(c *gin.Context) {
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/openapi/") || strings.HasPrefix(path, "/admin/open-platform") {
			if c.GetHeader("Origin") != "" {
				origin, err := url.Parse(c.GetHeader("Origin"))
				if err != nil || origin.Host != c.Request.Host {
					c.AbortWithStatusJSON(403, gin.H{"code": "ORIGIN_DENIED", "message": "开放接口仅支持同源管理或服务端调用"})
					return
				}
			}
			c.Next()
			return
		}
		if strings.HasPrefix(path, "/openmedia/") {
			c.Header("Access-Control-Allow-Origin", "*")
			c.Header("Access-Control-Allow-Methods", "GET, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Range, Authorization")
			c.Header("Access-Control-Expose-Headers", "Content-Length, Content-Range, Accept-Ranges")
			if c.Request.Method == "OPTIONS" {
				c.AbortWithStatus(204)
				return
			}
			c.Next()
			return
		}
		corsHandler(c)
	})

	if uc.Conf.LegacyAPI.Enabled {
		r.Use(uc.legacyEntry)
	}
	mountAdminAssets(r, staticPrefix)

	// Swagger 文档入口。
	docs.SwaggerInfo.BasePath = "/"
	docs.SwaggerInfo.Version = strings.TrimPrefix(uc.Conf.BuildVersion, "v")
	r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))

	auth := authMiddleware(uc.Conf.Server.HTTP.JwtSecret, uc.Conf.Server.HTTP.AuthURL, uc.validAdminSession, uc.compatibleAccess)
	if uc.Conf.LegacyAPI.Enabled {
		registerLegacyRoutes(r, uc.GB28181API, auth)
	}
	onvifserver.Register(r, uc.GB28181API.ipc, uc.SMSAPI.smsCore, uc.Conf, uc.GB28181API.onvifImage)
	registerONVIFAdmin(r, uc)
	r.Any("/health", web.WrapH(uc.getHealth))
	r.GET("/admin/database/status", strictOpenAdmin(uc), uc.databaseStatus)
	r.GET("/app/metrics/api", web.WrapH(uc.getMetricsAPI))
	uc.registerAppUpgrade(r)

	versionapi.Register(r, uc.Version, auth)
	statapi.Register(r)
	registerZLMWebhookAPI(r, uc.WebHookAPI)
	registerGB28181(r, uc.GB28181API, auth)
	registerCaptures(r, uc.GB28181API, auth)
	uc.ConfigAPI.uc = uc
	registerConfig(r, uc.ConfigAPI, auth)
	registerSms(r, uc.SMSAPI, auth)
	uc.UserAPI.onLogin = uc.upgrade.OnLogin
	RegisterUser(r, uc.UserAPI, auth)

	registerWS(r, uc)
	r.Any("/proxy/sms/*path", uc.proxySMS)
	registerHistory(r, uc, auth)
}
func registerHistory(r *gin.Engine, uc *Usecase, auth gin.HandlerFunc) {
	r.GET("/overview/resources", auth, web.WrapH(uc.overviewResources))
	r.GET("/overview/event-trend", auth, web.WrapH(uc.overviewTrend))
	RegisterEvent(r, uc.EventAPI, auth)
	RegisterRecording(r, uc.RecordingAPI, auth)
	metadataapi.RegisterMetadata(r, uc.MetadataAPI, auth)
}
func mountAdminAssets(r *gin.Engine, prefix string) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		r.Handle(method, prefix, redirectWebRoot)
	}
	root := filepath.Join(system.Getwd(), "www")
	r.Group(prefix, gzip.Gzip(gzip.DefaultCompression)).Static("/", root)
	r.NoRoute(func(c *gin.Context) {
		if !strings.HasPrefix(c.Request.URL.Path, prefix+"/") {
			c.JSON(http.StatusNotFound, gin.H{"msg": "来到了无人的荒漠"})
			return
		}
		c.File(filepath.Join(root, "index.html"))
	})
	r.GET("/", func(c *gin.Context) { c.Redirect(http.StatusPermanentRedirect, prefix+"/index.html") })
}

type playOutput struct {
	App    string               `json:"app"`
	Stream string               `json:"stream"`
	Items  []sms.StreamLiveAddr `json:"items"`
}

type getHealthOutput struct {
	Version   string    `json:"version"`
	StartAt   time.Time `json:"start_at"`
	GitBranch string    `json:"git_branch"`
	GitHash   string    `json:"git_hash"`
}

// getHealth godoc
// @Summary 健康检查
// @Description 返回服务版本、启动时间与构建信息
// @Tags System
// @Produce json
// @Success 200 {object} getHealthOutput
// @Router /health [get]
func (uc *Usecase) getHealth(_ *gin.Context, _ *struct{}) (getHealthOutput, error) {
	build := func(key string) string {
		if value, ok := expvar.Get(key).(*expvar.String); ok {
			return value.Value()
		}
		return ""
	}
	result := getHealthOutput{StartAt: startRuntime, Version: uc.Conf.BuildVersion}
	result.GitBranch, result.GitHash = build("git_branch"), build("git_hash")
	return result, nil
}

// 数据库探测仅供管理端使用，失败时不返回驱动错误或连接地址。
type databaseStatus struct {
	Driver        string  `json:"driver"`
	Connected     bool    `json:"connected"`
	SchemaVersion string  `json:"schema_version,omitempty"`
	LatencyMS     float64 `json:"latency_ms"`
	Open          int     `json:"open"`
	InUse         int     `json:"in_use"`
	Idle          int     `json:"idle"`
	MaxOpen       int     `json:"max_open"`
}

func (uc *Usecase) databaseStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	status := databaseStatus{Driver: uc.DB.Name()}
	pool, err := uc.DB.DB()
	if err == nil {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		start := time.Now()
		status.Connected = pool.PingContext(ctx) == nil
		status.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
		if status.Connected {
			_ = pool.QueryRowContext(ctx, "SELECT version FROM versions ORDER BY id DESC LIMIT 1").Scan(&status.SchemaVersion)
		}
		stats := pool.Stats()
		status.Open = stats.OpenConnections
		status.InUse = stats.InUse
		status.Idle = stats.Idle
		status.MaxOpen = stats.MaxOpenConnections
	}
	c.JSON(http.StatusOK, status)
}

type getMetricsAPIOutput struct {
	RealTimeRequests int64  `json:"real_time_requests"` // 实时请求数
	TotalRequests    int64  `json:"total_requests"`     // 总请求数
	TotalResponses   int64  `json:"total_responses"`    // 总响应数
	RequestTop10     []KV   `json:"request_top10"`      // 请求TOP10
	StatusCodeTop10  []KV   `json:"status_code_top10"`  // 状态码TOP10
	Goroutines       any    `json:"goroutines"`         // 协程历史采样
	GoroutineCount   int    `json:"goroutine_count"`    // 当前运行协程数量
	NumGC            uint32 `json:"num_gc"`             // gc 次数
	SysAlloc         uint64 `json:"sys_alloc"`          // 内存占用
	StartAt          string `json:"start_at"`           // 运行时间
}

// getMetricsAPI godoc
// @Summary 获取服务指标
// @Tags System
// @Produce json
// @Success 200 {object} getMetricsAPIOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /app/metrics/api [get]
func (uc *Usecase) getMetricsAPI(_ *gin.Context, _ *struct{}) (*getMetricsAPIOutput, error) {
	count := func(name string) int64 { return expvar.Get(name).(*expvar.Int).Value() }
	top := func(name string) []KV { return sortExpvarMap(expvar.Get(name).(*expvar.Map), 10) }
	out := &getMetricsAPIOutput{RealTimeRequests: count("request"), TotalRequests: count("requests"), TotalResponses: count("responses")}
	out.RequestTop10, out.StatusCodeTop10 = top("requestURLs"), top("statusCodes")
	history := expvar.Get("goroutine_num").(expvar.Func)
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	out.Goroutines, out.GoroutineCount = history(), runtime.NumGoroutine()
	out.NumGC, out.SysAlloc = mem.NumGC, mem.Sys
	out.StartAt = startRuntime.Format(time.DateTime)
	return out, nil
}

type KV struct {
	Key   string
	Value int64
}

func sortExpvarMap(data *expvar.Map, top int) []KV {
	entries := []KV{}
	data.Do(func(pair expvar.KeyValue) {
		count := pair.Value.(*expvar.Int)
		entries = append(entries, KV{Key: pair.Key, Value: count.Value()})
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Value > entries[j].Value })
	return entries[:min(len(entries), top)]
}

// proxySMS godoc
// @Summary 反向代理流媒体 HTTP 请求
// @Description 将请求透明转发到配置中的流媒体服务器 HTTP 端口
// @Tags MediaServer
// @Produce json
// @Param path path string true "代理路径"
// @Success 200 {string} string "代理响应"
// @Failure 400 {object} SwaggerErrorResponse
// @Router /proxy/sms/{path} [get]
func (uc *Usecase) proxySMS(c *gin.Context) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.ErrorContext(c.Request.Context(), "proxy media server panic", "panic", recovered, "path", c.Request.URL.Path)
			if !c.Writer.Written() {
				c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"code": http.StatusBadGateway, "msg": "流媒体代理异常"})
			}
		}
	}()

	path := c.Param("path")

	if uc.Conf.LegacyAPI.Enabled && uc.Conf.LegacyAPI.FixedMedia {
		path = uc.fixedMediaPath(c, path)
	}
	// 播放链接自行携带凭据，第三方播放器无需管理端登录态。
	if err := uc.verifyPlayToken(c, path); err != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "msg": err.Error()})
		return
	}

	controller := http.NewResponseController(c.Writer)
	deadline := time.Now().AddDate(99, 0, 0)
	_ = controller.SetReadDeadline(deadline)
	_ = controller.SetWriteDeadline(deadline)

	mediaServerID := c.GetString("play_media_server_id")
	upstreamPath := path
	if mediaServerID == "" {
		mediaServerID, upstreamPath = uc.inferSMSProxyRoute(c.Request.Context(), path)
	} else {
		var ok bool
		upstreamPath, ok = stripSMSProxyRoute(path, mediaServerID)
		if !ok {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "msg": "播放 token 与媒体节点路由不匹配"})
			return
		}
	}
	server, err := uc.SMSAPI.smsCore.GetMediaServer(c.Request.Context(), mediaServerID)
	if err != nil {
		if mediaServerID != sms.DefaultMediaServerID {
			web.Fail(c, err)
			return
		}
		// 兼容旧部署：默认节点数据库尚未初始化时仍沿用原全局配置代理。
		server = &sms.MediaServer{ID: sms.DefaultMediaServerID, IP: uc.Conf.Media.IP}
		server.Ports.HTTP = uc.Conf.Media.HTTPPort
	}
	if server.Disabled {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"msg": "媒体节点已停用"})
		return
	}
	grant := c.MustGet("sms_play_grant").(smsPlayGrant)
	if err := grant.authorize(c.Request.Method, upstreamPath, c.Request.URL.RawQuery, server.Type); err != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "msg": err.Error()})
		return
	}
	host := strings.TrimSpace(server.IP)
	port := server.Ports.HTTP
	if mediaServerID == sms.DefaultMediaServerID {
		if host == "" {
			host = strings.TrimSpace(uc.Conf.Media.IP)
		}
		if port == 0 {
			port = uc.Conf.Media.HTTPPort
		}
	}
	if host == "" || port <= 0 {
		web.Fail(c, fmt.Errorf("media server %q HTTP address is unavailable", mediaServerID))
		return
	}
	fullAddr := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}
	proxy := &httputil.ReverseProxy{}
	proxy.Rewrite = func(p *httputil.ProxyRequest) {
		p.SetURL(fullAddr)
		setSMSForwarded(p, uc.Conf.Server.HTTP.MediaTrustedProxies)
		req := p.Out
		// 播放凭据在查询串中，管理端令牌不应发给媒体节点。
		req.Header.Del("Authorization")
		req.URL.Path = upstreamPath
		req.URL.RawPath = ""
		query, _ := url.ParseQuery(req.URL.RawQuery) // 鉴权已拒绝非法或重复参数。
		req.URL.RawQuery = query.Encode()
		if strings.HasSuffix(upstreamPath, ".m3u8") {
			// 清单必须完整重写，防止缓存或部分响应绕过子资源凭据传递。
			req.Header.Set("Accept-Encoding", "identity")
			req.Header.Del("Range")
			req.Header.Del("If-Range")
			req.Header.Del("If-None-Match")
			req.Header.Del("If-Modified-Since")
		}
	}
	proxy.ModifyResponse = func(r *http.Response) error {
		r.Header.Del("Access-Control-Allow-Credentials")
		r.Header.Del("Access-Control-Allow-Origin")
		return grant.rewriteResponse(r, fullAddr, upstreamPath, server.Type)
	}
	proxy.ServeHTTP(c.Writer, c.Request)
}

func setSMSForwarded(p *httputil.ProxyRequest, proxies []netip.Prefix) {
	out := p.Out.Header
	out.Del("X-Real-IP")
	out.Del("X-Forwarded-Port")
	out.Del("X-Forwarded-For")
	p.SetXForwarded()
	trusted := func(ip netip.Addr) bool {
		for _, network := range proxies {
			if network.Contains(ip.Unmap()) {
				return true
			}
		}
		return false
	}
	peer, err := netip.ParseAddrPort(p.In.RemoteAddr)
	if err != nil || !trusted(peer.Addr()) {
		return
	}
	scheme, host := openapi.ForwardedMediaOrigin(p.In.Header, out.Get("X-Forwarded-Proto"), out.Get("X-Forwarded-Host"))
	out.Set("X-Forwarded-Proto", scheme)
	out.Set("X-Forwarded-Host", host)

	// 只保留从直连代理回溯到首个非可信地址的部分，丢弃客户端自行添加的前缀。
	values := p.In.Header.Values("X-Forwarded-For")
	if len(values) != 1 {
		return
	}
	chain := strings.Split(values[0], ",")
	for i := len(chain) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
		if err != nil || ip.Zone() != "" {
			return
		}
		chain[i] = ip.Unmap().String()
		if !trusted(ip) || i == 0 {
			out.Set("X-Real-IP", chain[i])
			out.Set("X-Forwarded-For", strings.Join(chain[i:], ", ")+", "+peer.Addr().Unmap().String())
			return
		}
	}
}

func (uc *Usecase) inferSMSProxyRoute(ctx context.Context, path string) (string, string) {
	trimmed := strings.TrimPrefix(path, "/")
	prefix, rest, found := strings.Cut(trimmed, "/")
	if !found || prefix != sms.MediaServerProxyRoutePrefix {
		return sms.DefaultMediaServerID, path
	}
	segment, _, found := strings.Cut(rest, "/")
	if !found {
		return sms.DefaultMediaServerID, path
	}
	mediaServerID, err := url.PathUnescape(segment)
	if err == nil && strings.TrimSpace(mediaServerID) != "" {
		if _, err := uc.SMSAPI.smsCore.GetMediaServer(ctx, mediaServerID); err == nil {
			if stripped, ok := stripSMSProxyRoute(path, mediaServerID); ok {
				return mediaServerID, stripped
			}
		}
	}
	return sms.DefaultMediaServerID, path
}

func stripSMSProxyRoute(path, mediaServerID string) (string, bool) {
	trimmed := strings.TrimPrefix(path, "/")
	prefix, trimmed, found := strings.Cut(trimmed, "/")
	if !found || prefix != sms.MediaServerProxyRoutePrefix {
		return "", false
	}
	segment, rest, found := strings.Cut(trimmed, "/")
	decoded, err := url.PathUnescape(segment)
	if err != nil || decoded != mediaServerID {
		return "", false
	}
	if !found {
		return "/", true
	}
	return "/" + rest, true
}
