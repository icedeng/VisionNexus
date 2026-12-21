package onvifadapter

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipccache"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

func TestONVIFDeviceNotificationsRollbackAndRetry(t *testing.T) {
	a, db, device, _ := testAdapter(t)
	if err := op.Migrate(db); err != nil {
		t.Fatal(err)
	}
	cache := ipccache.NewCache(ipcdb.NewDB(db.Session(&gorm.Session{SkipDefaultTransaction: true})))
	cache.SetDeviceStatusHandler(op.EnqueueDeviceStatusChange)
	a.adapter = ipc.NewAdapter(cache, uniqueid.Core{})
	a.sendHeartbeat(t.Context(), device.ID)
	runtime, _ := a.devices.Load(device.ID)
	runtime.KeepaliveAt = orm.Time{Time: time.Now().Add(-2 * time.Minute)}
	marker := errors.New("notification unavailable")
	cache.SetDeviceStatusHandler(func(*gorm.DB, bool, *ipc.Device, string) error { return marker })
	a.checkStatuses(t.Context(), time.Now(), heartbeatTimeout)
	assertOnline(t, db, device.ID, true)
	if !runtime.IsOnline {
		t.Fatal("通知失败后运行态不应确认离线")
	}
	cache.SetDeviceStatusHandler(op.EnqueueDeviceStatusChange)
	a.checkStatuses(t.Context(), time.Now(), heartbeatTimeout)
	a.checkStatuses(t.Context(), time.Now(), heartbeatTimeout)
	assertOnline(t, db, device.ID, false)
	a.sendHeartbeat(t.Context(), device.ID)
	a.sendHeartbeat(t.Context(), device.ID)
	assertOnline(t, db, device.ID, true)
	var boxes []op.Outbox
	if err := db.Order("id").Find(&boxes).Error; err != nil || len(boxes) != 2 || boxes[0].EventType != "device.offline" || boxes[1].EventType != "device.online" {
		t.Fatal("ONVIF 上下线通知丢失或重复", boxes, err)
	}
}

func TestONVIFProfileBatchRollbackAndRetry(t *testing.T) {
	a, db, device, _ := testAdapter(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(op.Migrate(db))
	cache := ipccache.NewCache(ipcdb.NewDB(db))
	cache.SetDeviceStatusHandler(op.EnqueueDeviceStatusChange)
	a.adapter = ipc.NewAdapter(cache, uniqueid.Core{})
	must(db.Model(device).Update("is_online", false).Error)
	// 原来的 main 已不在最近一次目录内，另一台设备也有同名 Profile。
	must(db.Model(&ipc.Channel{}).Where("did = ?", device.ID).Update("is_online", false).Error)
	must(db.Create(&ipc.Channel{ID: "foreign", DID: "other", ChannelID: "p0"}).Error)
	runtime := &Device{KeepaliveAt: orm.Now()}
	rows := make([]ipc.Channel, 1001)
	for i := range rows {
		token := fmt.Sprintf("p%d", i)
		runtime.profileIDs = append(runtime.profileIDs, token)
		rows[i] = ipc.Channel{ID: token, DID: device.ID, ChannelID: token, Type: ipc.TypeOnvif, IsPlaying: true}
	}
	must(db.CreateInBatches(rows, 100).Error)
	a.devices.Store(device.ID, runtime)

	// 第二批已执行时注入错误，设备、前两批通道和上线通知必须一起回滚。
	batches := 0
	must(db.Callback().Update().After("gorm:update").Register("test:profile_batch", func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" {
			batches++
			if batches == 2 {
				tx.AddError(errors.New("profile batch failed"))
			}
		}
	}))
	check := func(online bool, expected, notifications int64) {
		t.Helper()
		var saved ipc.Device
		must(db.First(&saved, "id = ?", device.ID).Error)
		if saved.IsOnline != online || runtime.IsOnline != online || runtime.statusSynced != online {
			t.Fatalf("设备、运行态和提交标记应为 %v", online)
		}
		var total, playing, events int64
		must(db.Model(&ipc.Channel{}).Where("is_online").Count(&total).Error)
		must(db.Model(&ipc.Channel{}).Where("did = ? AND is_playing", device.ID).Count(&playing).Error)
		must(db.Model(&op.Outbox{}).Where("device_id = ? AND event_type = ?", device.ID, "device.online").Count(&events).Error)
		if total != expected || playing != int64(len(rows)) || events != notifications {
			t.Fatalf("在线 %d，播放 %d，上线通知 %d", total, playing, events)
		}
	}
	tick := func() { a.checkStatuses(t.Context(), runtime.KeepaliveAt.Time, heartbeatTimeout) }
	tick()
	check(false, 0, 0)
	tick()
	tick()
	check(true, int64(len(rows)), 1)
	var unexpected int64
	must(db.Model(&ipc.Channel{}).Where("is_online AND (did <> ? OR channel_id = ?)", device.ID, "main").Count(&unexpected).Error)
	if unexpected != 0 {
		t.Fatal("更新了旧目录或其他设备的通道")
	}
}
