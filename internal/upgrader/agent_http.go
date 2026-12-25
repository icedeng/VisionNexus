package upgrader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CatalogItem struct {
	Release
	Source        string `json:"source"`
	ArchiveSHA256 string `json:"archive_sha256,omitempty"`
	BlockedReason string `json:"blocked_reason,omitempty"`
}

// 缓存期限只供代理回收空间，不作为安装授权。离线导入和旧记录没有期限。
type catalogRecord struct {
	CatalogItem
	CacheUntil time.Time `json:"cache_until,omitempty"`
}

func (a *Agent) savePackage(r *http.Request, item CatalogItem, created bool) (int, any) {
	dir, _ := packageDir(a.StateDir, item.ID)
	rec := catalogRecord{CatalogItem: item}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	source := r.Header.Get("X-Upgrade-Source")
	if !slices.Contains([]string{"official", "private", "github"}, source) {
		rec.Source = "offline"
	} else if created || item.Source != "offline" && item.Source != "" {
		expiry, err := time.Parse(time.RFC3339Nano, r.Header.Get("X-Upgrade-Expires"))
		if err != nil || !expiry.After(time.Now()) {
			return 409, map[string]string{"msg": "索引过期，请重新检查更新"}
		}
		rec.Source, rec.CacheUntil = source, expiry
	}
	if atomicJSON(filepath.Join(dir, "release.json"), rec) != nil {
		return 500, map[string]string{"msg": "保存发布包记录失败"}
	}
	return code, rec.CatalogItem
}

// 调用者持有 a.mu。无法核对任务或计划时保留全部缓存。
func (a *Agent) pruneCache(now time.Time) {
	if a.blocked() || a.componentBusy() {
		return
	}
	a.planMu.Lock()
	defer a.planMu.Unlock()
	tasks, err := a.history()
	if err != nil {
		return
	}
	keep := a.componentPlatformPackages()
	for _, task := range tasks {
		keep[task.PackageID] = true
	}
	if current := a.readTask(); current != nil {
		keep[current.PackageID] = true
	}
	for _, ticket := range a.tickets {
		if ticket.ExpiresAt.After(now) {
			keep[ticket.PackageID] = true
		}
	}
	var plan Plan
	if err := readJSON(filepath.Join(a.StateDir, "plan.json"), &plan); err == nil {
		if !idPattern.MatchString(plan.PackageID) || plan.ExpiresAt.IsZero() {
			return
		}
		if plan.ExpiresAt.After(now) {
			keep[plan.PackageID] = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return
	}
	for _, item := range a.catalog() {
		if keep[item.ID] || !slices.Contains([]string{"official", "private", "github"}, item.Source) {
			continue
		}
		dir, _ := packageDir(a.StateDir, item.ID)
		var rec catalogRecord
		if readJSON(filepath.Join(dir, "release.json"), &rec) != nil || rec.CacheUntil.IsZero() || rec.CacheUntil.After(now) {
			continue
		}
		// 仅删除代理自己的四个普通文件，不递归处理其他内容。
		files, err := os.ReadDir(dir)
		if err != nil || len(files) != 4 || !slices.EqualFunc(files, []string{"image.tar", "manifest.json", "manifest.sig", "release.json"}, func(f os.DirEntry, name string) bool {
			return f.Name() == name && f.Type().IsRegular()
		}) {
			continue
		}
		for _, name := range []string{"release.json", "image.tar", "manifest.json", "manifest.sig"} {
			if os.Remove(filepath.Join(dir, name)) != nil {
				break
			}
		}
		_ = os.Remove(dir)
	}
}

type Status struct {
	BinaryVersion   string        `json:"binary_version,omitempty"`
	BinaryBuild     string        `json:"build,omitempty"`
	BinarySHA256    string        `json:"binary_sha256,omitempty"`
	Capabilities    []string      `json:"capabilities,omitempty"`
	Service         string        `json:"service,omitempty"`
	DeploymentHash  string        `json:"deployment_hash,omitempty"`
	ManagedZLMFlow  bool          `json:"managed_zlm_flow,omitempty"`
	Available       bool          `json:"available"`
	Storage         bool          `json:"storage,omitempty"`
	BackupRetention bool          `json:"backup_retention,omitempty"`
	AgentVersion    string        `json:"agent_version"`
	Source          string        `json:"source"`
	Mode            string        `json:"mode"`
	OS              string        `json:"os"`
	Architecture    string        `json:"architecture"`
	Verified        bool          `json:"verified"`
	MaxUploadBytes  int64         `json:"max_upload_bytes" format:"int64"`
	Releases        []CatalogItem `json:"releases"`
	Task            *Task         `json:"task"`
}
type TaskPage struct {
	Items []Task `json:"items"`
	Total int    `json:"total"`
}
type Plan struct {
	Policy        Policy    `json:"policy"`
	PackageID     string    `json:"package_id"`
	ExpiresAt     time.Time `json:"expires_at"`
	Digest        string    `json:"digest"`
	ArchiveSHA256 string    `json:"archive_sha256"`
}

func readJSON(file string, v any) error {
	b, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, v)
}
func hashValue(v any) string { b, _ := json.Marshal(v); return Digest(b) }
func (a *Agent) catalog() []CatalogItem {
	items := []CatalogItem{}
	base := filepath.Join(a.StateDir, "catalog")
	entries, _ := os.ReadDir(base)
	for _, e := range entries {
		var item CatalogItem
		if !idPattern.MatchString(e.Name()) || !e.IsDir() || readJSON(filepath.Join(base, e.Name(), "release.json"), &item) != nil || item.ID != e.Name() {
			continue
		}
		if item.Source == "" {
			item.Source = "offline"
		}
		items = append(items, item)
	}
	return items
}
func (a *Agent) history() ([]Task, error) {
	base := filepath.Join(a.StateDir, "tasks")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	out := []Task{}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !idPattern.MatchString(id) {
			continue
		}
		var t Task
		if readJSON(filepath.Join(base, entry.Name()), &t) != nil || t.ID != id {
			return nil, errors.New("任务历史损坏，请运维核实")
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(x, y Task) int { return y.StartedAt.Compare(x.StartedAt) })
	return out, nil
}
func (a *Agent) upload(r *http.Request) (int, any) {
	fail := func(code int, msg string) (int, any) { return code, map[string]string{"msg": msg} }
	if r.ContentLength <= 0 || r.ContentLength > MaxUpload {
		return fail(413, "发布包为空或超过 2 GiB")
	}
	a.pruneCache(time.Now())
	if n, e := freeBytes(a.StateDir); e != nil || n < MaxImage+1<<30 {
		return fail(507, "升级暂存空间不足，至少需要 7 GiB")
	}
	id := newID()
	dir, _ := packageDir(a.StateDir, id)
	if os.Mkdir(dir, 0700) != nil {
		return fail(500, "创建发布暂存目录失败")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	h := sha256.New()
	input := &io.LimitedReader{R: r.Body, N: r.ContentLength}
	m, e := Extract(io.TeeReader(input, h), dir, a.PublicKey)
	if e != nil {
		return fail(400, e.Error())
	}
	if input.N != 0 {
		return fail(400, "发布包长度与声明不符")
	}
	archive := hex.EncodeToString(h.Sum(nil))
	if a.Deployment.Verified && (m.OS != a.Deployment.OS || m.Architecture != a.Deployment.Architecture || m.Format == 2 && m.ArtifactType != (Target{Mode: a.Deployment.Mode}).Artifact()) {
		return fail(409, "产物与登记的目标平台不匹配")
	}
	for _, item := range a.catalog() {
		if item.ImageSHA256 == m.ImageSHA256 && item.Format == m.Format {
			existing, _ := packageDir(a.StateDir, item.ID)
			if v, e := Verify(existing, a.PublicKey); e == nil && hashValue(v) == hashValue(m) {
				item.ArchiveSHA256 = archive
				return a.savePackage(r, item, false)
			}
			return fail(409, "已有相同产物，但签名元数据不同或缓存损坏")
		}
	}
	code, result := a.savePackage(r, CatalogItem{Release: Release{id, m}, ArchiveSHA256: archive}, true)
	keep = code == http.StatusCreated
	return code, result
}
func (a *Agent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	reply := func(code int, obj any) { w.WriteHeader(code); _ = json.NewEncoder(w).Encode(obj) }
	fail := func(code int, msg string) { reply(code, map[string]string{"msg": msg}) }
	actor := r.Header.Get("X-Upgrade-Actor")
	key := r.Header.Get("Idempotency-Key")
	path := r.URL.Path
	if path == "/components" || strings.HasPrefix(path, "/components/") || path == "/plans" || strings.HasPrefix(path, "/plans/") {
		reply(a.componentHTTP(r))
		return
	}
	if r.Method != "GET" && a.componentBusy() {
		fail(409, "组件升级进行中或需人工恢复")
		return
	}
	if (r.Method == "GET" && path == "/storage") || (r.Method == "POST" && path == "/storage/cleanup") {
		reply(a.storageRequest(r, actor))
		return
	}
	if r.Method == "GET" && path == "/status" {
		d := a.Deployment
		reply(200, Status{BinaryVersion: BinaryVersion, BinaryBuild: BinaryBuild, BinarySHA256: runningDigest(), Capabilities: agentCapabilities, Service: strings.TrimPrefix(d.Project+" / "+d.Service, " / "), DeploymentHash: a.deploymentHash(), Available: true, ManagedZLMFlow: d.Mode == "production" || d.Mode == "standalone", Storage: true, BackupRetention: true, AgentVersion: AgentVersion, Mode: d.Mode, Architecture: d.Architecture, OS: d.OS, Verified: d.Verified, MaxUploadBytes: MaxUpload, Source: "本平台签名发布库", Releases: a.catalog(), Task: a.readTask()})
		return
	}
	if r.Method == "GET" && (path == "/tasks" || strings.HasPrefix(path, "/tasks/")) {
		tasks, err := a.history()
		if err != nil {
			fail(500, err.Error())
			return
		}
		q := r.URL.Query()
		size, _ := strconv.Atoi(q.Get("size"))
		if size <= 0 || size > 100 {
			size = 20
		}
		page, _ := strconv.Atoi(q.Get("page"))
		if page < 1 || page > 1000000 {
			page = 1
		}
		from, _ := time.Parse(time.RFC3339, q.Get("from"))
		to, _ := time.Parse(time.RFC3339, q.Get("to"))
		res := TaskPage{Items: []Task{}}
		for _, t := range tasks {
			if t.HistoryPruned && key == "" {
				continue
			}
			if key != "" && (actor == "" || t.Actor != actor || t.KeyHash != Digest([]byte(key))) {
				continue
			}
			if path != "/tasks" {
				if path == "/tasks/"+t.ID {
					reply(200, t)
					return
				}
				continue
			}
			if t.StartedAt.Before(from) || !to.IsZero() && !t.StartedAt.Before(to) || q.Get("phase") != "" && q.Get("phase") != t.Phase {
				continue
			}
			if res.Total >= (page-1)*size && len(res.Items) < size {
				res.Items = append(res.Items, t)
			}
			res.Total++
		}
		if path != "/tasks" {
			fail(404, "未找到任务")
			return
		}
		reply(200, res)
		return
	}
	if r.Method != "POST" {
		fail(404, "接口不存在")
		return
	}
	if path == "/install" {
		fail(409, "格式 1 缺少结构证明，请通过升级中心重新预检")
		return
	}
	if path == "/plan" {
		if !a.mu.TryLock() {
			fail(409, "另有维护任务")
			return
		}
		defer a.mu.Unlock()
		if a.componentBusy() || a.reserved([]ComponentStep{{InstanceID: "platform"}}, "") {
			fail(409, "视频平台已在组件计划中")
			return
		}
		var plan Plan
		if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&plan) != nil || plan.Policy.Validate() != nil || !plan.Policy.AutoInstall || plan.Policy.Version < 1 || plan.Policy.Actor == "" || !idPattern.MatchString(plan.PackageID) || !digestPattern.MatchString(plan.Digest) || !digestPattern.MatchString(plan.ArchiveSHA256) || !plan.ExpiresAt.After(time.Now()) || !a.Deployment.Verified {
			fail(409, "调度不可用")
			return
		}
		a.planMu.Lock()
		defer a.planMu.Unlock()
		if atomicJSON(filepath.Join(a.StateDir, "plan.json"), plan) != nil {
			fail(500, "无法保存计划")
			return
		}
		reply(200, map[string]bool{"ok": true})
		return
	}
	var in Installation
	if path != "/packages" {
		if actor == "" && path != "/reuse" || json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || !idPattern.MatchString(in.PackageID) {
			fail(400, "身份或发布包编号无效")
			return
		}
		if path == "/installations" {
			if len(key) < 16 || len(key) > 128 {
				fail(400, "需要有效的 Idempotency-Key")
				return
			}
			a.acceptMu.Lock()
			defer a.acceptMu.Unlock()
			tasks, err := a.history()
			if err != nil {
				fail(409, err.Error())
				return
			}
			for _, t := range tasks {
				if t.Actor == actor && t.KeyHash == Digest([]byte(key)) {
					if t.RequestHash != hashValue(in) {
						fail(409, "相同请求标识绑定了不同的安装请求")
						return
					}
					reply(202, t)
					return
				}
			}
		}
	}
	if !a.mu.TryLock() {
		fail(409, "已有安装或上传正在进行")
		return
	}
	owned := true
	defer func() {
		if owned {
			a.mu.Unlock()
		}
	}()
	if a.blocked() || a.componentBusy() {
		fail(409, "有任务执行中或需人工恢复")
		return
	}
	switch path {
	case "/packages":
		reply(a.upload(r))
	case "/reuse":
		dir, _ := packageDir(a.StateDir, in.PackageID)
		var item CatalogItem
		m, err := Verify(dir, a.PublicKey)
		if err != nil || readJSON(filepath.Join(dir, "release.json"), &item) != nil ||
			item.ID != in.PackageID || hashValue(item.Manifest) != hashValue(m) || r.Header.Get("X-Upgrade-Source") == "" {
			fail(409, "缓存缺失或复验失败，请重新下载")
			return
		}
		reply(a.savePackage(r, item, false))
	case "/preflight":
		for id, f := range a.tickets {
			if time.Now().After(f.ExpiresAt) {
				delete(a.tickets, id)
			}
		}
		f, _ := a.preflight(r.Context(), in.PackageID, actor, false)
		if f.ID != "" {
			a.tickets[f.ID] = f
		}
		reply(200, f.Preflight)
	case "/installations":
		if a.reserved([]ComponentStep{{InstanceID: "platform"}}, "") {
			fail(409, "视频平台已有组件预约")
			return
		}
		f, ok := a.tickets[in.PreflightID]
		if !ok || f.Actor != actor || f.PackageID != in.PackageID {
			fail(409, "预检已失效或身份不匹配，请重新预检")
			return
		}
		delete(a.tickets, in.PreflightID)
		lock, err := a.lock()
		if err != nil {
			fail(409, "其他发布或备份正在执行")
			return
		}
		next, rel := a.preflight(r.Context(), in.PackageID, actor, false)
		if reason := f.changes(next); reason != "" {
			unlock(lock)
			fail(409, reason+"，请重新预检")
			return
		}
		if rel.ReplacesVersion != in.ReplacesVersion {
			unlock(lock)
			fail(409, "版本重编号需要单独核准来源版本")
			return
		}
		t := a.task(next, rel)
		t.KeyHash = Digest([]byte(key))
		t.RequestHash = hashValue(in)
		if a.save(t, "queued", "已确认安装") != nil {
			unlock(lock)
			fail(500, "无法写入任务记录")
			return
		}
		owned = false
		reply(202, t)
		go a.install(t, rel, lock)
	default:
		fail(404, "接口不存在")
	}
}
func (a *Agent) task(f ticket, rel Release) *Task {
	t := &Task{ID: newID(), PackageID: rel.ID, Version: rel.Version, PreviousVersion: f.Version, PreviousImage: f.Site.Image, StartedAt: time.Now().UTC()}
	t.TaskAudit = TaskAudit{Actor: f.Actor, Schema: f.Schema, Build: rel.Build, PreviousBuild: f.Build, Activity: f.Activity, SHA256: f.Digest, Before: f.Site, DeploymentHash: f.Deployment, Source: "offline"}
	for _, item := range a.catalog() {
		if item.ID == rel.ID {
			t.Source = item.Source
			break
		}
	}
	return t
}
func (a *Agent) authorized(t *Task, p Probe, now time.Time) bool {
	var plan Plan
	if readJSON(filepath.Join(a.StateDir, "plan.json"), &plan) != nil || !plan.Policy.AutoInstall || !p.AutoInstall || p.PolicyHash != hashValue(plan.Policy) || p.AuthorizedArchive == "" || p.AuthorizedArchive != plan.ArchiveSHA256 || p.PolicyVersion != t.PolicyVersion || plan.Policy.Version != t.PolicyVersion || plan.PackageID != t.PackageID || plan.Digest != t.SHA256 || !plan.ExpiresAt.After(now) {
		return false
	}
	start, end := plan.Policy.Window(now)
	return !now.Before(start) && end.Sub(now) >= 10*time.Minute && start.Format(time.DateOnly) == t.Window
}

// 仅撤销本次读到的计划，不覆盖并发提交的新授权。
func (a *Agent) retire(plan Plan) {
	a.planMu.Lock()
	defer a.planMu.Unlock()
	path := filepath.Join(a.StateDir, "plan.json")
	var saved Plan
	if readJSON(path, &saved) == nil && saved == plan {
		_ = os.Remove(path)
	}
}
func (a *Agent) Schedule(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var cleanup time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if !now.Before(cleanup) && a.mu.TryLock() {
				a.pruneCache(now)
				a.mu.Unlock()
				cleanup = now.Add(time.Hour)
			}
			if a.Deployment.Verified {
				a.schedule(ctx, now)
			}
		}
	}
}
func (a *Agent) schedule(ctx context.Context, now time.Time) {
	var plan Plan
	if readJSON(filepath.Join(a.StateDir, "plan.json"), &plan) != nil || !plan.Policy.AutoInstall || plan.Policy.Validate() != nil || !idPattern.MatchString(plan.PackageID) || !plan.ExpiresAt.After(now) {
		return
	}
	start, _ := plan.Policy.Window(now)
	if now.Before(start) || !a.mu.TryLock() {
		return
	}
	owned := true
	defer func() {
		if owned {
			a.mu.Unlock()
		}
	}()
	if a.blocked() || a.componentBusy() || a.reserved([]ComponentStep{{InstanceID: "platform"}}, "") {
		return
	}
	window := start.Format(time.DateOnly)
	tasks, err := a.history()
	if err != nil {
		return
	}
	for _, t := range tasks {
		if t.SHA256 == plan.Digest && t.Phase == "succeeded" {
			a.retire(plan)
			return
		}
		if t.SHA256 == plan.Digest && t.Window == window {
			return
		}
	}
	lock, err := a.lock()
	if err != nil {
		return
	}
	defer func() {
		if owned {
			unlock(lock)
		}
	}()
	f, rel := a.preflight(ctx, plan.PackageID, plan.Policy.Actor, true)
	t := a.task(f, rel)
	t.Window = window
	t.Source = plan.Policy.Source
	t.PolicyVersion = plan.Policy.Version
	t.SHA256 = plan.Digest
	t.PackageID = plan.PackageID
	p, err := a.probe(ctx, "read")
	if err == nil && (p.PolicyVersion != plan.Policy.Version || p.PolicyHash != hashValue(plan.Policy)) {
		a.retire(plan)
		_ = a.save(t, "skipped", "策略已暂停或授权变更，已取消旧计划")
		return
	}
	if len(f.Blocked) > 0 {
		_ = a.save(t, "skipped", strings.Join(f.Blocked, "，"))
		return
	}
	var item CatalogItem
	if err != nil || rel.SHA256 != plan.Digest || readJSON(filepath.Join(a.StateDir, "catalog", plan.PackageID, "release.json"), &item) != nil || item.ArchiveSHA256 != plan.ArchiveSHA256 || !a.authorized(t, p, time.Now()) {
		_ = a.save(t, "skipped", "维护时间不足、策略或目标已变更")
		return
	}
	if a.save(t, "queued", "维护策略已授权普通更新") != nil {
		return
	}
	owned = false
	go a.install(t, rel, lock)
}
