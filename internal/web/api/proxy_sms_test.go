package api

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/core/sms/store/smsdb"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

const testPlaySecret = "unit-test-secret"

func testPlaybackGrant(t *testing.T, key, app, stream, node string, until time.Time) string {
	t.Helper()
	claims := map[string]any{"stream": stream, "app": app}
	if node != "" {
		claims["media_server_id"] = node
	}
	token, err := web.NewToken(claims, key, web.WithExpiresAt(until))
	if err != nil {
		t.Fatal(err)
	}
	return token
}
func makePlayToken(t *testing.T, app, stream string, expires time.Time) string {
	return testPlaybackGrant(t, testPlaySecret+"_play", app, stream, "local", expires)
}
func makePlayTokenForMedia(t *testing.T, app, stream, id string) string {
	return testPlaybackGrant(t, testPlaySecret+"_play", app, stream, id, time.Now().Add(time.Hour))
}
func newTestUsecase() *Usecase {
	cfg := new(conf.Bootstrap)
	cfg.Server.HTTP.JwtSecret = testPlaySecret
	return &Usecase{Conf: cfg}
}

func TestVerifyPlayToken(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := newTestUsecase()

	type playRequestTest struct {
		name       string
		path       string
		query      string
		method     string
		wantStatus int
	}
	const camera = "34020000001320000001"
	deadline := time.Now().Add(42 * time.Hour)
	rtp := "token=" + makePlayToken(t, "rtp", camera, deadline)
	flv := "/rtp/" + camera + ".live.flv"
	tests := []playRequestTest{
		{name: "正常 http_flv 请求", path: flv, query: rtp, wantStatus: 200},
		{name: "正常 hls 请求", path: "/live/camera01/hls.fmp4.m3u8", query: "token=" + makePlayToken(t, "live", "camera01", deadline), wantStatus: 200},
		{name: "WebRTC 播放", path: "/index/api/webrtc", query: "app=rtp&stream=" + camera + "&type=play&" + rtp, wantStatus: 200},
		{name: "缺少 token", path: flv, wantStatus: 403},
		{name: "token 已过期", path: flv, query: "token=" + makePlayToken(t, "rtp", camera, time.Now().Add(-time.Hour)), wantStatus: 403},
		{name: "stream 不匹配", path: "/rtp/other_stream.live.flv", query: rtp, wantStatus: 403},
		{name: "错误密钥签发的 token", path: flv, query: "token=" + testPlaybackGrant(t, "wrong-secret_play", "rtp", camera, "", deadline), wantStatus: 403},
	}
	for _, file := range []string{"init.mp4", "2026-07-29/22/56-45_21.mp4", "seg-1.m4s"} {
		tests = append(tests, playRequestTest{name: "HLS 无凭据拒绝 " + file, path: "/rtp/" + camera + "/" + file, wantStatus: 403})
	}

	validToken := "token=" + makePlayToken(t, "live", "camera01", time.Now().Add(time.Hour))
	for _, p := range []string{
		"/live/camera01/init.mp4", "/live/camera01/2026-11-10/01/seg.m4s", "/live/camera01/seg.ts",
		"/live/camera01/encryption.key", "/camera01.flv", "/camera01/hls.fmp4.m3u8",
	} {
		tests = append(tests, playRequestTest{name: "有效凭据读取 " + p, path: p, query: validToken, wantStatus: http.StatusOK})
	}
	for _, p := range []string{
		"/live/other-camera01.live.flv", "/live/camera01-extra.live.flv", "/other/camera01.live.flv",
		"/live/camera01-extra/init.mp4", "/live/camera01/../camera02/init.mp4",
		"/live/camera01/%2e%2e/camera02/init.mp4", "/live/camera01/%252e%252e/init.mp4",
		"/live/camera01//init.mp4", "/live/camera01/dir%5c..%5cother.mp4",
		"/index/api/getServerConfig", "/index/api/close_stream", "/api/ctrl/stop_rtp_pub",
		"/index/api/camera01", "/live/camera01/config.json",
	} {
		tests = append(tests, playRequestTest{name: "拒绝越权路径 " + p, path: p, query: validToken + "&app=live&stream=camera01&type=play", wantStatus: http.StatusForbidden})
	}
	for _, q := range []string{
		"app=live&stream=camera01&type=push", "app=other&stream=camera01&type=play",
		"app=live&stream=other&type=play", "app=live&stream=camera01", "app=live&app=other&stream=camera01&type=play",
		"app=live&stream=camera01&type=play&vhost=other", "app=live&stream=camera01&type=play&token=other",
		"app=live&stream=camera01&type=play&bad=%ZZ",
	} {
		tests = append(tests, playRequestTest{name: "拒绝非法信令参数 " + q, path: "/index/api/webrtc", query: validToken + "&" + q, wantStatus: http.StatusForbidden})
	}
	tests = append(tests, playRequestTest{name: "WebRTC POST 播放", path: "/index/api/webrtc", query: validToken + "&app=live&stream=camera01&type=play", method: http.MethodPost, wantStatus: http.StatusOK})
	for _, method := range []string{http.MethodPost, http.MethodDelete, http.MethodPut} {
		tests = append(tests, playRequestTest{name: "拒绝修改媒体资源 " + method, path: "/live/camera01/init.mp4", query: validToken, method: method, wantStatus: http.StatusForbidden})
	}

	router := gin.New()
	router.Any("/proxy/sms/*path", func(c *gin.Context) {
		if err := uc.verifyPlayToken(c, c.Param("path")); err != nil {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.String(200, "pass")
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := "/proxy/sms/_media/local" + tt.path
			if len(tt.query) > 0 {
				target += "?" + tt.query
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(tt.method, target, nil))
			if w.Code != tt.wantStatus {
				t.Fatalf("%s status %d want %d", tt.path, w.Code, tt.wantStatus)
			}
		})
	}
}

func TestProxySMSRoutesBoundMediaServerAndStripsNodePrefix(t *testing.T) {
	var upstreamPath string
	proxyServer, server := newSMSProxyTestServer(t, sms.ProtocolZLMediaKit, func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		_, _ = w.Write([]byte("edge media"))
	})
	token := makePlayTokenForMedia(t, "rtp", "stream-1", server.ID)
	response, err := http.Get(proxyServer.URL + "/proxy/sms/_media/edge-zlm-1/rtp/stream-1.live.flv?token=" + url.QueryEscape(token))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != "edge media" {
		t.Fatalf("proxy response = %d %q, want edge media", response.StatusCode, body)
	}
	if upstreamPath != "/rtp/stream-1.live.flv" {
		t.Fatalf("upstream path = %q, want stripped media route", upstreamPath)
	}
}

func newSMSProxyTestServer(t *testing.T, driver string, handler http.HandlerFunc) (*httptest.Server, *sms.MediaServer) {
	t.Helper()
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, portText, found := strings.Cut(upstreamURL.Host, ":")
	if !found {
		t.Fatalf("unexpected upstream host %q", upstreamURL.Host)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}

	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	store := smsdb.NewDB(db).AutoMigrate(true)
	server := &sms.MediaServer{ID: "edge-zlm-1", Type: driver, IP: host, Ports: sms.MediaServerPorts{HTTP: port}}
	if err := store.MediaServer().Create(t.Context(), server); err != nil {
		t.Fatal(err)
	}
	core := sms.NewCore(store)
	t.Cleanup(core.Close)
	uc := newTestUsecase()
	uc.SMSAPI = SmsAPI{smsCore: core}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/proxy/sms/*path", uc.proxySMS)
	proxyServer := httptest.NewServer(router)
	t.Cleanup(proxyServer.Close)
	return proxyServer, server
}

func TestVerifyPlayTokenRejectsDifferentMediaServerRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uc := newTestUsecase()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	token := makePlayTokenForMedia(t, "rtp", "stream-1", "edge-zlm-1")
	ctx.Request = httptest.NewRequest(
		http.MethodGet,
		"/proxy/sms/_media/edge-zlm-2/rtp/stream-1.live.flv?token="+url.QueryEscape(token),
		nil,
	)
	if err := uc.verifyPlayToken(ctx, "/_media/edge-zlm-2/rtp/stream-1.live.flv"); err == nil {
		t.Fatal("token bound to edge-zlm-1 accepted edge-zlm-2 route")
	}
}

func TestLegacyProxyPathNeverTreatsAppAsMediaServerRoute(t *testing.T) {
	uc := newTestUsecase()
	mediaServerID, upstreamPath := uc.inferSMSProxyRoute(t.Context(), "/rtp/stream-1.live.flv")
	if mediaServerID != sms.DefaultMediaServerID || upstreamPath != "/rtp/stream-1.live.flv" {
		t.Fatalf("legacy route = %q %q, want unchanged default-node route", mediaServerID, upstreamPath)
	}
}
