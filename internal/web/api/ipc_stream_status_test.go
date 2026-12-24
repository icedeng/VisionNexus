package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

type liveListDriver struct {
	sms.Driver
	closed *zlm.CloseStreamsRequest
	media  []zlm.MediaItem
}

func (d *liveListDriver) GetMediaList(context.Context, *sms.MediaServer) (*zlm.GetMediaListResponse, error) {
	if d.media != nil {
		return &zlm.GetMediaListResponse{Data: d.media}, nil
	}
	return &zlm.GetMediaListResponse{Data: []zlm.MediaItem{
		{App: "live", Stream: "gate", Schema: "rtsp", TotalReaderCount: 2, IsRecordingMP4: true},
		{App: "live", Stream: "gate", Schema: "rtmp", TotalReaderCount: 2, AliveSecond: 35},
	}}, nil
}

func TestActiveStreamGBVersionAndIdleDelay(t *testing.T) {
	ch := &ipc.Channel{ID: "ch1", DID: "dev1", Type: ipc.TypeGB28181, Ext: ipc.DeviceExt{GBVersion: "2011", RecordMode: "none"}}
	a := newChannelMediaServerAPI(t, ch)
	if err := a.uc.DB.Create(&ipc.Device{ID: ch.DID, Ext: ipc.DeviceExt{GBManualVersion: "3.0", GBDeclaredVersion: "2.0"}}).Error; err != nil {
		t.Fatal(err)
	}
	core := a.uc.SMSAPI.smsCore
	hook := WebHookAPI{uc: a.uc}
	report := &onFlowReportInput{App: "rtp", Stream: ch.ID, Player: true}
	if _, err := hook.onFlowReport(nil, report); err != nil {
		t.Fatal(err)
	}
	if err := core.SetStreamNoneReaderDelay(60); err != nil {
		t.Fatal(err)
	}
	driver := &liveListDriver{media: []zlm.MediaItem{{App: "rtp", Stream: ch.ID, AliveSecond: 3600}}}
	core.RegisterDriver(sms.ProtocolZLMediaKit, driver)
	r := gin.New()
	registerGB28181(r, a)
	check := func(countdown bool) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/channels/active-streams", nil))
		var page struct{ Items []activeStream }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].GBVersionYear != "2022" {
			t.Fatal(w.Code, w.Body)
		}
		if remaining := page.Items[0].AutoStopSeconds; (countdown && (remaining < 175 || remaining > 180)) || (!countdown && remaining != 0) {
			t.Fatal(w.Body)
		}
	}
	check(true)
	driver.media[0].ReaderCount = 1
	check(false)
	driver.media[0].ReaderCount, driver.media[0].IsRecordingMP4 = 0, true
	check(false)
	driver.media[0].IsRecordingMP4 = false
	core.ObserveStreamIdle("local", "", "rtp", ch.ID, false)
	check(false)
}

func (d *liveListDriver) CloseStreams(_ context.Context, _ *sms.MediaServer, req *zlm.CloseStreamsRequest) (*zlm.CloseStreamsResponse, error) {
	d.closed = req
	return nil, errors.New("unavailable")
}

func TestActiveStreamStopUsesSameSourceAndReportsFailure(t *testing.T) {
	ch := &ipc.Channel{ID: "sp01", DID: "unit", Type: ipc.TypeRTSP, Stream: "gate", ChannelID: "34020000001320000001",
		Config: ipc.StreamConfig{MediaServerID: "edge-zlm-1", SourceURL: "private-source"}}
	a := newChannelMediaServerAPI(t, ch)
	if err := a.uc.DB.Create(&ipc.Device{ID: ch.DID, DeviceID: "34020000001320000002", Name: "gate camera"}).Error; err != nil {
		t.Fatal(err)
	}
	driver := &liveListDriver{}
	a.uc.SMSAPI.smsCore.RegisterDriver(sms.ProtocolZLMediaKit, driver)
	a.uc.ConfigAPI = NewConfigAPI(a.uc.DB, &conf.Bootstrap{Sip: conf.SIP{ID: "34020000002000000001"}})
	r := gin.New()
	registerGB28181(r, a)
	request := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}
	w := request("GET", "/channels/active-streams")
	var page struct{ Items []activeStream }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Items) != 1 || strings.Contains(w.Body.String(), "private-source") {
		t.Fatalf("推流列表错误 %d %s", w.Code, w.Body)
	}
	row := page.Items[0]
	if row.DeviceName != "gate camera" || row.ID != ch.ID || row.Node != "edge-zlm-1" || row.Readers != 2 || row.AliveSeconds != 35 || row.RecordingStatus != "recording" {
		t.Fatal(row)
	}
	w = request("POST", "/channels/"+row.ID+"/stop")
	if w.Code < 400 || driver.closed == nil || driver.closed.App != "live" || driver.closed.Stream != row.Stream || driver.closed.Vhost != "__defaultVhost__" {
		t.Fatal(w.Code, driver.closed)
	}
	w = request("GET", "/gb28181/available-device-id")
	var code struct {
		ID string `json:"device_id"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &code) != nil || len(code.ID) != 20 || !strings.HasPrefix(code.ID, "34020000001320") || code.ID == ch.ChannelID || code.ID == row.DeviceID {
		t.Fatal(w.Code, w.Body)
	}
}

func TestChannelStreamStatusesUseLiveMediaPerNode(t *testing.T) {
	channels := []*ipc.Channel{
		{ID: "live", Type: ipc.TypeGB28181, IsPlaying: false},
		{ID: "history-only", Type: ipc.TypeGB28181, IsPlaying: true},
		{ID: "live", Type: ipc.TypeGB28181, Config: ipc.StreamConfig{MediaServerID: "other"}},
		{ID: "failed", Type: ipc.TypeGB28181, Config: ipc.StreamConfig{MediaServerID: "failed"}},
		{ID: "rtsp", Type: ipc.TypeRTSP, Stream: "source"},
		{ID: "unsupported", Type: "unsupported"},
	}
	var mu sync.Mutex
	calls := make(map[string]int)
	got := queryChannelStreamStatuses(t.Context(), channels, func(_ context.Context, node string) (*zlm.GetMediaListResponse, error) {
		mu.Lock()
		calls[node]++
		mu.Unlock()
		if node == "failed" {
			return nil, errors.New("node unavailable")
		}
		if node == "other" {
			return &zlm.GetMediaListResponse{}, nil
		}
		return &zlm.GetMediaListResponse{Data: []zlm.MediaItem{
			{App: "rtp", Stream: "live", Schema: "rtsp", ReaderCount: 0, IsRecordingMP4: true},
			{App: "rtp", Stream: "live", Schema: "rtmp"},
			{App: "rtp", Stream: "history-playback-history-only", IsRecordingMP4: true},
			{App: "rtp", Stream: "history-only", Vhost: "foreign", IsRecordingMP4: true},
			{App: "rtp", Stream: "history-download-history-only"},
			{App: "live", Stream: "source"},
		}}, nil
	})
	for i, want := range []string{"streaming", "idle", "idle", "unknown", "streaming", "unknown"} {
		if got[i].StreamStatus != want {
			t.Errorf("channel %d: got %s, want %s", i, got[i].StreamStatus, want)
		}
	}
	for i, want := range []string{"recording", "idle", "idle", "unknown", "idle", "unknown"} {
		if got[i].RecordingStatus != want {
			t.Errorf("channel %d: recording got %s, want %s", i, got[i].RecordingStatus, want)
		}
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 nodes, got %v", calls)
	}
	for node, count := range calls {
		if count != 1 {
			t.Errorf("node %s queried %d times", node, count)
		}
	}
	data, err := json.Marshal(got[0])
	var response map[string]any
	if err != nil || json.Unmarshal(data, &response) != nil || response["id"] != "live" || response["stream_status"] != "streaming" || response["is_playing"] != false {
		t.Fatalf("channel response is not backward compatible: %s, %v", data, err)
	}
}

func TestChannelStreamStatusCancellationAndMediaErrors(t *testing.T) {
	channel := &ipc.Channel{ID: "ch", Type: ipc.TypeGB28181}
	for _, response := range []*zlm.GetMediaListResponse{nil, {FixedHeader: zlm.FixedHeader{Code: -1}}} {
		got := queryChannelStreamStatuses(t.Context(), []*ipc.Channel{channel}, func(context.Context, string) (*zlm.GetMediaListResponse, error) { return response, nil })
		if got[0].StreamStatus != "unknown" {
			t.Fatal("failed media query reported idle")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	got := queryChannelStreamStatuses(ctx, []*ipc.Channel{channel}, func(ctx context.Context, _ string) (*zlm.GetMediaListResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if got[0].StreamStatus != "unknown" || ctx.Err() == nil {
		t.Fatal("cancelled query did not preserve unknown status")
	}
}
