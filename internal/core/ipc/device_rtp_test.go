package ipc_test

import (
	"encoding/json"
	"testing"

	"github.com/icedeng/VisionNexus/internal/adapter/gbadapter"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipccache"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
)

func TestGBDeviceRTPPersistence(t *testing.T) {
	db := openIPCTestDatabase(t)
	cache := ipccache.NewCache(ipcdb.NewDB(db).AutoMigrate(true))
	uni := uniqueid.NewCore(uniqueiddb.NewDB(db).AutoMigrate(true), 5)
	adapter := gbadapter.NewAdapter(ipc.NewAdapter(cache, uni), &gbs.Server{}, sms.Core{})
	core := ipc.NewCore(cache, uni, map[string]ipc.Protocoler{ipc.TypeGB28181: adapter})
	check := func(d *ipc.Device, want int8) {
		t.Helper()
		stored, err := core.GetDevice(t.Context(), d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.StreamMode != want || d.StreamMode != want {
			t.Fatalf("%s: stored=%d returned=%d want=%d", d.DeviceID, stored.StreamMode, d.StreamMode, want)
		}
	}
	add := func(body string, want int8) *ipc.Device {
		t.Helper()
		var in ipc.AddDeviceInput
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		d, err := core.AddDevice(t.Context(), &in)
		if err != nil {
			t.Fatal(err)
		}
		check(d, want)
		return d
	}
	pending := add(`{"type":"GB28181","device_id":"34020000001110000001"}`, 0)
	add(`{"type":"GB28181","device_id":"34020000001110000002","gb_version":"3.0","stream_mode":0}`, 0)
	add(`{"type":"GB28181","device_id":"34020000001110000003","gb_version":"1.1","stream_mode":2}`, 0)
	add(`{"type":"GB28181","device_id":"34020000001110000004","gb_version":"2016"}`, 0)
	edit := func(body string, want int8) {
		t.Helper()
		var in ipc.EditDeviceInput
		if err := json.Unmarshal([]byte(body), &in); err != nil {
			t.Fatal(err)
		}
		d, err := core.EditDevice(t.Context(), &in, pending.ID)
		if err != nil {
			t.Fatal(err)
		}
		pending = d
		check(d, want)
	}
	edit(`{"gb_version":"1.0"}`, 0)
	edit(`{"gb_version":"3.0"}`, 0)
	edit(`{"stream_mode":2}`, 2)
	edit(`{"stream_mode":0}`, 0)
	edit(`{"gb_disabled_capabilities":["rtp_over_tcp"],"stream_mode":1}`, 0)
	edit(`{"gb_disabled_capabilities":[],"stream_mode":2}`, 2)
	edit(`{"gb_version":"","stream_mode":1}`, 1)

	legacy := &ipc.Device{ID: "GB_legacy", Type: ipc.TypeGB28181, DeviceID: "34020000001110000009", StreamMode: 1,
		Address: "192.0.2.10:5060", Transport: "udp", IsOnline: true, Ext: ipc.DeviceExt{GBEffectiveVersion: "1.0"}}
	if err := db.Create(legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := cache.LoadDeviceToMemory(nil); err != nil {
		t.Fatal(err)
	}
	restored, err := core.GetDevice(t.Context(), legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	runtime, ok := cache.Load(legacy.DeviceID)
	if !ok || runtime.GBVersion() != "1.0" || restored.StreamMode != 0 {
		t.Fatalf("legacy device restore: runtime=%v mode=%d", ok, restored.StreamMode)
	}
	check(pending, 1)
}
