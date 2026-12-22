package api

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestOverviewFullWindowAndResourceCounts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{"CREATE TABLE events (started_at datetime)", "CREATE TABLE channels (type text, is_online boolean, is_playing boolean)", "CREATE TABLE devices (is_online boolean)", "INSERT INTO devices VALUES (true),(false)", "INSERT INTO channels VALUES ('RTSP',false,false),('RTSP',true,true),('RTMP',true,false)"} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	end := time.Date(2026, 12, 22, 12, 30, 0, 0, time.Local)
	for _, age := range []time.Duration{25 * time.Hour, 24 * time.Hour, 23 * time.Hour, 22 * time.Hour, 3 * time.Hour, time.Minute, 0} {
		if err := db.Exec("INSERT INTO events VALUES (?)", end.Add(-age)).Error; err != nil {
			t.Fatal(err)
		}
	}
	values, err := eventBuckets(context.Background(), db, end)
	if err != nil || values != [12]int64{0: 2, 1: 1, 10: 1, 11: 1} {
		t.Fatalf("buckets %v: %v", values, err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/overview/resources", nil)
	res, err := (&Usecase{DB: db}).overviewResources(c, nil)
	if err != nil || res["devices"] != (OverviewCount{Total: 2, Online: 1}) || res["channels"] != (OverviewCount{3, 2, 1}) || res["protocols"].(map[string]OverviewCount)["RTSP"] != (OverviewCount{2, 1, 1}) {
		t.Fatalf("counts %v: %v", res, err)
	}
}
