//go:build unix

package upgrader

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 模拟已登记站点和 Docker CLI，仍执行真实备份、签名校验、环境替换与持久化。
type testSite struct {
	*Agent
	image   *string
	failure string
	frozen  *atomic.Bool
}

func (s testSite) inspect(ctx context.Context) (Site, error) {
	env, _ := os.ReadFile(filepath.Join(s.Root, ".env"))
	files, e := s.configFiles()
	if e != nil {
		return Site{}, e
	}
	site := Site{Config: files.digest(), Image: *s.image, Reference: "visionnexus-v1-service:v2.4.1-openapisnapshot1", Env: Digest(env), Database: "postgres", Schema: "0.0.41"}
	if s.failure == "health" && strings.Contains(string(env), "TAG=v2.5.0") {
		site.Dependencies = "changed"
	}
	if s.failure == "rollback-health" && s.frozen.Load() && !strings.Contains(string(env), "TAG=v2.5.0") {
		site.Config = "changed"
	}
	return site, nil
}
func (s testSite) canRollback(ctx context.Context, t *Task) error {
	if s.failure == "drift" {
		return errors.New("schema changed")
	}
	_, err := s.previousEnv(t)
	return err
}
func (s testSite) rollback(ctx context.Context, t *Task) error {
	b, e := s.previousEnv(t)
	if e != nil {
		return e
	}
	return s.applyDocker(ctx, t.TargetEnv, b)
}
func setupAgent(t *testing.T, failure string) (*Agent, Release, *string, *string) {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	m, b := testPackage(t, pub, priv)
	root := t.TempDir()
	for _, dir := range []string{"backups", "data/configs", "data/zlm-config"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".env", "docker-compose.yml", "postgres-init.sh", "data/configs/config.toml", "data/zlm-config/config.ini"} {
		content := "config"
		if name == ".env" {
			content = "VISIONNEXUS_SERVICE_IMAGE_TAG=v2.4.1-openapisnapshot1\nVISIONNEXUS_SCHEMA_GUARD=\nKEEP=unchanged\n"
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	version := "v2.4.1-openapisnapshot1"
	image := "sha256:" + strings.Repeat("b", 64)
	var stateMu sync.Mutex
	var frozen atomic.Bool
	policy := recordingPolicy()
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stateMu.Lock()
		defer stateMu.Unlock()
		build := "old"
		guard := ""
		if version == "v2.5.0" {
			build = "new"
			guard = "0.0.41"
		}
		switch r.URL.Path {
		case "/health":
			if failure == "health-build" {
				build = "different"
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"version": version, "git_hash": build})
		case "/web/":
			if failure == "web-404" || failure == "web-before-switch" && frozen.Load() {
				http.Error(w, "private response", http.StatusNotFound)
				return
			}
			if failure == "web-invalid" {
				_, _ = w.Write([]byte("private response"))
				return
			}
			_, _ = w.Write([]byte("<html>"))
		default:
			if failure == "probe-403" {
				http.Error(w, "private response", http.StatusForbidden)
				return
			}
			body, _ := io.ReadAll(r.Body)
			switch string(body) {
			case "release":
				frozen.Store(false)
			case "freeze":
				frozen.Store(true)
			}
			_ = json.NewEncoder(w).Encode(Probe{BackupKeep: 1, PolicyVersion: policy.Version, PolicyHash: hashValue(policy), Target: Target{Version: version, Build: build, OS: "linux", Architecture: "amd64", Mode: "standalone", Schema: "0.0.41", RequiredSchema: "0.0.41", Database: "postgres"}, Guard: guard, Activity: Activity{Known: true, Recordings: map[bool]int{true: 1}[failure == "recording"]}})
		}
	}))
	t.Cleanup(health.Close)
	a := &Agent{Root: root, StateDir: filepath.Join(root, "upgrader"), LockPath: filepath.Join(root, "release.lock"), PublicKey: pub, HealthURL: health.URL + "/health"}
	if err := a.Init(); err != nil {
		t.Fatal(err)
	}
	id := newID()
	dir, _ := packageDir(a.StateDir, id)
	_ = os.Mkdir(dir, 0700)
	if _, err := Extract(bytes.NewReader(b), dir, pub); err != nil {
		t.Fatal(err)
	}
	m.Format = 2
	m.Product = "visionnexus"
	m.Proof = Proof{Build: "new", ArtifactType: "service", MinAgentVersion: AgentVersion, Size: m.ImageSize, SHA256: m.ImageSHA256, KeyID: KeyID(pub), SchemaFrom: []string{"0.0.41"}, SchemaTo: "0.0.41", RollbackCompatible: true, NoAutoMigrate: true, PublishedAt: time.Now().Format(time.RFC3339), Impact: "application", Grade: "normal"}
	raw, _ := json.Marshal(m)
	_ = atomicWrite(filepath.Join(dir, "manifest.json"), raw)
	_ = atomicWrite(filepath.Join(dir, "manifest.sig"), ed25519.Sign(priv, raw))
	a.Deployment = Deployment{Verified: true, Mode: "standalone", Project: "test", Service: "visionnexus", Postgres: "postgres", OS: "linux", Architecture: "amd64", Backup: "postgres"}
	a.backend = testSite{a, &image, failure, &frozen}
	rel := Release{id, m}
	_ = atomicJSON(filepath.Join(dir, "release.json"), rel)
	loaded := false
	a.runner = func(ctx context.Context, in io.Reader, out io.Writer, args ...string) ([]byte, error) {
		stateMu.Lock()
		defer stateMu.Unlock()
		cmd := strings.Join(args, " ")
		switch {
		case strings.HasPrefix(cmd, "docker ps "):
			return []byte(strings.Repeat("d", 64)), nil
		case strings.Contains(cmd, "inspect --type container"):
			var info containerInfo
			info.ID = strings.Repeat("d", 64)
			info.State.Running = true
			info.State.Health.Status = "healthy"
			info.Config.Labels = map[string]string{"com.docker.compose.project": "test", "com.docker.compose.service": "postgres", "com.docker.compose.project.working_dir": root, "com.docker.compose.project.config_files": filepath.Join(root, "docker-compose.yml")}
			return json.Marshal(info)
		case strings.Contains(cmd, "info --format"):
			return []byte(root), nil
		case strings.Contains(cmd, "pg_dump"):
			if failure == "backup" {
				return nil, errors.New("backup failed")
			}
			_, _ = out.Write([]byte("backup"))
			return nil, nil

		case strings.Contains(cmd, "image inspect "+m.Image):
			if !loaded {
				return nil, errors.New("not found")
			}
			if args[len(args)-1] == "{{.Id}}" {
				return []byte(m.ImageID), nil
			}
			return []byte(m.ImageID + "|amd64|linux\n"), nil
		case strings.Contains(cmd, "load --input"):
			if failure == "import" {
				return nil, errors.New("import failed")
			}
			loaded = true
			return nil, nil
		case strings.Contains(cmd, "config --format json"):
			return []byte(`{"services":{"visionnexus":{"image":"visionnexus-v1-service:v2.5.0","environment":{"VISIONNEXUS_SCHEMA_GUARD":"0.0.41","VISIONNEXUS_DEPLOYMENT":"standalone","VISIONNEXUS_UPGRADER_SOCKET":"/app/upgrader/agent.sock"}}}}`), nil
		case strings.Contains(cmd, "compose"):
			env, _ := os.ReadFile(filepath.Join(root, ".env"))
			if strings.Contains(string(env), "TAG=v2.5.0") {
				image = m.ImageID
				version = m.Version
				if failure == "start" || failure == "rollback" || failure == "rollback-health" || failure == "drift" {
					return nil, errors.New("start failed")
				}
			} else {
				if failure == "rollback" {
					return nil, errors.New("rollback failed")
				}
				version = "v2.4.1-openapisnapshot1"
				image = "sha256:" + strings.Repeat("b", 64)
			}
			return nil, nil

		default:
			return nil, nil
		}
	}
	return a, rel, &version, &image
}

func TestPruneOnlyExpiredUnreferencedOnlinePackages(t *testing.T) {
	a, offline, _, _ := setupAgent(t, "")
	now := time.Now().UTC()
	add := func(expiry time.Time) string {
		item := CatalogItem{Release: offline, Source: "official"}
		item.ID = newID()
		dir, _ := packageDir(a.StateDir, item.ID)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"image.tar", "manifest.json", "manifest.sig"} {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := atomicJSON(filepath.Join(dir, "release.json"), catalogRecord{item, expiry}); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	expired := add(now)
	task, plan, pending, fresh := add(now), add(now), add(now), add(now.Add(time.Hour))
	if err := a.save(&Task{ID: newID(), PackageID: task}, "failed", "保留记录"); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(a.StateDir, "plan.json"), Plan{PackageID: plan, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	a.tickets["pending"] = ticket{Preflight: Preflight{PackageID: pending, ExpiresAt: now.Add(time.Minute)}}
	a.pruneCache(now)
	for _, id := range []string{expired, offline.ID, task, plan, pending, fresh} {
		dir, _ := packageDir(a.StateDir, id)
		_, err := os.Stat(dir)
		if id == expired && !os.IsNotExist(err) || id != expired && err != nil {
			t.Fatalf("缓存保留状态不正确 %s: %v", id, err)
		}
	}
}

func TestCorruptTaskBlocksInstallAndRestart(t *testing.T) {
	a, _, _, _ := setupAgent(t, "")
	if err := os.WriteFile(filepath.Join(a.StateDir, "current.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Init(); err == nil {
		t.Fatal("corrupt task ignored on restart")
	}
	for _, endpoint := range []string{"/install", "/packages"} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, httptest.NewRequest("POST", endpoint, strings.NewReader(`{}`)))
		if w.Code != 409 {
			t.Fatalf("%s: corrupt task allowed action: %d", endpoint, w.Code)
		}
	}
}

func TestPreflightChecksAgentEndpoints(t *testing.T) {
	for failure, reason := range map[string]string{
		"web-404":      "管理端静态资源检查失败，HTTP 404",
		"web-invalid":  "未读取到有效的 HTML 首页",
		"health-build": "版本或构建不一致",
		"probe-403":    "应用探测接口检查失败，HTTP 403",
	} {
		t.Run(failure, func(t *testing.T) {
			a, rel, _, _ := setupAgent(t, failure)
			for _, auto := range []bool{false, true} {
				f, _ := a.preflight(t.Context(), rel.ID, "admin", auto)
				if f.ID != "" || len(f.Blocked) != 1 || !strings.Contains(f.Blocked[0], reason) || strings.Contains(f.Blocked[0], "private response") {
					t.Fatalf("auto=%v: 未正确阻止预检或泄露响应正文 %v", auto, f.Blocked)
				}
			}
		})
	}
}

func TestInstallBackupsHealthAndRollback(t *testing.T) {
	for _, failure := range []string{"", "backup", "import", "web-before-switch", "start", "health", "rollback", "rollback-health", "drift"} {
		t.Run(failure, func(t *testing.T) {
			a, rel, version, _ := setupAgent(t, failure)
			previous := savedBackup(t, a, "succeeded", 1)
			lock, err := a.lock()
			if err != nil {
				t.Fatal(err)
			}
			a.mu.Lock()
			f, _ := a.preflight(t.Context(), rel.ID, "admin", false)
			if len(f.Blocked) > 0 {
				t.Fatal(f.Blocked)
			}
			task := a.task(f, rel)
			a.install(task, rel, lock)
			got := a.readTask()
			want := "succeeded"
			switch failure {
			case "backup", "import", "web-before-switch":
				want = "failed"
			case "start", "health":
				want = "rolled_back"
			case "drift":
				want = "manual_recovery"
			case "rollback", "rollback-health":
				want = "rollback_failed"
			}
			_, statErr := os.Stat(filepath.Join(a.Root, "backups", previous.Backup))
			if want == "succeeded" && !errors.Is(statErr, os.ErrNotExist) || want != "succeeded" && statErr != nil {
				t.Fatalf("备份清理未按升级结果执行: %s %v", want, statErr)
			}
			if got.Phase != want {
				t.Fatalf("got %s want %s: %+v", got.Phase, want, got)
			}
			reason := map[string]string{
				"web-before-switch": "管理端静态资源检查失败，HTTP 404",
				"health":            "新版本健康检查失败，依赖服务与升级前不一致",
				"rollback":          "执行旧版本回退失败",
				"rollback-health":   "已执行回退，旧版本健康检查失败，配置或环境文件与预期不一致",
			}[failure]
			if !strings.Contains(got.Message, reason) || a.backend.(testSite).frozen.Load() {
				t.Fatalf("未记录具体原因或未解冻: %s", got.Message)
			}
			env, _ := os.ReadFile(filepath.Join(a.Root, ".env"))
			if !strings.Contains(string(env), "KEEP=unchanged") {
				t.Fatal("unrelated environment changed")
			}
			if failure != "" && failure != "rollback" && failure != "drift" && *version != "v2.4.1-openapisnapshot1" {
				t.Fatal("old service was not restored")
			}
			if failure == "" {
				if got.Backup == "" {
					t.Fatal("backup missing")
				}
				for _, name := range []string{".env", "config.tar.gz", "visionnexus.dump"} {
					if _, err := os.Stat(filepath.Join(a.Root, "backups", got.Backup, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func TestInstallLockAndRecovery(t *testing.T) {
	a, rel, _, _ := setupAgent(t, "")
	lock, err := a.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.lock(); err == nil {
		t.Fatal("concurrent release lock acquired")
	}
	unlock(lock)
	task := &Task{ID: newID(), Version: rel.Version, PackageID: rel.ID, Phase: "backing_up"}
	_ = a.save(task, "backing_up", "backup")
	if err := a.recoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if a.readTask().Phase != "failed" {
		t.Fatal("pre-install interruption not recorded")
	}
	f, _ := a.preflight(t.Context(), rel.ID, "admin", false)
	task = a.task(f, rel)
	lock, _ = a.lock()
	a.mu.Lock()
	a.install(task, rel, lock)
	_ = a.save(task, "checking", "interrupted")
	// 代理重启时，旧应用可能从未退出，不能依赖进程重启自动清除冻结状态。
	frozen := a.backend.(testSite).frozen
	frozen.Store(true)
	if err := a.recoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	if a.readTask().Phase != "rolled_back" || frozen.Load() {
		t.Fatal("post-switch interruption not rolled back")
	}
}

func TestConfirmationAndRecoveryByRequestKey(t *testing.T) {
	a, rel, _, _ := setupAgent(t, "")
	key := newID()
	call := func(method, path string, in Installation, want int) []byte {
		t.Helper()
		b, _ := json.Marshal(in)
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("X-Upgrade-Actor", "admin")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	in := Installation{PackageID: rel.ID}
	var pf Preflight
	check := func() {
		t.Helper()
		if json.Unmarshal(call("POST", "/preflight", in, 200), &pf) != nil || pf.ID == "" {
			t.Fatal(pf.Blocked)
		}
		in.PreflightID = pf.ID
	}
	check()
	if err := os.WriteFile(filepath.Join(a.Root, "data/configs/config.toml"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", "/installations", in, 409)
	if a.readTask() != nil {
		t.Fatal("配置漂移却受理任务")
	}
	check()
	var first, retry Task
	var group sync.WaitGroup
	for _, result := range []*Task{&first, &retry} {
		group.Go(func() {
			b, _ := json.Marshal(in)
			req := httptest.NewRequest("POST", "/installations", bytes.NewReader(b))
			req.Header.Set("X-Upgrade-Actor", "admin")
			req.Header.Set("Idempotency-Key", key)
			w := httptest.NewRecorder()
			a.ServeHTTP(w, req)
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), result) != nil {
				t.Errorf("并发提交未返回原任务 %d", w.Code)
			}
		})
	}
	group.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	if first.ID == "" || retry.ID != first.ID || a.readTask().Phase != "succeeded" {
		t.Fatal("重复请求未返回原任务")
	}
	in.PreflightID = newID()
	call("POST", "/installations", in, 409)
	var page TaskPage
	_ = json.Unmarshal(call("GET", "/tasks", in, 200), &page)
	if page.Total != 1 || page.Items[0].ID != first.ID {
		t.Fatal("无法按请求标识找回任务")
	}
}
func TestScheduleSkipsRecordingOnceAcrossMidnight(t *testing.T) {
	a, rel, _, _ := setupAgent(t, "recording")
	p := recordingPolicy()
	plan := Plan{Policy: p, PackageID: rel.ID, ExpiresAt: time.Now().Add(72 * time.Hour), Digest: rel.SHA256, ArchiveSHA256: Digest([]byte("archive"))}
	if err := atomicJSON(filepath.Join(a.StateDir, "plan.json"), plan); err != nil {
		t.Fatal(err)
	}
	loc, _ := time.LoadLocation(p.Zone)
	now := time.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day(), 23, 30, 0, 0, loc)
	a.schedule(t.Context(), start)
	a.schedule(t.Context(), start.Add(time.Hour))
	tasks, err := a.history()
	if err != nil || len(tasks) != 1 || tasks[0].Phase != "skipped" || !strings.Contains(tasks[0].Message, "录像") {
		t.Fatal(tasks, err)
	}
}

func recordingPolicy() Policy {
	p := DefaultPolicy()
	p.Source = "official"
	p.Actor = "admin"
	p.Version = 9
	p.AutoInstall = true
	p.AutoCheck = true
	p.AutoDownload = true
	p.Start = "23:00"
	p.End = "03:00"
	return p
}
