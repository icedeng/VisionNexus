package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/transport"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestTransportAdminAccess(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	cfg := &conf.Bootstrap{}
	cfg.Server.Username = "dispatcher"
	cfg.Server.HTTP.JwtSecret = "test-only-transport"
	uc := &Usecase{Conf: cfg, UserAPI: NewUserAPI(cfg), DB: db}
	r := gin.New()
	closeService := mountTransport(r, uc)
	defer closeService()
	token, _ := web.NewToken(web.NewClaimsData().SetUsername("dispatcher"), cfg.Server.HTTP.JwtSecret, web.WithExpiresAt(time.Now().Add(time.Hour)))
	call := func(method, path string, admin bool, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/admin/transport/"+path, strings.NewReader(`{"request_id":"test","decision":"approve"}`))
		if admin {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	sim := "013000000012"
	path := "terminals/" + sim + "/review"
	if db.Create(&transport.Terminal{SIM: sim, Serial: "T"}).Error != nil || db.Create(&transport.Registration{SIM: sim, Serial: "T", RequestID: "test", State: "pending", Peer: "127.0.0.1", ExpiresAt: time.Now().Unix() + 100}).Error != nil {
		t.Fatal("初始化失败")
	}
	call("GET", "access-events", false, 401)
	call("POST", path, false, 401)
	call("POST", path, true, 204)
	call("POST", path, true, 409)
	if !strings.Contains(call("GET", "access-events?filter=review", true, 200), `"actor":"dispatcher"`) {
		t.Fatal("未记录审批人")
	}
	call("GET", "access-events?size=101", true, 400)
	call("POST", "terminals/"+sim+"/reset", true, 204)
	if strings.Count(call("GET", "access-events?filter=review", true, 200), `"actor":"dispatcher"`) != 2 {
		t.Fatal("未记录重置操作人")
	}
}
