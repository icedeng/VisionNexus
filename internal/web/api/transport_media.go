package api

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/icedeng/VisionNexus/internal/transport"
)

func mountTransportMedia(r gin.IRouter, g *gin.RouterGroup, svc *transport.Service, uc *Usecase) {
	g.GET("/live-streams", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"items": svc.LiveStreams()})
	})
	g.POST("/live-streams/:session/stop", func(c *gin.Context) {
		if !svc.StopLiveStream(c.Param("session")) {
			c.JSON(409, gin.H{"msg": "部标推流会话已结束或发生变化，请刷新列表"})
			return
		}
		c.Status(204)
	})
	terminals := g.Group("/terminals/:sim")
	terminals.POST("/catalog", func(c *gin.Context) {
		var in transport.MediaRange
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"msg": "请指定录像通道和时间"})
			return
		}
		rows, err := svc.Catalog(c.Request.Context(), c.Param("sim"), in)
		if err != nil {
			c.JSON(400, gin.H{"msg": err.Error()})
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"items": rows})
	})
	terminals.POST("/media", func(c *gin.Context) {
		var in transport.MediaOptions
		if c.ShouldBindJSON(&in) != nil || (in.Record && (in.Start != 0 || in.End != 0)) {
			c.JSON(400, gin.H{"msg": "仅实时画面支持平台录像"})
			return
		}
		ctx := c.Request.Context()
		sim := c.Param("sim")
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Accel-Buffering", "no")
		ctl := http.NewResponseController(c.Writer)
		// 与 preview 使用相同的帧头，3 为已入库的录像 ID，4 为异常结束提示。
		write := func(kind byte, data []byte) error {
			_ = ctl.SetWriteDeadline(time.Now().Add(20 * time.Second))
			c.Header("Content-Type", "application/octet-stream")
			if _, err := c.Writer.Write(binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(data)))); err != nil {
				return err
			}
			if _, err := c.Writer.Write(data); err != nil {
				return err
			}
			return ctl.Flush()
		}
		recorder := transportRecorder{core: uc.RecordingAPI.recordingCore, cid: fmt.Sprintf("jt-%s-%d", sim, in.Channel), seconds: min(max(uc.Conf.Server.Recording.SegmentSeconds, 60), 3600)}
		err := svc.PlayMedia(ctx, sim, in, nil, func(kind byte, data []byte) error {
			if kind == 1 && in.Record {
				id, err := recorder.write(ctx, data)
				if err != nil {
					return err
				}
				if id > 0 {
					if err = write(3, fmt.Append(nil, id)); err != nil {
						return err
					}
				}
			}
			return write(kind, data)
		})
		if id, finishErr := recorder.finish(); finishErr != nil {
			slog.Warn("部标录像保存失败", "err", finishErr)
			err = finishErr
		} else if id > 0 && ctx.Err() == nil {
			_ = write(3, fmt.Append(nil, id))
		}
		if err != nil && ctx.Err() == nil {
			if !c.Writer.Written() {
				c.JSON(400, gin.H{"msg": err.Error()})
			} else if in.Start == 0 || !errors.Is(err, transport.ErrMediaEnded) {
				_ = write(4, []byte(err.Error()))
			}
		}
	})
	// 管理员创建短期一次性票据，浏览器 WebSocket 不携带登录令牌。
	type ticket struct {
		sim, version string
		channel      int
		expires      time.Time
	}
	var tickets sync.Map
	terminals.POST("/talk", func(c *gin.Context) {
		var in struct {
			Channel int `json:"channel" binding:"min=1,max=64"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.Status(400)
			return
		}
		key := uuid.NewString()
		_, version := uc.sessionSnapshot()
		tickets.Store(key, ticket{c.Param("sim"), version, in.Channel, time.Now().Add(15 * time.Second)})
		time.AfterFunc(15*time.Second, func() { tickets.Delete(key) })
		c.Header("Cache-Control", "no-store")
		c.JSON(200, gin.H{"ticket": key})
	})
	r.GET("/transport/talk", func(c *gin.Context) {
		raw, ok := tickets.LoadAndDelete(c.Query("ticket"))
		if !ok || time.Now().After(raw.(ticket).expires) {
			c.Status(401)
			return
		}
		t := raw.(ticket)
		if _, ver := uc.sessionSnapshot(); ver != t.version {
			c.Status(401)
			return
		}
		ws, err := (&websocket.Upgrader{}).Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		ws.SetReadLimit(320)
		ctx, cancel := context.WithCancel(c.Request.Context())
		defer cancel()
		mic := make(chan []byte, 5)
		go func() {
			defer cancel()
			for {
				_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
				kind, frame, err := ws.ReadMessage()
				if err != nil || kind != websocket.BinaryMessage || len(frame) != 320 {
					return
				}
				select {
				case mic <- frame:
				case <-ctx.Done():
					return
				default:
				}
			}
		}()
		in := transport.MediaOptions{MediaRange: transport.MediaRange{Channel: t.channel}}
		err = svc.PlayMedia(ctx, t.sim, in, mic, func(kind byte, data []byte) error {
			_ = ws.SetWriteDeadline(time.Now().Add(3 * time.Second))
			return ws.WriteMessage(websocket.BinaryMessage, data)
		})
		if err != nil && ctx.Err() == nil {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1011, "终端对讲不可用，请确认通道空闲并支持 G.711"), time.Now().Add(time.Second))
		}
	})
}
