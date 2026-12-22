package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
)

func (a IPCAPI) onvifImage(ctx context.Context, id string) ([]byte, error) {
	if a.captures == nil {
		return nil, errors.New("抓拍服务不可用")
	}
	if _, err := a.ipc.GetChannel(ctx, id); err != nil {
		return nil, err
	}
	row, err := a.captures.EnqueueURL(ctx, id, "manual", "")
	if err != nil {
		return nil, err
	}
	row, err = a.waitCapture(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	path, err := a.captures.Path(row)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}
func registerONVIFAdmin(r gin.IRouter, uc *Usecase) {
	a, ok := uc.GB28181API.ipc.GetProtocol(ipc.TypeOnvif).(*onvifadapter.Adapter)
	if !ok {
		return
	}
	group := r.Group("/admin/onvif", strictOpenAdmin(uc))
	group.GET("/discover", func(c *gin.Context) {
		c.JSON(200, gin.H{"items": a.DiscoverList(c.Request.Context(), strings.Split(uc.Conf.Server.ONVIF.DiscoveryTargets, ","))})
	})
	g := group.Group("/:id")
	registerONVIFEvents(g, uc)
	fail := func(c *gin.Context, err error) {
		if !c.Writer.Written() {
			msg := "ONVIF 请求失败，请检查设备连接、权限及能力"
			if errors.Is(err, onvifadapter.ErrUnsupported) {
				msg = err.Error()
			}
			c.JSON(502, gin.H{"msg": msg})
		}
	}
	g.GET("/features", func(c *gin.Context) {
		f, err := a.Features(c.Request.Context(), c.Param("id"))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, f)
	})
	g.GET("/recordings", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
		defer cancel()
		rows, err := a.Recordings(ctx, c.Param("id"))
		if err != nil {
			fail(c, err)
			return
		}
		c.JSON(200, gin.H{"items": rows})
	})
	replaySlots := make(chan struct{}, 4)
	g.POST("/replay", func(c *gin.Context) {
		var in struct {
			Token      string
			Start, End time.Time
		}
		if c.ShouldBindJSON(&in) != nil || in.Token == "" || in.Start.IsZero() || !in.End.After(in.Start) || in.End.Sub(in.Start) > 30*time.Minute {
			c.JSON(400, gin.H{"msg": "请提供录像标识及不超过 30 分钟的有效时段"})
			return
		}
		select {
		case replaySlots <- struct{}{}:
			defer func() { <-replaySlots }()
		default:
			c.Status(429)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		// 回放按设备实际速率接收，覆盖当前请求的写入期限，其他接口保持全局超时。
		_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(in.End.Sub(in.Start) + 30*time.Second))
		c.Header("Content-Type", "video/mp4")
		if err := a.Replay(c.Request.Context(), c.Param("id"), in.Token, in.Start, in.End, c.Writer); err != nil && !c.Writer.Written() {
			c.Header("Content-Type", "application/json")
			fail(c, err)
		}
	})
	g.GET("/events", func(c *gin.Context) {
		ctx := c.Request.Context()
		p, err := a.Subscribe(ctx, c.Param("id"))
		if err != nil {
			fail(c, err)
			return
		}
		defer func() {
			if p != nil {
				p.Close()
			}
		}()
		c.Header("Content-Type", "application/x-ndjson")
		c.Header("Cache-Control", "no-store")
		c.Header("X-Accel-Buffering", "no")
		// 每次成功拉取后续期，同时防止长期不读取的客户端占用订阅。
		controller := http.NewResponseController(c.Writer)
		_ = controller.SetWriteDeadline(time.Now().Add(45 * time.Second))
		enc := json.NewEncoder(c.Writer)
		c.Writer.Flush()
		for ctx.Err() == nil {
			rows, err := a.Pull(ctx, p, 32)
			if err != nil {
				p.Close()
				p = nil
				for retry := 1; retry <= 3; retry++ {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Duration(retry) * time.Second):
					}
					p, err = a.Subscribe(ctx, c.Param("id"))
					if err == nil {
						break
					}
				}
				if err != nil {
					return
				}
				continue
			}
			_ = controller.SetWriteDeadline(time.Now().Add(45 * time.Second))
			if err = enc.Encode(gin.H{"items": rows}); err != nil {
				return
			}
			c.Writer.Flush()
			if len(rows) == 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(250 * time.Millisecond):
				}
			}
		}
	})
	// 浏览器 WebSocket 无法附带 Authorization，使用一次性短效票据，JWT 不进入 URL。
	type ticket struct {
		device, profile string
		expires         time.Time
	}
	var tickets sync.Map
	var talking sync.Map
	g.POST("/talk", func(c *gin.Context) {
		var in struct{ Token string }
		id := c.Param("id")
		if c.ShouldBindJSON(&in) != nil || in.Token == "" {
			c.Status(400)
			return
		}
		f, err := a.Features(c.Request.Context(), id)
		if err != nil {
			fail(c, err)
			return
		}
		for _, p := range f.Profiles {
			if p.Token == in.Token {
				key := uuid.NewString()
				tickets.Store(key, ticket{id, in.Token, time.Now().Add(15 * time.Second)})
				time.AfterFunc(15*time.Second, func() { tickets.Delete(key) })
				c.Header("Cache-Control", "no-store")
				c.JSON(200, gin.H{"ticket": key})
				return
			}
		}
		c.Status(404)
	})
	r.GET("/onvif/talk", func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != c.Request.Host {
				c.Status(403)
				return
			}
		}
		v, ok := tickets.LoadAndDelete(c.Query("ticket"))
		if !ok || time.Now().After(v.(ticket).expires) {
			c.Status(401)
			return
		}
		t := v.(ticket)
		if _, busy := talking.LoadOrStore(t.device, true); busy {
			c.Status(409)
			return
		}
		defer talking.Delete(t.device)
		upgrade := websocket.Upgrader{}
		ws, err := upgrade.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		ws.SetReadLimit(4096)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
		defer cancel()
		stop := context.AfterFunc(ctx, func() { ws.Close() })
		defer stop()
		reader, writer := io.Pipe()
		defer reader.Close()
		go func() {
			defer writer.Close()
			defer cancel()
			for {
				ws.SetReadDeadline(time.Now().Add(10 * time.Second))
				kind, data, err := ws.ReadMessage()
				if err != nil || kind != websocket.BinaryMessage || len(data)%2 != 0 {
					return
				}
				if _, err = writer.Write(data); err != nil {
					return
				}
			}
		}()
		if err := a.Talk(ctx, t.device, t.profile, reader); err != nil && ctx.Err() == nil {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1011, "设备拒绝对讲或未提供 G.711 反向通道"), time.Now().Add(time.Second))
		}
	})
}
