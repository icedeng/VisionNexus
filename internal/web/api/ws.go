package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/notify"
	"github.com/ixugo/goddd/pkg/web"
	"github.com/ixugo/goddd/pkg/ws"
)

// 每个会话代次使用独立 Hub，关闭整个旧 Hub 也会拦住正在握手的旧连接。
type adminSockets struct {
	mu     sync.RWMutex
	hub    ws.Huber
	create func() ws.Huber
}

func (s *adminSockets) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.create == nil {
		return
	}
	old := s.hub
	s.hub = s.create()
	if old != nil {
		old.Close()
	}
}

func (s *adminSockets) Broadcast(message ws.Message) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.hub != nil {
		s.hub.Broadcast(message)
	}
}

func (s *adminSockets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	s.hub.ServeHTTP(w, r)
}

func (s *adminSockets) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hub != nil {
		s.hub.Close()
	}
}

func (s *adminSockets) deviceNotice(kind string) func(string, string, string) {
	return func(message, id, name string) {
		fields := map[string]string{"device_id": id, "name": name, "msg": message}
		s.Broadcast(ws.NewMessage(kind, fields))
	}
}
func registerWS(r *gin.Engine, uc *Usecase) {
	sessions := uc.UserAPI.sockets
	sessions.create = func() ws.Huber { return newAdminHub(uc) }
	sessions.reset()
	r.GET("/ws", gin.WrapH(sessions))
	notify.SetWarnFunc(func(message string) { sessions.Broadcast(ws.NewMessage("warn", map[string]string{"msg": message})) })
	notify.SetIPCWarnFunc(sessions.deviceNotice("ipc_warn"))
	notify.SetIPCInfoFunc(sessions.deviceNotice("ipc_info"))
}
func newAdminHub(uc *Usecase) ws.Huber {
	hub := ws.NewHub(func(options *ws.Config) { options.MaxConnections = 128 })
	hub.SetAuthHandler(func(message ws.Message) (string, error) {
		data := struct {
			Token string `json:"token"`
		}{}
		switch {
		case json.Unmarshal(message.Data(), &data) != nil:
			return "", fmt.Errorf("invalid auth message")
		case len(data.Token) == 0:
			return "", fmt.Errorf("token is empty")
		}

		claims, err := web.ParseToken(data.Token, uc.Conf.Server.HTTP.JwtSecret)
		if err != nil {
			return "", fmt.Errorf("invalid token")
		}
		if !uc.validAdminSession(claims) {
			return "", fmt.Errorf("token expired or revoked")
		}
		userID, _ := claims.Data[web.KeyUsername].(string)
		return userID, nil
	})

	hub.SetConnectHandler(func(client *ws.Client) error {
		// HTTP 升级请求返回后其 context 会取消；握手提示使用独立的有界上下文。
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return client.Send(ctx, ws.NewMessage("auth", nil))
	})

	hub.SetErrorHandler(func(client *ws.Client, err error) {
		slog.Debug("ws client error", "client_id", client.ID(), "err", err)
	})

	return hub
}
