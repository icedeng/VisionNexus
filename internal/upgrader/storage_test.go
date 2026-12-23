//go:build unix

package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoragePolicyOffline(t *testing.T) {
	dir := t.TempDir()
	c := NewCenter(dir, "", nil)
	c.state.Policy.Source, c.state.Policy.AutoCheck, c.state.Policy.AutoDownload = "official", true, true
	for _, invalid := range []StoragePolicy{{BackupKeep: -1}, {ImageKeep: 101}, {PackageKeep: -1}, {HistoryKeep: 10001}} {
		if c.SetStoragePolicy(t.Context(), StoragePolicyInput{Storage: &invalid}, "admin") == nil {
			t.Fatal("接受无效策略")
		}
	}
	s := StoragePolicy{BackupKeep: 3, PackageKeep: 3, ImageKeep: 2, HistoryKeep: 100}
	input := StoragePolicyInput{Storage: &s}
	if err := c.SetStoragePolicy(t.Context(), input, "admin"); err != nil {
		t.Fatal(err)
	}
	if c.SetStoragePolicy(t.Context(), input, "admin") == nil {
		t.Fatal("接受过期版本")
	}
	c = NewCenter(dir, "", nil)
	var probe Probe
	c.Authorize(&probe)
	if probe.Storage == nil || *probe.Storage != s || probe.BackupKeep != 3 || probe.PolicyVersion != 1 || !c.Policy().AutoDownload || c.Policy().installPolicy().Storage != nil {
		t.Fatalf("策略持久化或兼容性异常 %+v", probe)
	}
}

type storageSite struct{ *Agent }

func (s storageSite) inspect(context.Context) (Site, error) {
	return Site{Database: "sqlite", Schema: "0.0.41"}, nil
}

func TestStorageCleanup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := Probe{Target: Target{Mode: "native", OS: "linux", Architecture: "arm64", Version: "v1.0.1-beta.6", Build: "test", Database: "sqlite", Schema: "0.0.41", RequiredSchema: "0.0.41"}, Storage: &StoragePolicy{BackupKeep: 1, HistoryKeep: 1}, PolicyVersion: 2}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(p) }))
	defer srv.Close()
	a := &Agent{Root: root, StateDir: filepath.Join(root, "upgrader"), LockPath: filepath.Join(root, "release.lock"), HealthURL: srv.URL + "/health"}
	if err := a.Init(); err != nil {
		t.Fatal(err)
	}
	a.backend = storageSite{a}
	a.Deployment = Deployment{Verified: true, Mode: p.Mode, OS: p.OS, Architecture: p.Architecture, Backup: p.Database}
	old := savedBackup(t, a, "succeeded", 4)
	rolled := savedBackup(t, a, "rolled_back", 3)
	current := savedBackup(t, a, "succeeded", 2)
	request := func(path, actor, token string, want int) []byte {
		t.Helper()
		method := "GET"
		if token != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(`{"token":"`+token+`"}`))
		r.Header.Set("X-Upgrade-Actor", actor)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	preview := func() StorageReport {
		t.Helper()
		var report StorageReport
		if err := json.Unmarshal(request("/storage", "admin", "", 200), &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	report := preview()
	if report.Backups.Removable != 1 || report.History.Removable != 1 || report.Backups.Count != 3 || report.Token == "" {
		t.Fatalf("预览异常 %+v", report)
	}
	request("/storage/cleanup", "other", report.Token, 409)
	a.storagePreview.until = time.Now().Add(-time.Second)
	request("/storage/cleanup", "admin", report.Token, 409)
	report = preview()
	a.storagePreview.digest = "stale"
	request("/storage/cleanup", "admin", report.Token, 409)
	path := func(task Task) string { return filepath.Join(root, "backups", task.Backup) }
	if _, err := os.Stat(path(old)); err != nil {
		t.Fatal(err)
	}
	report = preview()
	request("/storage/cleanup", "admin", report.Token, 200)
	request("/storage/cleanup", "admin", report.Token, 409)
	if _, err := os.Stat(path(old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("超限备份仍存在")
	}
	for _, task := range []Task{rolled, current} {
		if _, err := os.Stat(path(task)); err != nil {
			t.Fatal(err)
		}
	}
	report = preview()
	if report.LastCleanup == nil || report.LastCleanup.Removed != 2 || report.Token != "" {
		t.Fatalf("清理结果异常 %+v", report)
	}
	var page TaskPage
	if json.Unmarshal(request("/tasks", "admin", "", 200), &page) != nil || page.Total != 2 || page.Items[0].ID != current.ID {
		t.Fatal("历史列表异常")
	}
	next := savedBackup(t, a, "succeeded", 1)
	next.Version = p.Version
	next.Build = p.Build
	if err := a.save(&next, "succeeded", "ok"); err != nil {
		t.Fatal(err)
	}
	if a.autoCleanup(old.ID, p) == nil {
		t.Fatal("未验证成功任务")
	}
	if err := a.autoCleanup(next.ID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path(current)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("未自动清理")
	}
	savedBackup(t, a, "manual_recovery", 0)
	request("/storage", "admin", "", 409)
}

func TestStorageHistoricalPackage(t *testing.T) {
	a, rel, _, _ := setupAgent(t, "")
	dir, _ := packageDir(a.StateDir, rel.ID)
	item := CatalogItem{Release: rel, Source: "official"}
	write := func(dir string, item CatalogItem) {
		t.Helper()
		if err := atomicJSON(filepath.Join(dir, "release.json"), catalogRecord{CatalogItem: item}); err != nil {
			t.Fatal(err)
		}
	}
	newer := item
	newer.Version = "v2.6.0"
	newer.ID = newID()
	other, _ := packageDir(a.StateDir, newer.ID)
	if err := os.CopyFS(other, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	write(other, newer)
	plan := func(want int) {
		t.Helper()
		p := storagePlan{Target: Target{Version: "v2.7.0", OS: "linux", Architecture: "amd64", Mode: "standalone"}, Policy: StoragePolicy{PackageKeep: 1}}
		if _, err := a.planPackages(&p, nil); err != nil || len(p.Packages) != want || want == 1 && p.Packages[0].ID != rel.ID {
			t.Fatalf("发布包预览异常 %+v %v", p.Report, err)
		}
	}
	plan(0)
	write(dir, item)
	a.tickets["active"] = ticket{Preflight: Preflight{PackageID: item.ID, ExpiresAt: time.Now().Add(time.Hour)}}
	plan(0)
	delete(a.tickets, "active")
	plan(1)
	mismatch := item
	mismatch.Version = "v2.3.0"
	write(dir, mismatch)
	if a.removePackage(mismatch) == nil {
		t.Fatal("签名不符的包被删除")
	}
	write(dir, item)
	if err := a.removePackage(item); err != nil {
		t.Fatal(err)
	}
	plan(0)
}
