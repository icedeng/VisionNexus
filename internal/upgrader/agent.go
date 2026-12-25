package upgrader

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

type execution interface {
	inspect(context.Context) (Site, error)
	backup(context.Context, *Task) error
	prepare(context.Context, *Task, Manifest, string) error
	switchVersion(context.Context, *Task, Manifest) error
	canRollback(context.Context, *Task) error
	rollback(context.Context, *Task) error
}

type Agent struct {
	observedAgent  *Status // 独立执行器从已核验的代理套接字获取
	Deployment     Deployment
	backend        execution
	token          string
	tickets        map[string]ticket
	storagePreview storageTicket

	Root, StateDir, LockPath string
	PublicKey                ed25519.PublicKey
	HealthURL                string
	mu                       sync.Mutex
	planMu                   sync.Mutex
	acceptMu                 sync.Mutex // 受理与查重串行，安装本身在后台执行
	// runner用于离线故障注入；生产始终使用exec.CommandContext，不运行shell。
	runner func(context.Context, io.Reader, io.Writer, ...string) ([]byte, error)
}

func active(phase string) bool {
	return phase == "queued" || phase == "validating" || phase == "backing_up" || phase == "importing" || phase == "installing" || phase == "checking" || phase == "rolling_back"
}

func (a *Agent) Init() error {
	for _, dir := range []string{a.StateDir, filepath.Join(a.Root, "backups"), filepath.Join(a.StateDir, "socket"), filepath.Join(a.StateDir, "catalog"), filepath.Join(a.StateDir, "tasks")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	a.backend = a
	a.tickets = make(map[string]ticket)
	if err := a.loadDeployment(); err != nil {
		return err
	}
	tokenPath := filepath.Join(a.StateDir, "socket", "probe.token")
	b, err := os.ReadFile(tokenPath)
	if errors.Is(err, os.ErrNotExist) {
		b = []byte(newID() + newID())
		err = atomicWrite(tokenPath, b)
	}
	if err != nil || !digestPattern.Match(b) {
		return errors.New("无法初始化升级探测凭据")
	}
	a.token = string(b)
	current, err := a.checkedTask()
	if err != nil {
		return err
	}
	// 任务文件先落盘。若进程在更新 current.json 之前中断，以同一任务的持久阶段为准。
	tasks, err := a.history()
	if err != nil {
		return err
	}
	for _, r := range a.planRecords() {
		if r.Plan.Phase == "restarting" || r.Plan.Phase == "verifying" || r.Plan.Phase == "recovery_required" {
			return nil
		}
	}
	for _, task := range tasks {
		if current != nil && task.ID == current.ID && task.UpdatedAt.After(current.UpdatedAt) {
			current = &task
			if err := atomicJSON(filepath.Join(a.StateDir, "current.json"), current); err != nil {
				return err
			}
		}
	}
	for _, task := range tasks {
		if current != nil && task.ID == current.ID || !active(task.Phase) && task.Phase != "manual_recovery" && task.Phase != "rollback_failed" {
			continue
		}
		if current != nil && (active(current.Phase) || current.Phase == "manual_recovery" || current.Phase == "rollback_failed") {
			return errors.New("存在多个未完成的任务，请人工核实")
		}
		current = &task
		if err := atomicJSON(filepath.Join(a.StateDir, "current.json"), current); err != nil {
			return err
		}
	}
	return a.recoverInterrupted()
}

func (a *Agent) checkedTask() (*Task, error) {
	b, err := os.ReadFile(filepath.Join(a.StateDir, "current.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t Task
	if json.Unmarshal(b, &t) != nil || !idPattern.MatchString(t.ID) || t.Phase == "" {
		return nil, errors.New("升级任务记录损坏，请人工检查，禁止继续安装")
	}
	return &t, nil
}

func (a *Agent) readTask() *Task {
	t, err := a.checkedTask()
	if err != nil {
		return &Task{Phase: "rollback_failed", Message: "升级记录无法读取，请联系运维，禁止继续安装"}
	}
	return t
}

func (a *Agent) save(t *Task, phase, message string) error {
	t.Phase, t.Message, t.UpdatedAt = phase, message, time.Now().UTC()
	t.Events = append(t.Events, TaskEvent{t.UpdatedAt, phase, message})
	if err := atomicJSON(filepath.Join(a.StateDir, "tasks", t.ID+".json"), t); err != nil {
		return err
	}
	return atomicJSON(filepath.Join(a.StateDir, "current.json"), t)
}

func (a *Agent) run(ctx context.Context, input io.Reader, output io.Writer, args ...string) ([]byte, error) {
	if a.runner != nil {
		return a.runner(ctx, input, output, args...)
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = a.Root
	for _, e := range os.Environ() {
		key := strings.ToUpper(e)
		if (args[0] == "psql" || args[0] == "pg_dump" || args[0] == "pg_restore") && strings.HasPrefix(key, "PG") {
			continue
		}
		if !strings.HasPrefix(key, "VISIONNEXUS_") && !strings.HasPrefix(key, "DB_") && !strings.HasPrefix(key, "COMPOSE_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Stdin = input
	// stdout只在pg_dump时直接落盘；错误输出不回传凭据或服务环境。
	if output != nil {
		cmd.Stdout = output
		err := cmd.Run()
		return nil, err
	}
	return cmd.Output()
}

func (a *Agent) docker(ctx context.Context, args ...string) ([]byte, error) {
	return a.run(ctx, nil, nil, append([]string{"docker"}, args...)...)
}
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

type ticket struct {
	Preflight
	Actor, Deployment, Digest string
	Site                      Site
}

func (a *Agent) deploymentHash() string { b, _ := json.Marshal(a.Deployment); return Digest(b) }
func (a *Agent) blocked() bool {
	t := a.readTask()
	return t != nil && (active(t.Phase) || t.Phase == "manual_recovery" || t.Phase == "rollback_failed")
}
func (a *Agent) probe(ctx context.Context, action string) (Probe, error) {
	var p Probe
	endpoint := strings.TrimSuffix(a.HealthURL, "/health") + "/app/upgrade/probe"
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(action))
	if err != nil {
		return p, err
	}
	req.Header.Set("X-Upgrade-Probe", a.token)
	res, err := localHTTP.Do(req)
	if err != nil {
		return p, errors.New("应用探测接口暂不可用")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return p, fmt.Errorf("应用探测接口检查失败，HTTP %d", res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&p) != nil || p.Version == "" || p.Build == "" {
		return p, errors.New("无法核实运行构建、数据库及业务状态")
	}
	return p, nil
}

var localHTTP = &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// 从代理所在网络检查应用入口，错误只返回检查项和状态，不记录响应正文。
func checkEndpoint(ctx context.Context, url, name string, validate func(io.Reader) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errors.New(name + "地址无效")
	}
	res, err := localHTTP.Do(req)
	if err != nil {
		return errors.New(name + "请求失败或超时")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s检查失败，HTTP %d", name, res.StatusCode)
	}
	return validate(res.Body)
}

func (a *Agent) checkEndpoints(ctx context.Context, p Probe) error {
	err := checkEndpoint(ctx, a.HealthURL, "应用健康接口", func(body io.Reader) error {
		var health struct {
			Version string
			GitHash string `json:"git_hash"`
		}
		if json.NewDecoder(io.LimitReader(body, 65536)).Decode(&health) != nil {
			return errors.New("应用健康接口响应格式无效")
		}
		if health.Version != p.Version || health.GitHash != p.Build {
			return errors.New("应用健康接口与探测接口返回的版本或构建不一致")
		}
		return nil
	})
	if err != nil {
		return err
	}
	web := strings.TrimSuffix(a.HealthURL, "/health") + "/web/"
	return checkEndpoint(ctx, web, "管理端静态资源", func(body io.Reader) error {
		html, err := io.ReadAll(io.LimitReader(body, 1<<20))
		if err != nil || !bytes.Contains(html, []byte("<html")) {
			return errors.New("管理端静态资源检查失败，未读取到有效的 HTML 首页")
		}
		return nil
	})
}

func (a *Agent) preflight(ctx context.Context, id, actor string, auto bool) (ticket, Release) {
	f := ticket{Actor: actor, Deployment: a.deploymentHash(), Preflight: Preflight{PackageID: id, Backup: filepath.Join(a.Root, "backups", "web-<任务编号>"), Blocked: []string{}}}
	var rel Release
	fail := func(msg string) (ticket, Release) { f.Blocked = append(f.Blocked, msg); return f, rel }
	if !a.Deployment.Verified {
		return fail("部署尚未登记或未通过该平台验收")
	}
	if a.blocked() {
		return fail("有任务执行中或需人工恢复")
	}
	dir, err := packageDir(a.StateDir, id)
	if err != nil {
		return fail("发布包编号无效")
	}
	m, err := Verify(dir, a.PublicKey)
	if err != nil {
		return fail("签名包或摘要复核失败")
	}
	rel = Release{id, m}
	f.Digest = m.SHA256
	f.TargetVersion = m.Version
	f.Impact = m.Impact
	p, err := a.probe(ctx, "read")
	if err != nil {
		return fail(err.Error())
	}
	f.Target = p.Target
	f.Activity = p.Activity
	if p.Mode != a.Deployment.Mode || p.OS != a.Deployment.OS || p.Architecture != a.Deployment.Architecture {
		return fail("应用平台与代理登记不一致")
	}
	if reason := m.Block(p.Target, auto); reason != "" {
		return fail(reason)
	}
	if reason := p.Activity.Block(auto); reason != "" {
		return fail(reason)
	}
	if err := a.checkEndpoints(ctx, p); err != nil {
		return fail(err.Error())
	}
	f.Site, err = a.backend.inspect(ctx)
	if err != nil {
		return fail("部署检查失败，" + err.Error())
	}
	if f.Site.Schema != p.Schema || f.Site.Database != p.Database || f.Site.Image == "" {
		return fail("代理与应用读取的数据库结构或部署状态不一致")
	}
	f.ID = newID()
	f.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	return f, rel
}
func (f ticket) changes(next ticket) string {
	switch {
	case time.Now().After(f.ExpiresAt):
		return "预检已过期"
	case len(next.Blocked) > 0:
		return strings.Join(next.Blocked, "，")
	case f.Digest != next.Digest || f.TargetVersion != next.TargetVersion:
		return "发布包摘要或目标已变化"
	case f.Deployment != next.Deployment:
		return "部署登记已变化"
	case f.Schema != next.Schema:
		return "数据库结构已变化"
	case f.Target != next.Target:
		return "运行构建或应用环境已变化"
	case f.Activity != next.Activity:
		return "现场业务状态已变化"
	case f.Site != next.Site:
		return "配置、镜像、挂载或依赖已变化"
	}
	return ""
}
func (a *Agent) verifyBeforeSwitch(ctx context.Context, t *Task, m Manifest) error {
	site, err := a.backend.inspect(ctx)
	if err != nil || site != t.Before {
		return errors.New("切换前配置、挂载、结构或依赖发生变化")
	}
	p, err := a.probe(ctx, "freeze")
	if err != nil {
		return err
	}
	if t.DeploymentHash != a.deploymentHash() || p.Version != t.PreviousVersion || p.Build != t.PreviousBuild || p.Activity != t.Activity || p.Mode != a.Deployment.Mode || p.Database != site.Database || p.Schema != site.Schema || m.Block(p.Target, t.PolicyVersion > 0) != "" || p.Activity.Block(t.PolicyVersion > 0) != "" {
		return errors.New("切换前运行环境、数据库或业务发生变化")
	}
	if err := a.checkEndpoints(ctx, p); err != nil {
		return err
	}
	if t.ComponentPlanID != "" && !a.platformPlanAllowed(t, p) {
		return errors.New("切换前组合计划、窗口或签名授权已变化")
	}
	if t.PolicyVersion > 0 && !a.authorized(t, p, time.Now()) {
		return errors.New("维护窗口不足或策略已变更，停止自动安装")
	}
	return nil
}
func (a *Agent) verifyHealth(ctx context.Context, t *Task, old bool) error {
	version, build, image, env := t.Version, t.Build, t.TargetImage, t.TargetEnv
	if old {
		version, build, image, env = t.PreviousVersion, t.PreviousBuild, t.PreviousImage, t.Before.Env
	}
	check := func() error {
		p, err := a.probe(ctx, "read")
		switch {
		case err != nil:
			return err
		case p.Version != version || p.Build != build:
			return errors.New("运行版本或构建与预期不一致")
		case !p.Activity.Known:
			return errors.New("无法确认媒体节点和业务状态")
		case p.Schema != t.Schema || p.RequiredSchema != t.Schema || p.Database != t.Before.Database:
			return errors.New("数据库类型或结构与预期不一致")
		case p.Mode != a.Deployment.Mode || p.OS != a.Deployment.OS || p.Architecture != a.Deployment.Architecture:
			return errors.New("应用平台与代理登记不一致")
		case !old && p.Guard != t.Schema:
			return errors.New("新版本数据库结构保护未生效")
		}
		return a.checkEndpoints(ctx, p)
	}
	var lastErr error
	for {
		err := check()
		if err == nil {
			break
		}
		// 截止时间可能打断最后一次请求，保留上次完整检查的具体原因。
		if lastErr == nil || ctx.Err() == nil {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(2 * time.Second):
		}
	}
	after, err := a.backend.inspect(ctx)
	switch {
	case err != nil:
		return fmt.Errorf("部署检查失败，%w", err)
	case after.Image != image:
		return errors.New("运行镜像或版本目录与预期不一致")
	case after.Schema != t.Schema || after.Database != t.Before.Database:
		return errors.New("部署的数据库类型或结构与预期不一致")
	case after.Env != env:
		return errors.New("环境文件 .env 与预期不一致")
	case after.Dependencies != t.Before.Dependencies:
		return errors.New("依赖服务与升级前不一致")
	}
	return a.checkConfig(t, after.Config, old)
}
func (a *Agent) restore(t *Task, message string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if !a.Deployment.Verified || t.DeploymentHash != a.deploymentHash() || t.Schema == "" || t.Before.Schema != t.Schema || t.Backup != "web-"+t.ID || a.backend.canRollback(ctx, t) != nil {
		_ = a.save(t, "manual_recovery", message+"，无法确认部署归属、数据或配置兼容性，未执行回退，请人工恢复")
		return
	}
	if a.save(t, "rolling_back", message+"，正在恢复旧版本") != nil {
		return
	}
	if a.backend.rollback(ctx, t) != nil {
		_ = a.save(t, "rollback_failed", "执行旧版本回退失败，请人工恢复")
		return
	}
	if err := a.verifyHealth(ctx, t, true); err != nil {
		_ = a.save(t, "rollback_failed", "已执行回退，旧版本健康检查失败，"+err.Error()+"，请人工核实")
		return
	}
	_ = a.save(t, "rolled_back", message+"，旧版本和依赖已验证")
}
func (a *Agent) recoverInterrupted() error {
	t := a.readTask()
	if t == nil || !active(t.Phase) {
		return nil
	}
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock(lock)
	// 进程中断时 install 的延迟解冻不会执行。若 Compose 复用原容器，
	// 原应用仍持有冻结租约，必须在代理恢复对外服务前主动解除。
	defer func() {
		if t.Phase == "failed" || t.Phase == "rolled_back" {
			if _, err := a.probe(context.Background(), "release"); err != nil {
				slog.Warn("中断恢复后未确认解除业务冻结，等待租约到期", "task", t.ID)
			}
		}
	}()
	if t.Phase == "installing" || t.Phase == "checking" || t.Phase == "rolling_back" {
		a.restore(t, "代理在切换期间中断")
		return nil
	}
	return a.save(t, "failed", "代理中断，尚未切换版本")
}
func (a *Agent) Resolve(actor, reason string) error {
	if strings.TrimSpace(actor) == "" || strings.TrimSpace(reason) == "" {
		return errors.New("需要处理人和恢复依据")
	}
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock(lock)
	t, err := a.checkedTask()
	if err != nil || t == nil || t.Phase != "manual_recovery" && t.Phase != "rollback_failed" {
		return errors.New("没有可解除的恢复锁")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	probe, err := a.probe(ctx, "read")
	if err != nil {
		return err
	}
	site, err := a.backend.inspect(ctx)
	if err != nil || probe.Schema == "" || probe.Schema != site.Schema || probe.Schema != probe.RequiredSchema || !probe.Activity.Known {
		return errors.New("恢复后数据库和服务状态未确认")
	}
	// 人工恢复可能使用第三个经批准的构建，按当前现场重新验证服务和前端。
	actual := &Task{PreviousVersion: probe.Version, PreviousImage: site.Image, TaskAudit: TaskAudit{PreviousBuild: probe.Build, Before: site, Schema: site.Schema}}
	if err := a.verifyHealth(ctx, actual, true); err != nil {
		return fmt.Errorf("恢复后健康检查失败，%w", err)
	}
	t.ResolvedBy = actor
	t.Reason = reason
	return a.save(t, "resolved", "运维确认恢复，当前版本 "+probe.Version)
}
func (a *Agent) install(t *Task, rel Release, lock *os.File) {
	defer a.mu.Unlock()
	defer unlock(lock)
	a.installLocked(t, rel, true)
}
func (a *Agent) installLocked(t *Task, rel Release, cleanup bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	changed := false
	// 清理独立于切换结果，仅在成功落盘、解除业务冻结后，仍持有发布锁时执行。
	var retention Probe
	defer func() {
		if cleanup && retention.PolicyVersion > 0 && t.Phase == "succeeded" {
			var err error
			if retention.Storage != nil && *retention.Storage != (StoragePolicy{}) {
				err = a.autoCleanup(t.ID, retention)
			} else if retention.Storage == nil && retention.BackupKeep > 0 {
				err = a.pruneBackups(t.ID, retention.BackupKeep)
			}
			if err != nil {
				slog.Warn("升级已成功，存储清理未完成", "task", t.ID, "error", err)
			}
		}
	}()
	fail := func(msg string) {
		if changed {
			a.restore(t, msg)
		} else {
			_ = a.save(t, "failed", msg)
		}
	}
	defer func() {
		if recover() != nil {
			slog.Error("升级任务异常", "task", t.ID)
			fail("任务异常中断")
		}
	}()
	step := func(phase, msg string) bool {
		if a.save(t, phase, msg) != nil {
			fail("无法保存任务阶段")
			return false
		}
		return true
	}
	if !step("validating", "复核签名与产物摘要") {
		return
	}
	dir, _ := packageDir(a.StateDir, rel.ID)
	m, err := Verify(dir, a.PublicKey)
	if err != nil || !reflect.DeepEqual(m, rel.Manifest) || m.Format != 2 || m.SHA256 != t.SHA256 {
		fail("签名清单或产物已变化")
		return
	}
	if t.PolicyVersion > 0 {
		p, e := a.probe(ctx, "read")
		if e != nil || !a.authorized(t, p, time.Now()) || p.Activity.Block(true) != "" {
			_ = a.save(t, "skipped", "备份前策略、窗口或业务状态已变化")
			return
		}
	}
	if !step("backing_up", "备份配置和数据库并验证可读性") {
		return
	}
	backup := func() error {
		if a.Deployment.Backup == "sqlite" {
			defer func() { _, _ = a.probe(context.Background(), "release") }()
			if err := a.verifyBeforeSwitch(ctx, t, m); err != nil {
				return err
			}
		}
		if err := a.backend.backup(ctx, t); err != nil {
			return errors.New("备份或可读性验证失败")
		}
		return nil
	}
	if err := backup(); err != nil {
		if t.PolicyVersion > 0 {
			_ = a.save(t, "skipped", err.Error()+"，已跳过本次安装")
		} else {
			fail(err.Error())
		}
		return
	}
	if !step("importing", "准备已验证的发布产物") {
		return
	}
	if err := a.backend.prepare(ctx, t, m, dir); err != nil {
		fail("准备产物失败，" + err.Error())
		return
	}
	defer func() {
		p, err := a.probe(context.Background(), "release")
		if err == nil && p.Version == t.Version && p.Build == t.Build && p.PolicyVersion > 0 {
			retention = p
		}
	}()
	if err := a.verifyBeforeSwitch(ctx, t, m); err != nil {
		if t.PolicyVersion > 0 {
			_ = a.save(t, "skipped", err.Error())
		} else {
			fail(err.Error())
		}
		return
	}
	if !step("installing", "切换应用版本") {
		return
	}
	changed = true
	if err := a.backend.switchVersion(ctx, t, m); err != nil {
		fail("切换服务失败")
		return
	}
	if !step("checking", "验证构建、静态资源、数据库、媒体服务和挂载") {
		return
	}
	verify, stop := context.WithTimeout(ctx, 90*time.Second)
	defer stop()
	if err := a.verifyHealth(verify, t, false); err != nil {
		fail("新版本健康检查失败，" + err.Error())
		return
	}
	step("succeeded", "新版本健康检查通过")
}
