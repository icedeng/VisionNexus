package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/ixugo/goddd/pkg/orm"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 仅实现转发会调用的写入。任何意外的存储操作都应该使测试失败。
type stubEventStorer struct {
	event.EventStorer
	addCount int
	saved    *event.Event
}

func (s *stubEventStorer) Create(_ context.Context, row *event.Event) error {
	s.saved = row
	s.addCount++
	return nil
}

type eventSink struct{ storage event.EventStorer }

func (s eventSink) Event() event.EventStorer { return s.storage }
func makeWebhookEngine(key string, storage *stubEventStorer) *gin.Engine {
	cfg := conf.DefaultConfig()
	cfg.Server.Webhook.RecvSecret = key
	r := gin.New()
	registerZLMWebhookAPI(r, WebHookAPI{log: slog.Default(), eventCore: event.NewCore(eventSink{storage}, nil), conf: &cfg})
	return r
}
func TestWebhookEventsDelivery(t *testing.T) {
	const valid = `{"cid":"cam001","did":"dev001","label":"car","score":0.9,"model":"yolov8"}`
	for _, sample := range []struct {
		name, query, header, body string
		status, writes            int
	}{
		{"WrongSecret", "?secret=wrong", "", "{}", 401, 0}, {"NoSecret", "", "", "{}", 401, 0},
		{"HeaderSecret", "", "sample", `{"cid":"cam001","label":"car","score":0.9}`, 200, 1},
		{"Forward_RecvSecret", "?secret=sample", "", valid, 200, 1}, {"Forward_WrongSecret", "?secret=wrong", "", valid, 401, 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			store := new(stubEventStorer)
			server := makeWebhookEngine("sample", store)
			req := httptest.NewRequest("POST", "/webhook/events"+sample.query, strings.NewReader(sample.body))
			req.Header.Set("Content-Type", "application/json")
			if sample.header != "" {
				req.Header.Set("Secret", sample.header)
			}
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			if rec.Code != sample.status || store.addCount != sample.writes {
				t.Fatalf("status %d writes %d", rec.Code, store.addCount)
			}
			if sample.writes == 1 && (store.saved.CID != "cam001" || store.saved.Label != "car" || store.saved.Score != 0.9) {
				t.Fatal("事件字段变化")
			}
		})
	}
}

func TestWebhookEventsRejectsUnsafeImagePath(t *testing.T) {
	ev := &stubEventStorer{}
	r := makeWebhookEngine("recv-secret", ev)
	body := []byte(`{"cid":"cam001","label":"person","score":0.8,"image_path":"../../outside.jpg"}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/webhook/events?secret=recv-secret", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || ev.addCount != 0 {
		t.Fatalf("status=%d addCount=%d body=%s", w.Code, ev.addCount, w.Body.String())
	}
}

func TestSaveEventSnapshotRejectsOversizeAndNonImage(t *testing.T) {
	oversized := strings.Repeat("A", base64.StdEncoding.EncodedLen(maxSnapshotBytes)+1)
	if _, err := saveEventSnapshot("cam", orm.Time{}, oversized); err == nil {
		t.Fatal("oversized snapshot accepted")
	}
	nonImage := base64.StdEncoding.EncodeToString([]byte("not an image"))
	if _, err := saveEventSnapshot("cam", orm.Time{}, nonImage); err == nil {
		t.Fatal("non-image snapshot accepted")
	}
	jpeg := base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xdb, 0x00, 0x43})
	if _, err := saveEventSnapshot("../cam", orm.Time{}, jpeg); err == nil {
		t.Fatal("unsafe camera id accepted")
	}
}

func TestWebhookEventsRejectsOldDetectionPayload(t *testing.T) {
	ev := &stubEventStorer{}
	r := makeWebhookEngine("recv-secret", ev)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/webhook/events?secret=recv-secret", strings.NewReader(`{"camera_id":"cam001","detections":[]}`))
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || ev.addCount != 0 {
		t.Fatalf("status=%d addCount=%d", w.Code, ev.addCount)
	}
}
