package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/core/sms/store/smsdb"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

type channelMediaBindingCoordinatorStub struct {
	beforeUnlock func()
}

func (s channelMediaBindingCoordinatorStub) LockChannelMedia(context.Context, *ipc.Channel) (func(), error) {
	if s.beforeUnlock != nil {
		s.beforeUnlock()
	}
	return func() {}, nil
}

func TestDevicePreviewOrderWithEmptyChannels(t *testing.T) {
	devices := []*ipc.Device{
		{ID: "offline"},
		{ID: "idle", IsOnline: true, Children: []*ipc.Channel{{}}},
		{ID: "empty", IsOnline: true},
		{ID: "live", IsOnline: true, Children: []*ipc.Channel{{IsOnline: true}}},
	}
	orderDevicePreview(devices)
	for i, id := range []string{"live", "idle", "empty", "offline"} {
		if devices[i].ID != id {
			t.Fatalf("预览第 %d 项为 %s，期望 %s", i, devices[i].ID, id)
		}
	}
}

func TestChannelMediaServerIDUsesTrimmedBindingAndDefault(t *testing.T) {
	tests := []struct {
		name    string
		channel *ipc.Channel
		want    string
	}{
		{name: "nil channel", want: sms.DefaultMediaServerID},
		{name: "empty binding", channel: &ipc.Channel{}, want: sms.DefaultMediaServerID},
		{name: "trimmed binding", channel: &ipc.Channel{Config: ipc.StreamConfig{MediaServerID: " edge-zlm-1 "}}, want: "edge-zlm-1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := channelMediaServerID(test.channel); got != test.want {
				t.Fatalf("channelMediaServerID() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildRTSPURLUsesPersistedGBTypeWhenIDHasNoLegacyPrefix(t *testing.T) {
	channel := &ipc.Channel{
		ID:        "legacy_imported_rtsp_channel",
		DID:       "GBD_imported",
		DeviceID:  "34020000002000000001",
		ChannelID: "34020000001320000001",
		Type:      ipc.TypeGB28181,
	}
	api := newChannelMediaServerAPI(t, channel)

	got, err := api.buildRTSPURL(t.Context(), channel.ID)
	if err != nil {
		t.Fatalf("build RTSP URL: %v", err)
	}
	want := "rtsp://127.0.0.1:0/rtp/" + channel.ID
	if got != want {
		t.Fatalf("RTSP URL = %q, want %q", got, want)
	}
}

func TestBuildRTSPURLUsesBoundMediaServerHost(t *testing.T) {
	channel := &ipc.Channel{
		ID:        "ch_bound_media_rtsp",
		DID:       "gb_bound_media_rtsp",
		DeviceID:  "34020000002000000001",
		ChannelID: "34020000001320000003",
		Type:      ipc.TypeGB28181,
		Config:    ipc.StreamConfig{MediaServerID: "edge-zlm-1"},
	}
	api := newChannelMediaServerAPI(t, channel)

	got, err := api.buildRTSPURL(t.Context(), channel.ID)
	if err != nil {
		t.Fatalf("build RTSP URL: %v", err)
	}
	want := "rtsp://192.0.2.20:0/rtp/" + channel.ID
	if got != want {
		t.Fatalf("RTSP URL = %q, want bound media server URL %q", got, want)
	}
}

func TestPlayValidatesBoundGBMediaServerInsteadOfDefaultConfig(t *testing.T) {
	channel := &ipc.Channel{
		ID:        "ch_bound_media_sdp",
		DID:       "gb_bound_media_sdp",
		DeviceID:  "34020000002000000001",
		ChannelID: "34020000001320000002",
		Type:      ipc.TypeGB28181,
		Config:    ipc.StreamConfig{MediaServerID: "edge-zlm-1"},
	}
	api := newChannelMediaServerAPI(t, channel)
	api.uc.Conf = &conf.Bootstrap{Media: conf.Media{SDPIP: "127.0.0.1"}}

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/channels/"+channel.ID+"/play", nil)
	ctx.Params = gin.Params{{Key: "id", Value: channel.ID}}
	if _, err := api.play(ctx, nil); err == nil || !strings.Contains(err.Error(), "流媒体服务离线") {
		t.Fatalf("play error = %v, want bound edge node offline error instead of default SDP rejection", err)
	}
}

func newChannelMediaServerAPI(t *testing.T, channel *ipc.Channel) IPCAPI {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	ipcStore := ipcdb.NewDB(db).AutoMigrate(true)
	if err := ipcStore.Channel().Create(t.Context(), channel); err != nil {
		t.Fatal(err)
	}
	smsStore := smsdb.NewDB(db).AutoMigrate(true)
	for _, server := range []*sms.MediaServer{
		{ID: "local"},
		{ID: "edge-loopback", IP: "127.0.0.1"},
		{ID: "edge-zlm-1", IP: "192.0.2.20", SDPIP: "192.0.2.20"},
		{ID: "edge-stream-ip", IP: "192.0.2.21", StreamIP: "198.51.100.21", Ports: sms.MediaServerPorts{RTSP: 8554}},
		{ID: "edge-ipv6", StreamIP: "2001:db8::20", Ports: sms.MediaServerPorts{RTSP: 9554}},
	} {
		if err := smsStore.MediaServer().Create(t.Context(), server); err != nil {
			t.Fatal(err)
		}
	}
	smsCore := sms.NewCore(smsStore)
	t.Cleanup(func() {
		smsCore.Close()
		_ = sqlDB.Close()
	})
	return IPCAPI{
		ipc: ipc.NewCore(ipcStore, uniqueid.Core{}, nil),
		uc:  &Usecase{DB: db, SMSAPI: SmsAPI{smsCore: smsCore}},
	}
}

func TestBuildChannelRTSPURLPreservesProtocolPaths(t *testing.T) {
	tests := []struct {
		name    string
		channel *ipc.Channel
		want    string
	}{
		{
			name:    "onvif",
			channel: &ipc.Channel{ID: "onvif_camera_1", Type: ipc.TypeOnvif, Config: ipc.StreamConfig{MediaServerID: "edge-zlm-1"}},
			want:    "rtsp://192.0.2.20:0/live/onvif_camera_1",
		},
		{
			name:    "rtsp custom app",
			channel: &ipc.Channel{ID: "rtsp_camera_1", Type: ipc.TypeRTSP, App: "surveillance", Stream: "entrance", Config: ipc.StreamConfig{MediaServerID: "edge-zlm-1"}},
			want:    "rtsp://192.0.2.20:0/surveillance/entrance",
		},
		{
			name:    "rtmp default app",
			channel: &ipc.Channel{ID: "rtmp_camera_1", Type: ipc.TypeRTMP, Stream: "warehouse", Config: ipc.StreamConfig{MediaServerID: "edge-zlm-1"}},
			want:    "rtsp://192.0.2.20:0/live/warehouse",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			api := newChannelMediaServerAPI(t, test.channel)
			got, err := buildChannelRTSPURL(t.Context(), api.uc.SMSAPI.smsCore, test.channel)
			if err != nil {
				t.Fatalf("build channel RTSP URL: %v", err)
			}
			if got != test.want {
				t.Fatalf("RTSP URL = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildChannelRTSPURLPrefersStreamIPAndFormatsIPv6(t *testing.T) {
	tests := []struct {
		name          string
		mediaServerID string
		want          string
	}{
		{name: "stream IP", mediaServerID: "edge-stream-ip", want: "rtsp://198.51.100.21:8554/rtp/gb_rtsp_host"},
		{name: "IPv6", mediaServerID: "edge-ipv6", want: "rtsp://[2001:db8::20]:9554/rtp/gb_rtsp_host"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			channel := &ipc.Channel{ID: "gb_rtsp_host", Type: ipc.TypeGB28181, Config: ipc.StreamConfig{MediaServerID: test.mediaServerID}}
			api := newChannelMediaServerAPI(t, channel)
			got, err := buildChannelRTSPURL(t.Context(), api.uc.SMSAPI.smsCore, channel)
			if err != nil {
				t.Fatalf("build channel RTSP URL: %v", err)
			}
			if got != test.want {
				t.Fatalf("RTSP URL = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBuildChannelRTSPURLRejectsMissingBoundMediaServer(t *testing.T) {
	channel := &ipc.Channel{ID: "gb_missing_media", Type: ipc.TypeGB28181, Config: ipc.StreamConfig{MediaServerID: "missing-edge"}}
	api := newChannelMediaServerAPI(t, channel)
	if _, err := buildChannelRTSPURL(t.Context(), api.uc.SMSAPI.smsCore, channel); err == nil {
		t.Fatal("missing bound media server accepted")
	}
}

func TestBuildChannelRTSPURLRejectsUnsupportedTypeBeforeMediaLookup(t *testing.T) {
	channel := &ipc.Channel{ID: "unsupported_channel", Type: "unsupported", Config: ipc.StreamConfig{MediaServerID: "missing-edge"}}
	api := newChannelMediaServerAPI(t, channel)
	if _, err := buildChannelRTSPURL(t.Context(), api.uc.SMSAPI.smsCore, channel); err == nil || !strings.Contains(err.Error(), "不支持的通道类型") {
		t.Fatalf("unsupported channel error = %v, want unsupported type", err)
	}
}

func TestRTMPPublishEndpoint(t *testing.T) {
	cfg := &conf.Bootstrap{LegacyAPI: conf.LegacyAPI{Enabled: true, PublicURL: "https://legacy.example", PublicRTMP: 11935}}
	cfg.Server.RTMPSecret = "test-only-publish"
	ch := &ipc.Channel{ID: "a", Type: ipc.TypeRTMP, App: "live", Stream: "test"}
	node := &sms.MediaServer{ID: "local", PublishSettings: sms.PublishSettings{RTMPPublishHost: "2001:db8::20", RTMPPublishPort: 21935, RTMPSPublishPort: 443}}
	fillPublishAddresses(ch, node, cfg)
	if ch.Config.PushTLSAddr != "" || ch.Config.PushAddr != "rtmp://[2001:db8::20]:21935/live/test?sign="+ch.RTMPPublishKey(cfg.Server.RTMPSecret) {
		t.Fatal("未按节点生成地址或默认开启了 TLS")
	}
	node.RTMPSPublishEnabled = true
	fillPublishAddresses(ch, node, cfg)
	if ch.Config.PushTLSAddr != "rtmps://[2001:db8::20]:443/live/test?sign="+ch.RTMPPublishKey(cfg.Server.RTMPSecret) {
		t.Fatal("缺少 TLS 推流地址")
	}
	raw, err := ch.Config.Value()
	if err != nil || strings.Contains(string(raw.([]byte)), "sign=") {
		t.Fatal("不应持久化推流地址")
	}
	node.Disabled = true
	fillPublishAddresses(ch, node, cfg)
	if ch.Config.PushAddr != "" || ch.Config.PushTLSAddr != "" || ch.Config.PushNotice == "" {
		t.Fatal("停用后仍有地址")
	}
}

func TestFillRTMPPushAddrDockerDefault(t *testing.T) {
	channel := &ipc.Channel{ID: "rtmp_docker_publish", Type: ipc.TypeRTMP, App: "push", Stream: "camera"}
	api := newChannelMediaServerAPI(t, channel)
	api.uc.Conf = &conf.Bootstrap{}
	api.uc.Conf.Server.RTMPSecret = "test-only-publish"
	if err := api.uc.DB.Model(&sms.MediaServer{}).Where("id = ?", sms.DefaultMediaServerID).Update("ip", "zlm").Error; err != nil {
		t.Fatal(err)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "http://127.0.0.1:15123/channels?type=RTMP", nil)
	out, err := api.findChannel(ctx, &ipc.FindChannelInput{Type: ipc.TypeRTMP, PagerFilter: web.PagerFilter{Page: 1, Size: 50}})
	if err != nil {
		t.Fatal(err)
	}
	items := out.(gin.H)["items"].([]*ipc.Channel)
	if len(items) != 1 {
		t.Fatalf("expected one RTMP channel, got %d", len(items))
	}
	channel = items[0]
	if channel.Config.PushAddr != "" || channel.Config.PushNotice == "" {
		t.Fatal("缺少公网配置时不应返回地址")
	}
	ctx.Request.Header.Set("X-Forwarded-Host", "video.example:8443, proxy.internal")
	api.fillRTMPPushAddr(ctx, []*ipc.Channel{channel})
	if channel.Config.PushAddr != "" {
		t.Fatal("不能使用转发主机")
	}
	channel.Config.IsAuthDisabled = true
	api.uc.Conf.LegacyAPI = conf.LegacyAPI{Enabled: true, PublicURL: "https://public.example", PublicRTMP: 11935}
	api.fillRTMPPushAddr(ctx, []*ipc.Channel{channel})
	if channel.Config.PushAddr != "rtmp://public.example:11935/push/camera" {
		t.Fatal("expected the configured public endpoint without a signature")
	}
}

func TestFillRTMPPushAddrUsesBoundMediaServerHost(t *testing.T) {
	channel := &ipc.Channel{
		ID: "rtmp_bound_publish", Type: ipc.TypeRTMP, App: "live", Stream: "camera",
		Config: ipc.StreamConfig{MediaServerID: "edge-stream-ip", IsAuthDisabled: true},
	}
	api := newChannelMediaServerAPI(t, channel)
	api.uc.Conf = &conf.Bootstrap{}
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "http://visionnexus.example/channels", nil)
	api.fillRTMPPushAddr(ctx, []*ipc.Channel{channel})
	if channel.Config.PushAddr != "" {
		t.Fatal("不能将播放地址用作推流地址")
	}
	if err := api.uc.DB.Model(&sms.MediaServer{}).Where("id=?", "edge-stream-ip").Updates(map[string]any{"rtmp_publish_host": "edge.example", "rtmp_publish_port": 11935}).Error; err != nil {
		t.Fatal(err)
	}
	api.fillRTMPPushAddr(ctx, []*ipc.Channel{channel})
	if channel.Config.PushAddr != "rtmp://edge.example:11935/live/camera" {
		t.Fatalf("push address = %q, want bound media server host", channel.Config.PushAddr)
	}
}

func TestLegacyPushListSeparatesNodeHostsAndPaginatesAfterFiltering(t *testing.T) {
	local := &ipc.Channel{CreatedAt: orm.Now(), ID: "a", Type: ipc.TypeRTMP, App: "live", Stream: "first", Config: ipc.StreamConfig{IsAuthDisabled: true}}
	api := newChannelMediaServerAPI(t, local)
	api.uc.Conf = &conf.Bootstrap{LegacyAPI: conf.LegacyAPI{Enabled: true, PublicURL: "https://public.example", PublicRTMP: 11935}}
	if err := api.uc.DB.Model(&sms.MediaServer{}).Where("id=?", "edge-loopback").Updates(map[string]any{"rtmp_publish_host": "2001:db8::1", "rtmp_publish_port": 1935}).Error; err != nil {
		t.Fatal(err)
	}
	for _, ch := range []*ipc.Channel{
		{ID: "b", Type: ipc.TypeRTMP, App: "other", Stream: "second"},
		{ID: "c", Type: ipc.TypeRTMP, App: "live", Stream: "third", Config: ipc.StreamConfig{MediaServerID: "edge-loopback", IsAuthDisabled: true}},
	} {
		ch.CreatedAt = local.CreatedAt
		if err := api.uc.DB.Create(ch).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query      string
		page, size int
		total      int64
		want       []string
	}{
		{"", 2, 1, 3, []string{"b"}},
		{"?app=live", 1, 2, 2, []string{"a", "c"}},
		{"?app=live", 2, 1, 2, []string{"c"}},
		{"?app=live", 3, 1, 2, nil},
		{"?status=STOPPED", 3, 1, 3, []string{"c"}},
		{"?stream=third&media_server_id=edge-loopback", 1, 1, 1, []string{"c"}},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("GET", "/stream_pushs"+tc.query, nil)
		ctx.Request.Header.Set("X-Forwarded-Host", "admin.example:15123")
		out, err := api.legacyList(ctx, &web.PagerFilter{Page: tc.page, Size: tc.size}, ipc.TypeRTMP)
		if err != nil {
			t.Fatal(err)
		}
		result := out.(gin.H)
		items := result["items"].([]gin.H)
		if result["total"] != tc.total || len(items) != len(tc.want) {
			t.Fatalf("query %+v: total=%v, length=%d", tc, result["total"], len(items))
		}
		for i, id := range tc.want {
			if items[i]["id"] != id {
				t.Fatalf("item %d: got %v, expected %s", i, items[i]["id"], id)
			}
			want := map[string]string{"a": "rtmp://public.example:11935/live/first", "c": "rtmp://[2001:db8::1]:1935/live/third"}[id]
			if got := items[i]["push_addrs"].([]string); want != "" && (len(got) != 1 || got[0] != want) {
				t.Fatalf("item %s: expected %s", id, want)
			}
		}
	}
}

func channelMediaServerContext(t *testing.T, channelID string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("PUT", "/channels/"+channelID+"/media_server", nil)
	ctx.Params = gin.Params{{Key: "id", Value: channelID}}
	return ctx
}

func TestEditChannelMediaServerOnlyUpdatesBinding(t *testing.T) {
	channel := &ipc.Channel{
		ID: "GBC_media_binding", DeviceID: "34020000002000000001", ChannelID: "34020000001320000001",
		Name: "Front Gate", Type: ipc.TypeGB28181, IsOnline: true,
		Config: ipc.StreamConfig{MediaServerID: "local"},
	}
	api := newChannelMediaServerAPI(t, channel)

	out, err := api.editChannelMediaServer(channelMediaServerContext(t, channel.ID), &editChannelMediaServerInput{MediaServerID: " edge-zlm-1 "})
	if err != nil {
		t.Fatalf("edit media server: %v", err)
	}
	updated, ok := out.(*ipc.Channel)
	if !ok {
		t.Fatalf("response type = %T, want *ipc.Channel", out)
	}
	if updated.Config.MediaServerID != "edge-zlm-1" {
		t.Fatalf("media server = %q, want edge-zlm-1", updated.Config.MediaServerID)
	}
	if updated.Name != channel.Name || updated.ChannelID != channel.ChannelID || !updated.IsOnline {
		t.Fatalf("unrelated channel fields changed: %+v", updated)
	}
}

func TestEditChannelMediaServerRejectsActiveSession(t *testing.T) {
	channel := &ipc.Channel{
		ID: "GBC_media_active", DeviceID: "34020000002000000001", ChannelID: "34020000001320000002",
		Type: ipc.TypeGB28181, IsPlaying: true, Config: ipc.StreamConfig{MediaServerID: "local"},
	}
	api := newChannelMediaServerAPI(t, channel)
	if _, err := api.editChannelMediaServer(channelMediaServerContext(t, channel.ID), &editChannelMediaServerInput{MediaServerID: "edge-zlm-1"}); err == nil {
		t.Fatal("active media session accepted binding change")
	}
	unchanged, err := api.ipc.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Config.MediaServerID != "local" {
		t.Fatalf("rejected edit changed media server to %q", unchanged.Config.MediaServerID)
	}
}

func TestEditChannelMediaServerRechecksActiveSessionInsideProtocolLock(t *testing.T) {
	channel := &ipc.Channel{
		ID: "GBC_media_race", DeviceID: "34020000002000000001", ChannelID: "34020000001320000003",
		Type: ipc.TypeGB28181, Config: ipc.StreamConfig{MediaServerID: "local"},
	}
	api := newChannelMediaServerAPI(t, channel)
	api.channelMediaBindingCoordinator = channelMediaBindingCoordinatorStub{beforeUnlock: func() {
		if _, err := api.ipc.EditChannelPlaying(t.Context(), channel.ID, true); err != nil {
			t.Fatal(err)
		}
	}}

	if _, err := api.editChannelMediaServer(channelMediaServerContext(t, channel.ID), &editChannelMediaServerInput{MediaServerID: "edge-zlm-1"}); err == nil {
		t.Fatal("binding change did not recheck the active media session after acquiring the protocol lock")
	}
	unchanged, err := api.ipc.GetChannel(t.Context(), channel.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Config.MediaServerID != "local" {
		t.Fatalf("rejected concurrent edit changed media server to %q", unchanged.Config.MediaServerID)
	}
}

func TestONVIFPlaybackAndStatusUseBoundNode(t *testing.T) {
	ch := &ipc.Channel{ID: "prCamera", Type: ipc.TypeOnvif, Config: ipc.StreamConfig{MediaServerID: " missing-edge "}}
	api := newChannelMediaServerAPI(t, ch)
	if key, ok := liveChannelStream(ch); !ok || key.node != "missing-edge" || key.app != "live" || key.stream != ch.ID {
		t.Errorf("unexpected live key %+v", key)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/channels/"+ch.ID+"/play", nil)
	ctx.Params = gin.Params{{Key: "id", Value: ch.ID}}
	_, want := api.uc.SMSAPI.smsCore.GetMediaServer(t.Context(), "missing-edge")
	if _, err := api.play(ctx, nil); err == nil || want == nil || err.Error() != want.Error() {
		t.Fatalf("play error = %v, want missing bound node error %v", err, want)
	}
}

func TestONVIFWebhookFollowsChannelBinding(t *testing.T) {
	ch := &ipc.Channel{ID: "prCamera", Type: ipc.TypeOnvif}
	api := newChannelMediaServerAPI(t, ch)
	api.uc.Conf = new(conf.Bootstrap)
	api.uc.Conf.Server.Recording.Disabled = true
	protocol := new(mediaAwareProtocol)
	lifecycle := new(capturingGBMediaLifecycle)
	w := WebHookAPI{ipcCore: api.ipc, uc: api.uc, log: slog.Default(), gbs: lifecycle,
		protocols: map[string]ipc.Protocoler{ipc.TypeOnvif: protocol}}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/webhook", nil)
	checkPlaying := func(want bool) {
		t.Helper()
		row, err := api.ipc.GetChannel(t.Context(), ch.ID)
		if err != nil || row.IsPlaying != want {
			t.Fatalf("playing should be %t, err=%v", want, err)
		}
	}
	for _, test := range []struct{ binding, owner, other string }{{"", "local", "edge-zlm-1"}, {" edge-zlm-1 ", "edge-zlm-1", "local"}} {
		if _, err := api.ipc.EditChannelConfig(t.Context(), ch.ID, func(cfg *ipc.StreamConfig) { cfg.MediaServerID = test.binding }); err != nil {
			t.Fatal(err)
		}
		protocol.changed, protocol.notFound, lifecycle.events = nil, nil, nil
		for _, node := range []string{test.other, test.owner} {
			w.onPlay(c, &onPublishInput{MediaServerID: node, App: "live", Stream: ch.ID})
			checkPlaying(node == test.owner)
			w.onStreamNotFound(c, &onStreamNotFoundInput{MediaServerID: node, AppName: "live", StreamName: ch.ID})
			for _, active := range []bool{true, false} {
				w.onStreamChanged(c, &onStreamChangedInput{MediaServerID: node, App: "live", Stream: ch.ID, Regist: active})
			}
		}
		if len(protocol.changed) != 1 || protocol.changed[0] != test.owner || len(protocol.notFound) != 1 || protocol.notFound[0] != test.owner || len(lifecycle.events) != 2 {
			t.Fatalf("unexpected dispatch: %+v %+v", protocol, lifecycle.events)
		}
		for _, node := range []string{test.other, test.owner} {
			out, err := w.onStreamNoneReader(c, &onStreamNoneReaderInput{MediaServerID: node, App: "live", Stream: ch.ID})
			if err != nil || out.Close != (node == test.owner) {
				t.Fatalf("node %s: close=%t, err=%v", node, out.Close, err)
			}
			checkPlaying(node != test.owner)
		}
	}
}

func TestRTMPPublishResetRoute(t *testing.T) {
	ch := &ipc.Channel{ID: "mp7", Type: ipc.TypeRTMP, App: "push", Stream: "warehouse"}
	api := newChannelMediaServerAPI(t, ch)
	cfg := &conf.Bootstrap{}
	cfg.Server.RTMPSecret = "test-only-publish"
	api.uc.Conf = cfg
	if err := api.uc.DB.Model(&sms.MediaServer{}).Where("id=?", "local").Updates(map[string]any{"rtmp_publish_host": "publish.example", "rtmp_publish_port": 11935, "rtmps_publish_enabled": true, "rtmps_publish_port": 443}).Error; err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	registerGB28181(router, api, func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer test" {
			c.AbortWithStatus(401)
		}
	})
	reset := func(auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/channels/mp7/rtmp_key/reset", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req.Header.Set("Authorization", "Bearer test")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if reset(false).Code != 401 {
		t.Fatal("重置接口未保护")
	}
	resp := reset(true)
	if resp.Code != 200 || resp.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("重置请求失败", resp.Code)
	}
	saved, err := api.ipc.GetChannel(t.Context(), ch.ID)
	if err != nil || saved.RTMPKeyNonce == "" || strings.Contains(resp.Body.String(), saved.RTMPKeyNonce) || saved.Config.PushAddr != "" {
		t.Fatal("重置状态有误", err)
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("GET", "/stream_pushs", nil)
	out, err := api.legacyList(ctx, &web.PagerFilter{Page: 1, Size: 10}, ipc.TypeRTMP)
	if err != nil {
		t.Fatal(err)
	}
	items := out.(gin.H)["items"].([]gin.H)
	if len(items) != 1 || items[0]["id"] != ch.ID {
		t.Fatal("重置后的通道未出现在兼容列表")
	}
	list := items[0]["push_addrs"].([]string)
	if len(list) != 2 || !strings.HasPrefix(list[0], "rtmp://") || !strings.HasPrefix(list[1], "rtmps://") || !strings.Contains(resp.Body.String(), list[0]) || !strings.Contains(resp.Body.String(), list[1]) {
		t.Fatal("兼容接口与重置后的参数不一致")
	}
}
