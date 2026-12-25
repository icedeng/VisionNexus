package upgrader

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

func TestComponentSourceDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		status int
		want   error
	}{
		{"upgrader", 404, errNoIndex},
		{"compatibility", 404, errNoMatrix},
		{"gateway", 403, errSourceDenied},
		{"upgrader", 500, errSourceInvalid},
		{"gateway", 200, errNoIndex},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.status == 200 {
				if r.Method == "HEAD" {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("X-Oss-Ec", "0048-00000101")
				w.Header().Set("Content-Type", "image/png")
			}
			w.WriteHeader(tc.status)
		}))
		s := source{root: server.URL, client: server.Client(), channel: "beta"}
		_, err := s.componentFiles(t.Context(), tc.kind)
		server.Close()
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s %d: %v", tc.kind, tc.status, err)
		}
		if _, err = s.componentFiles(t.Context(), tc.kind); !errors.Is(err, errSourceConnect) {
			t.Fatalf("连接失败被误分类 %v", err)
		}
	}
	a := Agent{StateDir: t.TempDir()}
	for _, e := range []error{errNoIndex, errSourceConnect, cp.ErrSignature, errNoSignature, errNoMatrix} {
		if err := a.acceptComponentIndex(componentIndex{Kind: "upgrader", Error: e.Error()}); err != nil {
			t.Fatal(err)
		}
		item := Component{Component: "upgrader"}
		a.candidate(&item)
		if item.Error != e.Error() || item.CheckedAt != nil || item.ArtifactID != "" {
			t.Fatalf("检查失败状态错误 %+v", item)
		}
	}
	if componentCheckError("upstream body") == "upstream body" {
		t.Fatal("不应回显未知响应")
	}
}

func TestComponentPlanBoundApprovalAndReplay(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	pub, key, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	a := &Agent{Root: root, StateDir: root, LockPath: filepath.Join(root, "release.lock"), PublicKey: pub, Deployment: Deployment{Verified: true, Mode: "standalone", OS: "linux", Architecture: "amd64"}}
	old := BinaryVersion
	BinaryVersion = "v0.1.0"
	t.Cleanup(func() { BinaryVersion = old })
	dir := a.componentDir("upgrader")
	for _, path := range []string{dir, filepath.Join(root, "component-cache"), filepath.Join(root, "socket")} {
		if e = os.MkdirAll(path, 0700); e != nil {
			t.Fatal(e)
		}
	}
	reg := componentRegistration{HostID: "prod3", InstanceID: "upgrader", Component: "upgrader", Admins: []string{"admin"}, DeploymentHash: a.deploymentHash(), ExecutorSHA: runningDigest(), Binary: "/srv/visionnexus/visionnexus-upgrader", Unit: "visionnexus-prod3-upgrader.service"}
	if e = atomicJSON(filepath.Join(dir, "registration.json"), reg); e != nil {
		t.Fatal(e)
	}
	refresh := func() {
		t.Helper()
		if err := atomicJSON(filepath.Join(dir, "heartbeat.json"), executorHeartbeat{ExecutorVersion, reg.ExecutorSHA, fileDigest(filepath.Join(dir, "registration.json")), time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	p := DefaultPolicy()
	p.Source = "official"
	p.Version = 7
	probe := Probe{Target: Target{Version: "v1.0.0", Build: "current", Mode: "standalone", OS: "linux", Architecture: "amd64"}, PolicyVersion: p.Version, ComponentPolicy: &p, PolicyHash: hashValue(p), Activity: Activity{Known: true}}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(`{"version":"v1.0.0","git_hash":"current"}`))
		case "/web/":
			_, _ = w.Write([]byte("<html>"))
		case "/app/upgrade/probe":
			_ = json.NewEncoder(w).Encode(probe)
		default:
			w.WriteHeader(404)
		}
	}))
	defer app.Close()
	a.HealthURL = app.URL + "/health"
	art := storeTestComponent(t, a, key, "v1.0.1", false)
	now := time.Now().UTC()
	sign := func(v any) signedIndex {
		data, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return signedIndex{Raw: data, Signature: ed25519.Sign(key, data)}
	}
	idx := cp.Index{Product: "visionnexus", Component: "upgrader", Channel: p.Channel, PublishedAt: now, ExpiresAt: now.Add(time.Hour), Sequence: 2, Releases: []cp.Artifact{art}}
	raw := sign(idx)
	combo := cp.Compatibility{Product: idx.Product, Channel: p.Channel, Sequence: 3, PublishedAt: now, ExpiresAt: idx.ExpiresAt, Indexes: map[string]cp.Reference{"upgrader": {Sequence: idx.Sequence, SHA256: Digest(raw.Raw)}}, Combinations: []map[string]string{{"platform": probe.Version, "upgrader": BinaryVersion}, {"platform": probe.Version, "upgrader": art.Version}}}
	value := componentIndex{Kind: idx.Component, Channel: p.Channel, PolicyVersion: p.Version, Index: raw, Compatibility: sign(combo)}
	if e = a.acceptComponentIndex(value); e != nil {
		t.Fatal(e)
	}
	combo.Sequence--
	value.Compatibility = sign(combo)
	if a.acceptComponentIndex(value) == nil {
		t.Fatal("接受了降序的兼容清单")
	}
	selection := ComponentRequest{Items: []ComponentSelection{{"upgrader", art.ID}}}
	ctx := t.Context()
	if _, e = a.createPlan(ctx, "other", selection, false); e == nil {
		t.Fatal("未授权管理员发起了自升级")
	}
	if _, e = a.createPlan(ctx, "admin", selection, true); e == nil {
		t.Fatal("代理允许自动安装")
	}
	rec, e := a.createPlan(ctx, "admin", selection, false)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.preflightRecord(ctx, &rec); e != nil {
		t.Fatal(e)
	}
	keyID := newID()
	if e = a.acceptRecord(ctx, &rec, keyID, rec.Plan.ComponentConfirm); e != nil {
		t.Fatal(e)
	}
	a.runNextComponent(ctx, now)
	stored, e := a.loadRecord(rec.Plan.ID)
	if e != nil || stored.Plan.Phase != "restarting" {
		t.Fatalf("未进入执行器交接阶段 %v %+v", e, stored.Plan)
	}
	body, _ := json.Marshal(rec.Plan.ComponentConfirm)
	repeat := func(actor, key string) int {
		req := httptest.NewRequest("POST", "/plans/"+rec.Plan.ID+"/execute", bytes.NewReader(body))
		req.Header.Set("X-Upgrade-Actor", actor)
		req.Header.Set("Idempotency-Key", key)
		code, _ := a.componentHTTP(req)
		return code
	}
	a.mu.Lock()
	if repeat("admin", keyID) != 202 || repeat("admin", newID()) != 409 || repeat("other", keyID) != 409 {
		t.Fatal("并发重试未区分授权与请求号")
	}
	a.mu.Unlock()
	if len(a.planRecords()) != 1 {
		t.Fatal("重复受理")
	}
	stored.Plan.Steps[0].To = "v9.0.0"
	if a.verifyRecord(ctx, &stored, true) == nil {
		t.Fatal("计划变更后授权仍可用")
	}
	if e = os.WriteFile(a.packagePath(art.SHA256), []byte("bad"), 0600); e != nil {
		t.Fatal(e)
	}
	if a.verifyRecord(ctx, &rec, true) == nil {
		t.Fatal("接受损坏的程序包")
	}
}
func TestComponentIntermediateCompatibility(t *testing.T) {
	state := map[string]string{"platform": "p", "upgrader": "a", "gateway": "g", "gateway_owner": "owner", "sightcore": "s", "sightcore-worker": "w"}
	steps := []ComponentStep{{Component: "gateway", From: "g", To: "g2"}, {Component: "upgrader", From: "a", To: "a2"}}
	core := []map[string]string{{"platform": "p", "upgrader": "a", "gateway": "g", "gateway_owner": "owner"}, {"platform": "p", "upgrader": "a2", "gateway": "g2", "gateway_owner": "owner"}}
	sight := []map[string]string{{"platform": "p", "upgrader": "a", "sightcore": "s", "sightcore-worker": "w"}, {"platform": "p", "upgrader": "a2", "sightcore": "s", "sightcore-worker": "w"}}
	if _, ok := orderSignedSteps(core, sight, state, steps); ok {
		t.Fatal("跳过未经核准的中间组合")
	}
	core = append(core, map[string]string{"platform": "p", "upgrader": "a2", "gateway": "g", "gateway_owner": "owner"})
	if order, ok := orderSignedSteps(core, sight, state, steps); !ok || order[0].Component != "upgrader" {
		t.Fatal("缺少代理前置步骤")
	}
	state["gateway_owner"] = "p"
	if _, ok := orderSignedSteps(core, sight, state, steps); ok {
		t.Fatal("同机平台代替了网关所属平台")
	}
}

func TestComponentExecutorSwitchAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, phase, final string
		calls              int
	}{
		{"success", "succeeded", "new", 2},
		{"rollback", "rolled_back", "old", 4},
		{"double-failure", "recovery_required", "old", 4},
		{"interrupted", "rolled_back", "old", 2},
		{"unrecognized", "recovery_required", "other", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			a := &Agent{StateDir: dir}
			write := func(name, data string) string {
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(data), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, 0750); err != nil {
					t.Fatal(err)
				}
				return path
			}
			target := write("agent", "old")
			backup := filepath.Join(dir, "backup")
			original := fileDigest(target)
			if err := restoreProgram(target, backup, original); err != nil {
				t.Fatal(err)
			}
			tmp := write("candidate", "new")
			candidate := fileDigest(tmp)
			if tc.name == "interrupted" || tc.name == "unrecognized" {
				tmp = ""
				if tc.name == "unrecognized" {
					write("agent", "other")
				} else {
					write("agent", "new")
				}
			}
			x := Executor{Agent: a, config: componentRegistration{Binary: target}}
			step := ComponentStep{InstanceID: "upgrader", Component: "upgrader", From: "v1.0.0", To: "v1.0.1", Phase: "restarting"}
			r := planRecord{Plan: ComponentPlan{ID: newID(), Actor: "admin", Steps: []ComponentStep{step}}, Proof: map[string]stepProof{"upgrader": {OriginalSHA: original, Artifact: cp.Artifact{Manifest: cp.Manifest{BinarySHA256: candidate}}}}}
			calls := 0
			x.switchAgent(&r, backup, tmp, func(action string) error {
				if action != []string{"stop", "start"}[calls%2] {
					t.Fatalf("启停次序异常 %s", action)
				}
				calls++
				return nil
			}, func(version, sha string) bool {
				if fileDigest(target) != sha {
					t.Fatal("实际程序摘要不匹配")
				}
				return tc.name == "success" || version == step.From && tc.name != "double-failure"
			})
			got, err := a.loadRecord(r.Plan.ID)
			if err != nil || got.Plan.Phase != tc.phase || calls != tc.calls || fileDigest(target) != Digest([]byte(tc.final)) || fileDigest(backup) != original {
				t.Fatalf("切换结果不符 %s %d %v", got.Plan.Phase, calls, err)
			}
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0750 {
				t.Fatal("程序权限发生变化")
			}
		})
	}
}
