package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ixugo/goddd/pkg/web"
)

func init() { gin.SetMode(gin.TestMode) }

func TestAuthMiddleware(t *testing.T) {
	const key = "auth-middleware-test"
	signed := func(secret string, until time.Time) string {
		value, err := web.NewToken(map[string]any{"uid": "123"}, secret, web.WithExpiresAt(until))
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	valid := signed(key, time.Now().Add(time.Hour))
	bearer := "Bearer " + valid
	expired := "Bearer " + signed(key, time.Now().Add(-time.Hour))
	foreign := "Bearer " + signed("unrelated-test-key", time.Now().Add(time.Hour))
	const invalid = "身份验证失败"
	cases := []struct {
		name, header, query string
		remote, want        int
		msg                 string
	}{
		{"本地凭据", bearer, "", 0, 200, ""}, {"请求参数", "", bearer, 0, 200, ""}, {"原始参数", "", valid, 0, 200, ""},
		{"混合大小写", "bEaReR " + valid, "", 0, 200, ""}, {"无空格", "Bearer" + valid, "", 0, 401, invalid}, {"无头无参数", "", "", 0, 401, invalid},
		{"无效签名", foreign, "", 0, 401, invalid}, {"过期", expired, "", 0, 401, "请重新登录"}, {"请求头优先", foreign, valid, 0, 401, invalid},
		{"无效签名转发", foreign, "", 200, 200, ""}, {"无效格式转发", "Bearer bad", "", 200, 200, ""},
		{"远程拒绝", foreign, "", 401, 401, "access denied"}, {"远程异常", foreign, "", 500, 500, "access denied"},
		{"服务不可达", foreign, "", -1, 502, "鉴权服务不可达"}, {"参数转发", "", "custom-token-from-query", 200, 200, ""},
		{"匿名转发", "", "", 200, 200, ""}, {"匿名拒绝", "", "", 403, 403, "access denied"},
		{"本地有效不转发", bearer, "", 403, 200, ""}, {"过期不转发", expired, "", 200, 401, "请重新登录"},
		{"请求头透传", "my-custom-value", "", 200, 200, ""}, {"拒绝正文", "invalid", "", 403, 403, "access denied"},
		{"外部地址不可用", "", "", -2, 500, "鉴权服务请求失败"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			const payload = `{"key":"value"}`
			var calls atomic.Int32
			endpoint := ""
			if tc.remote == -2 {
				endpoint = ":// invalid"
			} else if tc.remote != 0 {
				mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					b, err := io.ReadAll(r.Body)
					if err != nil || string(b) != payload || r.Method != http.MethodPost || r.Header.Get("Authorization") != tc.header || r.Header.Get("X-Trace") != "sample" {
						t.Error("转发请求内容变化")
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.remote)
					if tc.remote != 200 {
						_, _ = io.WriteString(w, `{"error":"access denied"}`)
					}
				}))
				endpoint = mock.URL
				if tc.remote < 0 {
					mock.Close()
				} else {
					defer mock.Close()
				}
			}
			r := gin.New()
			served := false
			r.POST("/check", AuthMiddleware(key, endpoint), func(c *gin.Context) {
				served = true
				data, err := io.ReadAll(c.Request.Body)
				if err != nil || string(data) != payload {
					t.Error("下游请求体未恢复")
				}
				want := tc.header
				if want == "" {
					want = tc.query
				}
				if got, ok := c.Get(web.KeyTokenString); !ok || got != want {
					t.Error("上下文原始凭据不一致")
				}
				if calls.Load() == 0 && c.GetString("uid") != "123" {
					t.Error("缺少用户声明")
				}
				c.String(200, "ok")
			})
			req := httptest.NewRequest(http.MethodPost, "/check?token="+url.QueryEscape(tc.query), strings.NewReader(payload))
			req.Header.Set("Authorization", tc.header)
			req.Header.Set("X-Trace", "sample")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want || served != (tc.want == 200) || !strings.Contains(w.Body.String(), tc.msg) {
				t.Fatalf("状态 %d，下游执行 %t，预期 %d / %q", w.Code, served, tc.want, tc.msg)
			}
			var expected int32
			if tc.remote > 0 && tc.header != bearer && tc.header != expired {
				expected = 1
			}
			if calls.Load() != expected {
				t.Errorf("鉴权调用 %d 次，期望 %d", calls.Load(), expected)
			}
			if tc.msg == "access denied" && w.Header().Get("Content-Type") != "application/json" {
				t.Error("远程失败响应类型丢失")
			}
		})
	}
	for _, chain := range [][]bool{{true}, {false, true}} {
		t.Run("自定义放行", func(t *testing.T) {
			var options []HandlerOption
			seen := 0
			for _, allow := range chain {
				options = append(options, func(*gin.Context) bool { seen++; return allow })
			}
			r := gin.New()
			r.GET("/", AuthMiddleware(key, "", options...), func(c *gin.Context) { c.String(200, "ok") })
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
			if seen != len(chain) || w.Code != 200 || w.Body.String() != "ok" {
				t.Fatal("自定义放行顺序异常")
			}
		})
	}
}
