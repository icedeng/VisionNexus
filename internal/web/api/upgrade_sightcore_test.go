package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/glebarez/sqlite"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
)

func TestSightCoreReadOnlyInventory(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	store, err := sc.New(db, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var manifest, denied atomic.Bool
	token := "inventory-service"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("只允许服务凭据发起只读请求")
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/v1/identity":
			io.WriteString(w, `{"credential_id":"53eb8fc1-99b0-4116-8ee2-f3d1551732cd","scopes":["sources:read","sources:write","models:read","events:read"]}`)
		case "/v1/capabilities":
			if manifest.Load() {
				io.WriteString(w, `{"software_version":"0.2.0","contract_version":"v1","runtime_manifest_version":"v1"}`)
			} else {
				io.WriteString(w, `{"software_version":"0.1.0","contract_version":"v1","worker_deployment":{"remote_worker_enrollment":true}}`)
			}
		case "/v1/runtime-manifest":
			if denied.Load() {
				http.Error(w, "remote-private-detail", 403)
				return
			}
			io.WriteString(w, `{"instance_id":"ai-1","software_version":"0.2.0","build":"r2","contract_version":"v1","controller_protocol":"v2","schema_revision":"0005_event_recording","deployment":"compose","tasks_healthy":false,"worker":{"node_id":"w1","software_version":"0.1.0","build":"r1","protocol":"v1","runtime":"cpu","deployment":"remote"}}`)
		default:
			t.Error("不应访问其他接口")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	var uc Usecase
	uc.sightInventory.store = store
	if got := uc.sightComponents(ctx, true); len(got) != 0 || requests.Load() != 0 {
		t.Fatal("禁用状态不应访问服务")
	}
	in := sc.ConnectionWrite{BaseRevision: 1, Enabled: true, BaseURL: server.URL, ServiceToken: &token, LeaseSeconds: 120, RequestTimeoutSeconds: 5, UploadTimeoutSeconds: 60}
	cfg, err := store.Save(ctx, in, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if got := uc.sightComponents(ctx, false); len(got) != 1 || got[0].Version != "" || requests.Load() != 1 {
		t.Fatal("读取清单不应主动检查")
	}
	rows := uc.sightComponents(ctx, true)
	if len(rows) != 1 || rows[0].Version != "0.1.0" || requests.Load() != 3 {
		t.Fatalf("旧端应只读取身份与能力，不得据接入能力推断执行节点存在，got %+v", rows)
	}
	manifest.Store(true)
	rows = uc.sightComponents(ctx, true)
	if len(rows) != 2 || !strings.Contains(rows[0].Notes, "任务 异常 · 队列 未知") || rows[1].Owner != "ai-1" || len(rows[1].Blocked) < 2 {
		t.Fatalf("清单健康和协议状态不符，got %+v", rows)
	}
	for _, row := range rows {
		if row.ArtifactID != "" || len(row.Modes) > 0 || len(row.Blocked) == 0 {
			t.Error("只读清单不得授予安装权限")
		}
	}
	denied.Store(true)
	rows = uc.sightComponents(ctx, true)
	if len(rows) != 2 || rows[0].Version != "0.2.0" || !strings.Contains(rows[1].Error, "凭据") || strings.Contains(rows[1].Error, "remote-private-detail") {
		t.Fatal("请求被拒时保留上次快照并隐藏远端错误正文")
	}
	in.BaseRevision = cfg.Revision
	if _, err := store.Save(ctx, in, "admin"); err != nil {
		t.Fatal(err)
	}
	if got := uc.sightComponents(ctx, false); len(got) != 1 || got[0].Version != "" {
		t.Fatal("连接修订变化后不应复用旧快照")
	}
}
