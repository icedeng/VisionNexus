package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestAdminDatabaseStatus(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if _, err = data.NewVersionCore(db); err != nil {
		t.Fatal(err)
	}
	uc := &Usecase{DB: db, Conf: &conf.Bootstrap{}}
	uc.Conf.Server.Username = "admin"
	uc.Conf.Server.HTTP.JwtSecret = "test-session-key"
	r := gin.New()
	r.GET("/admin/database/status", strictOpenAdmin(uc), uc.databaseStatus)
	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/admin/database/status", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if request("").Code != 401 {
		t.Fatal("anonymous access")
	}
	token, err := web.NewToken(web.NewClaimsData().SetUsername("admin"), uc.Conf.Server.HTTP.JwtSecret, web.WithExpiresAt(time.Now().Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	for _, connected := range []bool{true, false} {
		if !connected {
			pool.Close()
		}
		w := request(token)
		var status databaseStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.Connected != connected || status.Driver != "sqlite" || status.MaxOpen != 1 || strings.Contains(w.Body.String(), "closed") {
			t.Fatal("unexpected status", w.Body.String())
		}
		if connected && status.SchemaVersion != data.SchemaVersion {
			t.Fatal("schema version missing")
		}
	}
}
