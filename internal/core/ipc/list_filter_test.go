package ipc_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func newListFilterCore(t *testing.T) (ipc.Core, *gorm.DB) {
	t.Helper()
	db := openIPCTestDatabase(t)
	store := ipcdb.NewDB(db).AutoMigrate(true)
	return ipc.NewCore(store, uniqueid.Core{}, nil), db
}

func TestDevicePreviewFiltersAndLimitsEachParent(t *testing.T) {
	core, db := newListFilterCore(t)
	devices := []ipc.Device{
		{ID: "a", DeviceID: "1", Name: "yard", Type: ipc.TypeRTSP, IsOnline: true},
		{ID: "b", DeviceID: "2", Name: "yard", Type: ipc.TypeRTSP},
		{ID: "c", DeviceID: "3", Name: "garage", Type: ipc.TypeRTSP},
		{ID: "d", DeviceID: "4", Name: "yard", Type: ipc.TypeRTMP},
	}
	if err := db.Create(&devices).Error; err != nil {
		t.Fatal(err)
	}
	stamp := orm.Now()
	for _, id := range []string{"a", "b"} {
		for i := 0; i < 7; i++ {
			ch := ipc.Channel{ID: fmt.Sprintf("%s%d", id, i), DID: id, CreatedAt: stamp, IsOnline: true, IsPlaying: true}
			if err := db.Create(&ch).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	in := &ipc.FindDeviceInput{PagerFilter: web.PagerFilter{Page: 1, Size: 10}, Key: "yard", Type: "rtsp"}
	rows, total, err := core.FindChannelsForDevice(t.Context(), in)
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("预览未按名称和协议过滤，total=%d err=%v", total, err)
	}
	for _, parent := range rows {
		if len(parent.Children) != 5 || parent.Children[0].ID != parent.ID+"6" {
			t.Fatalf("设备 %s 预览数量或顺序错误", parent.ID)
		}
		for _, child := range parent.Children {
			if child.DID != parent.ID || child.IsOnline != parent.IsOnline || child.IsPlaying != parent.IsOnline {
				t.Fatal("通道归属或离线状态错误")
			}
		}
	}
	in.IsOnline = "false"
	rows, total, err = core.FindChannelsForDevice(t.Context(), in)
	if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != "b" {
		t.Fatalf("预览未按在线状态过滤，total=%d err=%v", total, err)
	}
}

func TestFindChannelKeywordWithProtocolPrefix(t *testing.T) {
	core, db := newListFilterCore(t)
	for _, row := range []ipc.Channel{
		{ID: "mp12345", Type: ipc.TypeRTMP, App: "mp4", Name: "channel-front", Stream: "sports"},
		{ID: "mp67890", Type: ipc.TypeRTMP, Name: "mp12345-back"},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"channel", "mp4", "sports", "mp12345"} {
		rows, total, err := core.FindChannel(t.Context(), &ipc.FindChannelInput{PagerFilter: web.PagerFilter{Page: 1, Size: 10}, Key: key})
		if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != "mp12345" {
			t.Errorf("关键字 %q 匹配错误，total=%d err=%v", key, total, err)
		}
	}
}

func TestFindDeviceFiltersTypeAndOnlineState(t *testing.T) {
	core, db := newListFilterCore(t)
	devices := []ipc.Device{
		{ID: "gb-online", DeviceID: "34020000002000000001", Type: ipc.TypeGB28181, IsOnline: true},
		{ID: "gb-offline", DeviceID: "34020000002000000002", Type: ipc.TypeGB28181, IsOnline: false},
		{ID: "onvif-online", DeviceID: "onvif-device-1", Type: ipc.TypeOnvif, IsOnline: true},
	}
	if err := db.Create(&devices).Error; err != nil {
		t.Fatal(err)
	}

	items, total, err := core.FindDevice(context.Background(), &ipc.FindDeviceInput{
		PagerFilter: web.PagerFilter{Page: 1, Size: 10},
		Type:        ipc.TypeGB28181,
		IsOnline:    "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "gb-online" {
		t.Fatalf("devices = %#v, total = %d; want gb-online only", items, total)
	}
}

func TestFindChannelFiltersPlayingState(t *testing.T) {
	core, db := newListFilterCore(t)
	channels := []ipc.Channel{
		{ID: "rtmp-playing", ChannelID: "rtmp-playing", Type: ipc.TypeRTMP, IsOnline: true, IsPlaying: true},
		{ID: "rtmp-idle", ChannelID: "rtmp-idle", Type: ipc.TypeRTMP, IsOnline: true, IsPlaying: false},
		{ID: "rtsp-playing", ChannelID: "rtsp-playing", Type: ipc.TypeRTSP, IsOnline: true, IsPlaying: true},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}

	items, total, err := core.FindChannel(context.Background(), &ipc.FindChannelInput{
		PagerFilter: web.PagerFilter{Page: 1, Size: 10},
		Type:        ipc.TypeRTMP,
		IsPlaying:   "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "rtmp-playing" {
		t.Fatalf("channels = %#v, total = %d; want rtmp-playing only", items, total)
	}
}

func TestFindChannelONVIFInternalIDAndProfileSearch(t *testing.T) {
	core, db := newListFilterCore(t)
	channels := []ipc.Channel{
		{ID: "priurcx", DID: "oncam1", ChannelID: "profile_1", Name: "MainStream", Type: ipc.TypeOnvif},
		{ID: "prsecond", DID: "oncam2", ChannelID: "profile_2", Name: "SubStream", Type: ipc.TypeOnvif},
	}
	if err := db.Create(&channels).Error; err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ key, did, want string }{
		{"priurcx", "", "priurcx"},
		{"priurcx", "oncam2", ""},
		{"profile", "oncam2", "prsecond"},
	} {
		items, total, err := core.FindChannel(context.Background(), &ipc.FindChannelInput{
			PagerFilter: web.PagerFilter{Page: 1, Size: 20}, Key: tc.key, DID: tc.did,
		})
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" && total == 0 && len(items) == 0 {
			continue
		}
		if total != 1 || len(items) != 1 || items[0].ID != tc.want {
			t.Fatalf("key=%q did=%q: got %v, total=%d, want %q", tc.key, tc.did, items, total, tc.want)
		}
	}
}
