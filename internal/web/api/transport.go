package api

import (
	"encoding/binary"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/transport"
)

func mountTransport(r gin.IRouter, uc *Usecase) func() {
	cfg := uc.Conf.Server.Transport
	// 部标监听先于 HTTP 启动，配置冲突时仅停用部标，保留管理入口。
	conflict := false
	for _, port := range []int{cfg.SignalPort, cfg.MediaPort} {
		if port > 0 && (port == uc.Conf.Server.HTTP.Port || port == uc.Conf.Media.GBSnapshotListenPort || port == uc.Conf.Sip.Port || uc.Conf.Sip.EnableTLS && port == uc.Conf.Sip.TLSPort) {
			conflict = true
		}
	}
	settings := cfg
	if conflict {
		settings.SignalPort, settings.MediaPort = 0, 0
	}
	svc, err := transport.New(uc.DB, settings)
	g := r.Group("/admin/transport", strictOpenAdmin(uc))
	if err != nil {
		slog.Error("部标设备存储初始化失败", "err", err)
		g.Any("/*path", func(c *gin.Context) {
			c.JSON(503, gin.H{"msg": "部标设备存储未就绪，请检查数据库权限"})
		})
		return func() {}
	}
	if conflict {
		svc.Warning = "部标监听与 HTTP、抓拍或 SIP 端口冲突，请修改配置并重启"
		slog.Warn(svc.Warning)
	}
	result := func(c *gin.Context, e error) {
		if e != nil {
			status := 400
			if errors.Is(e, transport.ErrReviewChanged) {
				status = http.StatusConflict
			}
			if errors.Is(e, transport.ErrDB) {
				status = 500
			}
			c.JSON(status, gin.H{"msg": e.Error()})
			return
		}
		c.Status(204)
	}
	g.GET("/access-events", func(c *gin.Context) {
		page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
		size, _ := strconv.Atoi(c.DefaultQuery("size", "50"))
		items, total, err := svc.AccessHistory(c.Request.Context(), c.Query("sim"), c.Query("filter"), page, size)
		if err != nil {
			result(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"items": items, "total": total})
	})
	g.POST("/terminals/:sim/review", func(c *gin.Context) {
		var in struct {
			RequestID string `json:"request_id" binding:"required"`
			Decision  string `json:"decision" binding:"required,oneof=approve reject"`
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"msg": "请指定注册申请和审批操作"})
			return
		}
		result(c, svc.Review(c.Request.Context(), c.Param("sim"), in.RequestID, in.Decision, c.GetString("open_admin")))
	})
	g.GET("/terminals", func(c *gin.Context) {
		items, err := svc.List(c.Request.Context())
		if err != nil {
			result(c, transport.ErrDB)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"items": items, "enabled": svc.Enabled(), "signal_port": cfg.SignalPort, "media_ip": cfg.MediaIP, "media_port": cfg.MediaPort, "warning": svc.Warning})
	})
	save := func(c *gin.Context) {
		var in struct {
			SIM, Name, Serial string
			Channels          *int
		}
		if c.ShouldBindJSON(&in) != nil || in.Channels == nil {
			c.JSON(400, gin.H{"msg": "请填写完整终端信息"})
			return
		}
		create := c.Request.Method == http.MethodPost
		if !create {
			in.SIM = c.Param("sim")
		}
		result(c, svc.Save(c.Request.Context(), in.SIM, in.Name, in.Serial, *in.Channels, create, c.GetString("open_admin")))
	}
	g.POST("/terminals", save)
	g.PUT("/terminals/:sim", save)
	g.DELETE("/terminals/:sim", func(c *gin.Context) {
		result(c, svc.Remove(c.Request.Context(), c.Param("sim"), false, c.GetString("open_admin")))
	})
	g.POST("/terminals/:sim/reset", func(c *gin.Context) {
		result(c, svc.Remove(c.Request.Context(), c.Param("sim"), true, c.GetString("open_admin")))
	})
	g.POST("/terminals/:sim/locate", func(c *gin.Context) { result(c, svc.Locate(c.Param("sim"))) })
	g.POST("/terminals/:sim/preview", func(c *gin.Context) {
		var in struct {
			Channel, Stream int
			Audio           bool
		}
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"msg": "无效的点播参数"})
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Accel-Buffering", "no")
		ctl := http.NewResponseController(c.Writer)
		// 仅管理端读取。每帧为类型、四字节大端长度及负载，1 为 JPEG，2 为大端 PCM16。
		emit := func(kind byte, data []byte) error {
			_ = ctl.SetWriteDeadline(time.Now().Add(20 * time.Second))
			c.Header("Content-Type", "application/octet-stream")
			if _, e := c.Writer.Write(binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(data)))); e != nil {
				return e
			}
			if _, e := c.Writer.Write(data); e != nil {
				return e
			}
			return ctl.Flush()
		}
		err := svc.Preview(c.Request.Context(), c.Param("sim"), in.Channel, in.Stream, in.Audio, emit)
		if err != nil && !c.Writer.Written() {
			result(c, err)
		}
	})
	mountTransportMedia(r, g, svc, uc)
	mountTransportHistory(g, svc, uc)
	return svc.Close
}
