package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 状态按每次开启生成的标识隔离，未收到首次成功拉取前不显示在线。
type onvifMonitor struct{ states sync.Map }

func registerONVIFEvents(g *gin.RouterGroup, uc *Usecase) {
	status := func(c *gin.Context) {
		var row event.ONVIFSubscription
		hit := uc.DB.WithContext(c.Request.Context()).Where("did = ?", c.Param("id")).Limit(1).Find(&row)
		if hit.Error != nil {
			c.JSON(500, gin.H{"msg": "后台订阅状态读取失败"})
			return
		}
		state := "disabled"
		if hit.RowsAffected > 0 {
			state = "waiting"
			if value, ok := uc.monitor.states.Load(row.Generation); ok {
				state = value.(string)
			}
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(200, gin.H{"enabled": hit.RowsAffected > 0, "state": state})
	}
	g.GET("/event-monitor", status)
	g.PUT("/event-monitor", func(c *gin.Context) {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		if c.ShouldBindJSON(&body) != nil || body.Enabled == nil {
			c.JSON(400, gin.H{"msg": "请指定是否开启后台事件订阅"})
			return
		}
		did := c.Param("id")
		db := uc.DB.WithContext(c.Request.Context())
		var err error
		if *body.Enabled {
			err = db.Transaction(func(tx *gorm.DB) error {
				var device ipc.Device
				if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "type").Where("id = ?", did).Take(&device).Error; e != nil {
					return e
				}
				if !device.IsOnvif() {
					return gorm.ErrRecordNotFound
				}
				return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event.ONVIFSubscription{DID: did, Generation: uuid.NewString()}).Error
			})
			if errors.Is(err, gorm.ErrRecordNotFound) {
				c.JSON(404, gin.H{"msg": "找不到 ONVIF 设备"})
				return
			}
		} else {
			err = db.Where("did = ?", did).Delete(&event.ONVIFSubscription{}).Error
		}
		if err != nil {
			c.JSON(500, gin.H{"msg": "后台订阅保存失败"})
			return
		}
		status(c)
	})
}

// 持久化订阅和诊断页临时订阅独立，退出页面不终止后台工作。
func (uc *Usecase) runONVIFEvents(ctx context.Context) {
	a, ok := uc.GB28181API.ipc.GetProtocol(ipc.TypeOnvif).(*onvifadapter.Adapter)
	if !ok {
		return
	}
	active := map[string]context.CancelFunc{}
	var workers sync.WaitGroup
	defer workers.Wait()
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		var rows []event.ONVIFSubscription
		if err := uc.DB.WithContext(ctx).Table("onvif_event_subscriptions AS sub").Select("sub.*").Joins("JOIN devices ON devices.id = sub.did").Find(&rows).Error; err == nil {
			wanted := make(map[string]bool, len(rows))
			for _, row := range rows {
				wanted[row.Generation] = true
			}
			for key, cancel := range active {
				if !wanted[key] {
					cancel()
					delete(active, key)
				}
			}
			for _, row := range rows {
				if active[row.Generation] != nil {
					continue
				}
				child, cancel := context.WithCancel(ctx)
				active[row.Generation] = cancel
				workers.Go(func() {
					defer uc.monitor.states.Delete(row.Generation)
					uc.followONVIF(child, a, row)
				})
			}
		} else if ctx.Err() == nil {
			slog.Warn("读取后台 ONVIF 订阅失败，下轮重试")
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (uc *Usecase) followONVIF(ctx context.Context, a *onvifadapter.Adapter, row event.ONVIFSubscription) {
	delay := time.Second
	for ctx.Err() == nil {
		p, err := a.Subscribe(ctx, row.DID)
		if err == nil {
			pull := func() ([]onvifadapter.Event, error) { return a.Pull(ctx, p, 32) }
			save := func(ev onvifadapter.Event) error {
				profiles, _ := a.CachedProfiles(row.DID)
				return uc.saveONVIFEvent(ctx, row, ev, profiles)
			}
			err = pullONVIFEvents(ctx, pull, save, func() {
				delay = time.Second
				uc.monitor.states.Store(row.Generation, "connected")
			})
			uc.monitor.states.Store(row.Generation, "retrying")
			p.Close()
		}
		if ctx.Err() != nil {
			return
		}
		uc.monitor.states.Store(row.Generation, "retrying")
		slog.WarnContext(ctx, "ONVIF 后台订阅中断，将重试", "device", row.DID, "unsupported", errors.Is(err, onvifadapter.ErrUnsupported))
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, time.Minute)
	}
}

func pullONVIFEvents(ctx context.Context, pull func() ([]onvifadapter.Event, error), save func(onvifadapter.Event) error, ready func()) error {
	for ctx.Err() == nil {
		rows, err := pull()
		if err != nil {
			return err
		}
		var failed error
		for _, ev := range rows {
			if strings.EqualFold(ev.Operation, "Initialized") || strings.TrimSpace(ev.Topic) == "" {
				continue
			}
			for attempt := 0; attempt < 3; attempt++ {
				err = save(ev)
				if err == nil || attempt == 2 {
					break
				}
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Second):
				}
			}
			if err != nil {
				failed = err
			}
		}
		if failed != nil {
			return failed
		}
		ready()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return ctx.Err()
}

func (uc *Usecase) saveONVIFEvent(ctx context.Context, sub event.ONVIFSubscription, ev onvifadapter.Event, profiles []onvifadapter.Profile) error {
	ev.Device = sub.DID
	now := time.Now()
	stamp, err := time.Parse(time.RFC3339Nano, ev.UTC)
	if err != nil || stamp.IsZero() {
		stamp = now.Truncate(time.Second)
		ev.UTC = stamp.UTC().Format(time.RFC3339)
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("onvif:%x", sha256.Sum256(body))
	cid := ""
	token := ev.Source["ProfileToken"]
	if token == "" {
		source := ev.Source["VideoSourceToken"]
		if source == "" {
			source = ev.Source["VideoSource"]
		}
		for _, p := range profiles {
			if source != "" && p.Source == source && (token == "" || p.Role == "main") {
				token = p.Token
			}
		}
	}
	if token != "" {
		var ids []string
		if err := uc.DB.WithContext(ctx).Model(&ipc.Channel{}).Where("did = ? AND channel_id = ?", sub.DID, token).Limit(2).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 1 {
			cid = ids[0]
		}
	}
	ctx = event.WithAdmission(ctx, func(tx *gorm.DB) error {
		var current event.ONVIFSubscription
		return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("did = ? AND generation = ? AND EXISTS (SELECT 1 FROM devices WHERE id = ?)", sub.DID, sub.Generation, sub.DID).Take(&current).Error
	})
	started := orm.Time{Time: stamp.Local()}
	_, err = uc.EventAPI.eventCore.CreateEventAndNotify(ctx, &event.AddEventInput{
		DID: sub.DID, CID: cid, Model: "ONVIFAlarm", Label: ev.Topic, Zones: string(body),
		SourceKey: &key, StartedAt: started, EndedAt: started, ReceivedAt: &now,
		Historical: now.Sub(stamp) > 120*time.Second, Score: 1,
	})
	return err
}
