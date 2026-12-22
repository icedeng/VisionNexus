package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/transport"
	"github.com/ixugo/goddd/pkg/orm"
)

func mountTransportHistory(g *gin.RouterGroup, svc *transport.Service, uc *Usecase) {
	g.GET("/terminals/:sim/track", func(c *gin.Context) {
		from, _ := strconv.ParseInt(c.Query("from"), 10, 64)
		to, _ := strconv.ParseInt(c.Query("to"), 10, 64)
		rows, more, err := svc.Track(c.Request.Context(), c.Param("sim"), from, to)
		if err != nil {
			status := 400
			if err == transport.ErrDB {
				status = 500
			}
			c.JSON(status, gin.H{"msg": err.Error()})
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"items": rows, "truncated": more})
	})
	svc.StartHistory(func(ctx context.Context, p transport.Position) error {
		return saveTransportAlarm(ctx, uc.EventAPI.eventCore, p)
	})
}

func saveTransportAlarm(ctx context.Context, core event.Core, p transport.Position) error {
	// 轨迹坐标与设备序列号只在部标管理接口提供。
	data, err := json.Marshal(gin.H{"alarm": p.Alarm, "new_alarm": p.NewAlarm})
	if err != nil {
		return err
	}
	key := fmt.Sprintf("jt808:%s:%s:%d:%s", p.SIM, p.Serial, p.PositionAt, p.Alarm)
	started := orm.Time{Time: time.Unix(p.PositionAt, 0)}
	received := time.Unix(p.ReceivedAt, 0)
	_, err = core.CreateEvent(ctx, &event.AddEventInput{
		DID: "jt-" + p.SIM, Model: "JT808Alarm", Label: fmt.Sprintf("部标报警 0x%08X", p.NewAlarm),
		SourceKey: &key, StartedAt: started, EndedAt: started, ReceivedAt: &received,
		Historical: p.PositionAt < p.ReceivedAt-120, Zones: string(data), Score: 1,
	})
	return err
}
