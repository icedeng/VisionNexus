package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

func TestSightCoreRejectsRetiredRelease(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&sc.Release{}, &sc.Binding{}); err != nil {
		t.Fatal(err)
	}
	bridge := sightCoreBridge{store: &sc.Store{DB: db}}
	r := gin.New()
	r.POST("/channels/:id/releases", bridge.release)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/channels/test/releases", strings.NewReader(`{"action":"restore_legacy"}`))
	req.Header.Set("Idempotency-Key", "c8e34776-3cdc-4033-96b7-b5d6e68a45fb")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unexpected status %d", w.Code)
	}
	for _, status := range []string{"pending", "waiting", "retrying"} {
		binding := sc.Binding{ChannelID: status, SourceID: status, Mode: "switching", Fence: true, Revision: 7}
		if err := db.Create(&binding).Error; err != nil {
			t.Fatal(err)
		}
		row := sc.Release{ID: status, ChannelID: status, SourceID: status, Action: "restore_legacy", Status: status}
		if status == "waiting" {
			row.OperationID = "old-operation"
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		bridge.advance(t.Context())
		if err := db.First(&row, "id = ?", status).Error; err != nil {
			t.Fatal(err)
		}
		if row.Status != "failed" || row.LastError != "UNSUPPORTED_ACTION" {
			t.Fatalf("unexpected result %+v", row)
		}
		if err := db.First(&binding, "channel_id = ?", status).Error; err != nil {
			t.Fatal(err)
		}
		if binding.Mode != "review_required" || !binding.Fence || binding.Revision != 7 {
			t.Fatalf("unexpected binding %+v", binding)
		}
	}
}
