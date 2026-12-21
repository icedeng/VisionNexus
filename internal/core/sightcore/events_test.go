package sightcore_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

func TestIngestOpenUsesChannelDeviceID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&ipc.Channel{}, &event.Event{}); err != nil {
		t.Fatal(err)
	}
	store, err := sightcore.New(db, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	channel := ipc.Channel{ID: "channel1", DID: "device1", DeviceID: "protocol1"}
	binding := sightcore.Binding{ChannelID: channel.ID, SourceID: uuid.NewString(), Mode: "sightcore", Fence: true}
	release := sightcore.Release{ID: uuid.NewString(), ChannelID: channel.ID, SourceID: binding.SourceID, Policy: "{}", Status: "succeeded"}
	for _, row := range []any{&channel, &binding, &release} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(sightcore.Transition{TransitionID: uuid.NewString(), IncidentID: uuid.NewString(), SourceID: binding.SourceID, ClientReleaseRef: release.ID, Sequence: 1, Status: "open", OccurredAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	// 推送和补拉重复到达时只允许创建一条事件，归属使用通道的父设备主键。
	for range 2 {
		if err := store.Ingest(raw, nil); err != nil {
			t.Fatal(err)
		}
	}
	var rows []event.Event
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].DID != channel.DID || rows[0].CID != channel.ID {
		t.Fatal("SightCore 事件数量或设备、通道归属不符")
	}
}
