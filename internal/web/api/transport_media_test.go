package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/recording/store/recordingdb"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestTransportRecording(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("需要 FFmpeg")
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if err = db.AutoMigrate(&recording.Recording{}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	core := recording.NewCore(recordingdb.NewDB(db), recording.WithConfig(&conf.ServerRecording{StorageDir: dir}))
	r := transportRecorder{core: core, cid: "jt-013000000012-1", seconds: 60}
	defer r.finish()
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 128, 96)), nil); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if _, err = r.write(t.Context(), buf.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	id, err := r.finish()
	if err != nil {
		t.Fatal(err)
	}
	row, err := core.GetRecording(t.Context(), id)
	if err != nil || row.CID != r.cid || row.Duration != 1 {
		t.Fatal(row, err)
	}
	path, err := core.RecordingFile(t.Context(), row)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("录像解码失败 %v %s", err, out)
	}
}

func TestTransportMediaAdmin(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	cfg := &conf.Bootstrap{}
	cfg.Server.Username = "dispatcher"
	cfg.Server.HTTP.JwtSecret = "test-media"
	uc := &Usecase{Conf: cfg, DB: db, UserAPI: NewUserAPI(cfg)}
	engine := gin.New()
	stop := mountTransport(engine, uc)
	defer stop()
	token, err := web.NewToken(web.NewClaimsData().SetUsername("dispatcher"), cfg.Server.HTTP.JwtSecret, web.WithExpiresAt(time.Now().Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path string, admin bool, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"channel":1}`))
		if admin {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s 返回 %d，期望 %d", method, w.Code, want)
		}
		return w.Body.Bytes()
	}
	const base = "/admin/transport/terminals/013000000012/"
	for _, path := range []string{"media", "catalog", "talk"} {
		call("POST", base+path, false, 401)
	}
	call("GET", base+"track?from=1&to=2", false, 401)
	call("GET", base+"track?from=1&to=2", true, 200)
	call("GET", base+"track?from=1&to=999999", true, 400)
	call("POST", base+"media", true, 400)
	call("POST", base+"catalog", true, 400)
	var res struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(call("POST", base+"talk", true, 200), &res); err != nil || res.Ticket == "" {
		t.Fatal("未取得对讲票据")
	}
	cfg.AdminSessionVersion = "rotated"
	call("GET", "/transport/talk?ticket="+res.Ticket, false, 401)
	cfg.AdminSessionVersion = ""
	call("GET", "/transport/talk?ticket="+res.Ticket, false, 401)
}
