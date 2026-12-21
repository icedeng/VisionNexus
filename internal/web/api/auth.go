package api

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ixugo/goddd/pkg/reason"
	"github.com/ixugo/goddd/pkg/web"
)

type HandlerOption func(*gin.Context) bool

// AuthMiddleware 鉴权
// handler 可以拦截请求，返回 true 则跳过默认鉴权行为，可以通过此参数自定义鉴权方案
// 开启第三方鉴权时，两者任何一个通过，则鉴权通过!
// 优先尝试 JWT（开销小），失败后再尝试 authURL（开销大）
func AuthMiddleware(secret string, authURL string, handler ...HandlerOption) gin.HandlerFunc {
	return authMiddleware(secret, authURL, nil, handler...)
}

// requestCredential 保留原串供下游使用。提供了请求头时，查询串不得替换它。
func requestCredential(c *gin.Context) (raw, token string) {
	raw = c.GetHeader("Authorization")
	if raw == "" {
		raw = c.Query("token")
		token = raw
	}
	prefix, value, ok := strings.Cut(raw, " ")
	if ok && value != "" && strings.EqualFold(prefix, "Bearer") {
		token = value
	}
	return raw, token
}

func authMiddleware(secret, authURL string, validSession func(*web.Claims) bool, options ...HandlerOption) gin.HandlerFunc {
	client := &http.Client{Timeout: 10 * time.Second}
	return func(c *gin.Context) {
		for _, allow := range options {
			if allow(c) {
				c.Next()
				return
			}
		}
		raw, token := requestCredential(c)
		if token != "" {
			if claims, err := web.ParseToken(token, secret); err == nil {
				// 已签发的过期或撤销会话不能回退到外部认证。
				switch {
				case claims.Valid() != nil:
					web.AbortWithStatusJSON(c, reason.ErrUnauthorizedToken.WithMsg("请重新登录"))
				case validSession != nil && !validSession(claims):
					web.AbortWithStatusJSON(c, reason.ErrUnauthorizedToken.WithMsg("登录已失效，请重新登录"))
				default:
					c.Set(web.KeyTokenString, raw)
					for key, value := range claims.Data {
						c.Set(key, value)
					}
					c.Next()
				}
				return
			}
		}
		switch {
		case authURL == "":
			web.AbortWithStatusJSON(c, reason.ErrUnauthorizedToken.WithMsg("身份验证失败"))
		case forwardToAuthURL(client, c, authURL) != http.StatusOK:
			c.Abort()
		default:
			c.Set(web.KeyTokenString, raw)
			c.Next()
		}
	}
}

func forwardToAuthURL(client *http.Client, c *gin.Context, endpoint string) int {
	original := c.Request
	var data []byte
	if original.Body != nil {
		data, _ = io.ReadAll(original.Body)
		original.Body = io.NopCloser(bytes.NewReader(data))
	}
	req, err := http.NewRequestWithContext(original.Context(), http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		slog.ErrorContext(original.Context(), "构建鉴权请求失败")
		web.Fail(c, reason.ErrServer.WithHTTPStatus(http.StatusInternalServerError).WithMsg("鉴权服务请求失败"))
		return http.StatusInternalServerError
	}
	req.Header = original.Header.Clone()
	response, err := client.Do(req)
	if err != nil {
		slog.ErrorContext(original.Context(), "鉴权服务不可达")
		web.Fail(c, reason.ErrServiceUnavailable.WithHTTPStatus(http.StatusBadGateway).WithMsg("鉴权服务不可达: "+err.Error()))
		return http.StatusBadGateway
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status != http.StatusOK {
		c.Header("Content-Type", response.Header.Get("Content-Type"))
		c.Status(status)
		_, _ = io.Copy(c.Writer, response.Body)
	}
	return status
}
