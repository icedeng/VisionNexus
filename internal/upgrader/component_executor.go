package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

type executorHeartbeat struct {
	Version, SHA256, Registration string
	At                            time.Time
}

func (a *Agent) executorReady(r componentRegistration) bool {
	var beat executorHeartbeat
	dir := a.componentDir("upgrader")
	return r.DeploymentHash == a.deploymentHash() && r.Binary != "" && digestPattern.MatchString(r.ExecutorSHA) && readJSON(filepath.Join(dir, "heartbeat.json"), &beat) == nil && beat.Version == ExecutorVersion && beat.SHA256 == r.ExecutorSHA && beat.Registration == fileDigest(filepath.Join(dir, "registration.json")) && time.Since(beat.At) >= -5*time.Second && time.Since(beat.At) < 40*time.Second
}

// 独立进程只监视预登记的本机安装根，不监听网络，不接受服务名或命令下发。
type Executor struct {
	Agent        *Agent
	config       componentRegistration
	registration string
}

func OpenExecutor(root string) (*Executor, error) {
	if !filepath.IsAbs(root) || root != filepath.Clean(root) || root == "/" {
		return nil, errors.New("需要绝对安装根目录")
	}
	state := filepath.Join(root, "upgrader")
	a := &Agent{Root: root, StateDir: state, LockPath: filepath.Join(state, "release.lock")}
	if root == "/srv/visionnexus" {
		a.LockPath = "/run/lock/visionnexus-v1-release.lock"
	}
	if readJSON(filepath.Join(state, "deployment.json"), &a.Deployment) != nil || !a.Deployment.Verified || a.Deployment.Root != root || a.Deployment.OS != "linux" {
		return nil, errors.New("请先完成 Linux 代理部署登记")
	}
	a.HealthURL = a.Deployment.HealthURL
	a.backend = a
	if runtime.GOOS == "linux" {
		if err := a.Deployment.validate(root); err != nil {
			return nil, err
		}
	} else if runtime.GOOS != "darwin" || a.HealthURL != "http://127.0.0.1:15123/health" {
		return nil, errors.New("仅支持 Linux 和已验收的 Docker Desktop 本机站点")
	}
	key, e := ReadPublicKey(filepath.Join(state, "release-public.pem"))
	if e != nil {
		return nil, e
	}
	a.PublicKey = key
	if runtime.GOOS == "darwin" {
		return &Executor{Agent: a}, nil
	}
	token, e := os.ReadFile(filepath.Join(state, "socket", "probe.token"))
	if e != nil || !digestPattern.Match(token) {
		return nil, errors.New("无法读取本站探测身份")
	}
	a.token = string(token)
	return &Executor{Agent: a}, nil
}
func (x *Executor) composeFile() string { return filepath.Join(x.Agent.StateDir, "compose.yaml") }
func (x *Executor) target(ctx context.Context, active bool) error {
	a := x.Agent
	r := x.config
	if r.DeploymentHash != a.deploymentHash() || r.ExecutorSHA != runningDigest() || !digestPattern.MatchString(r.ExecutorSHA) || r.Component != "upgrader" || r.InstanceID != "upgrader" || !serviceName.MatchString(r.HostID) {
		return errors.New("代理或执行器登记不一致")
	}
	if info, e := os.Lstat(r.Binary); e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return errors.New("代理文件无效或权限过宽")
	}
	if r.Project != "" {
		if runtime.GOOS != "darwin" || r.Binary != filepath.Join(a.StateDir, "visionnexus-upgrader") || r.Project != "visionnexus-local-agent" || a.Deployment.Project != "visionnexus-local-test" || r.Service != "upgrader" || r.Unit != "" || r.ComposeSHA == "" || fileDigest(x.composeFile()) != r.ComposeSHA {
			return errors.New("代理 Compose 登记不匹配")
		}
		if active {
			out, e := x.compose(ctx, "ps", "-q")
			if e != nil || len(strings.Fields(string(out))) != 1 {
				return errors.New("独立代理容器未就绪")
			}
		}
	} else {
		if runtime.GOOS != "linux" || !serviceName.MatchString(r.Unit) || !strings.HasSuffix(r.Unit, ".service") || !filepath.IsAbs(r.Binary) || filepath.Clean(r.Binary) != r.Binary || !gatewayTrustedPath(r.Binary) || !gatewayTrustedPath(a.StateDir) || r.Unit == "visionnexus-upgrade-executor.service" {
			return errors.New("代理服务或程序路径未登记")
		}
		out, e := a.run(ctx, nil, nil, "systemctl", "show", r.Unit, "--property=ExecStart", "--value")
		if e != nil || !strings.Contains(string(out), "path="+r.Binary+" ") || (!strings.Contains(string(out), "-root "+a.Root+" ") && !strings.Contains(string(out), "-root="+a.Root+" ")) {
			return errors.New("代理单元启动配置不符")
		}
		if active {
			pid, e := a.run(ctx, nil, nil, "systemctl", "show", r.Unit, "--property=MainPID", "--value")
			n, _ := strconv.Atoi(strings.TrimSpace(string(pid)))
			exe, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(n), "exe"))
			if e != nil || err != nil || n < 2 || exe != r.Binary {
				return errors.New("当前代理运行身份不符")
			}
		}
	}
	return nil
}
func (x *Executor) compose(ctx context.Context, args ...string) ([]byte, error) {
	r := x.config
	cmd := []string{"compose", "-p", r.Project, "-f", x.composeFile()}
	cmd = append(cmd, args...)
	return x.Agent.docker(ctx, append(cmd, r.Service)...)
}
func (x *Executor) control(action string) error {
	ctx, stop := context.WithTimeout(context.Background(), 50*time.Second)
	defer stop()
	if err := x.target(ctx, false); err != nil {
		return err
	}
	if x.config.Project != "" {
		_, err := x.compose(ctx, action)
		return err
	}
	_, err := x.Agent.run(ctx, nil, nil, "systemctl", action, x.config.Unit)
	return err
}
func (x *Executor) status(ctx context.Context) (Status, error) {
	var s Status
	a := x.Agent
	if x.config.Project != "" {
		out, e := x.composeStatus(ctx)
		if e == nil && a.token == "" {
			token, err := a.docker(ctx, "compose", "-p", x.config.Project, "-f", x.composeFile(), "exec", "-T", x.config.Service, "cat", "upgrader/socket/probe.token")
			if err != nil || !digestPattern.Match(token) {
				return s, errors.New("无法从独立代理容器核对探测身份")
			}
			a.token = string(token)
		}
		if e != nil || json.Unmarshal(out, &s) != nil {
			return s, errors.New("容器内代理状态不可读")
		}
	} else {
		tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return DialAgent(ctx, filepath.Join(a.StateDir, "socket", "agent.sock"))
		}}
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://upgrader/status", nil)
		resp, e := (&http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: localHTTP.CheckRedirect}).Do(req)
		if e != nil {
			return s, e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&s) != nil {
			return s, errors.New("代理状态不可用")
		}
	}
	return s, nil
}
func (x *Executor) composeStatus(ctx context.Context) ([]byte, error) {
	return x.Agent.docker(ctx, "compose", "-p", x.config.Project, "-f", x.composeFile(), "exec", "-T", x.config.Service, "curl", "-fsS", "--max-time", "4", "--unix-socket", "upgrader/socket/agent.sock", "http://upgrader/status")
}
func (x *Executor) verify(ctx context.Context, version, sha string) error {
	a := x.Agent
	s, e := x.status(ctx)
	if e != nil || !s.Verified || s.DeploymentHash != x.config.DeploymentHash || s.AgentVersion != AgentVersion || !slices.Contains(s.Capabilities, "self_update_v1") || s.BinaryVersion != version || s.BinarySHA256 != sha || !semver.IsValid(version) || !digestPattern.MatchString(sha) {
		return errors.New("代理协议、登记或运行摘要不匹配")
	}
	if err := x.target(ctx, true); err != nil {
		return err
	}
	p, e := a.probe(ctx, "verify-agent")
	if e != nil || p.AgentSHA != sha {
		return errors.New("平台到代理的双向探测未通过")
	}
	if _, e = a.history(); e != nil {
		return e
	}
	return a.checkEndpoints(ctx, p)
}
func (x *Executor) bind(ctx context.Context, host, unit, project, actor, binary string) error {
	a := x.Agent
	dir := a.componentDir("upgrader")
	if strings.TrimSpace(actor) == "" || a.blocked() || a.componentBusy() {
		return errors.New("请指定授权管理员并确认没有待恢复任务")
	}
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock(lock)
	r := componentRegistration{InstanceID: "upgrader", Component: "upgrader", HostID: host, DeploymentHash: a.deploymentHash(), Admins: []string{actor}, ExecutorSHA: runningDigest(), Unit: unit, Project: project, Binary: filepath.Join(a.Root, "visionnexus-upgrader")}
	if binary != "" {
		r.Binary = binary
	}
	if project != "" {
		r.Service = "upgrader"
		r.Binary = filepath.Join(a.StateDir, "visionnexus-upgrader")
		r.ComposeSHA = fileDigest(x.composeFile())
	}
	x.config = r
	if err := x.target(ctx, true); err != nil {
		return err
	}
	s, err := x.status(ctx)
	if err != nil {
		return err
	}
	if err = x.verify(ctx, s.BinaryVersion, fileDigest(r.Binary)); err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "registration.json")
	if old, err := os.ReadFile(path); err == nil {
		if err = atomicWrite(filepath.Join(dir, "registration-"+newID()+".bak"), old); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return atomicJSON(path, r)
}
func (x *Executor) Register(ctx context.Context, host, unit, project, actor, binary string) error {
	return x.bind(ctx, host, unit, project, actor, binary)
}
func (x *Executor) Run(ctx context.Context) error {
	a := x.Agent
	dir := a.componentDir("upgrader")
	r, hash, e := a.registry("upgrader")
	if e != nil {
		return e
	}
	x.config = r
	x.registration = hash
	lock, e := ExclusiveLock(filepath.Join(dir, "executor.lock"))
	if e != nil {
		return e
	}
	defer unlock(lock)
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	last := time.Time{}
	for {
		if _, cur, err := a.registry("upgrader"); err != nil || hash != cur {
			return errors.New("执行器登记已变更，请重新校验")
		}
		if time.Since(last) > 12*time.Second {
			if e = x.target(ctx, false); e != nil {
				return e
			}
			last = time.Now().UTC()
			if e = atomicJSON(filepath.Join(dir, "heartbeat.json"), executorHeartbeat{ExecutorVersion, r.ExecutorSHA, hash, last}); e != nil {
				return e
			}
		}
		for _, rec := range a.planRecords() {
			if rec.Plan.Phase == "restarting" || rec.Plan.Phase == "verifying" {
				x.apply(rec)
				break
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}
func (x *Executor) healthy(version, sha string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if x.verify(ctx, version, sha) == nil {
			return true
		}
		time.Sleep(2 * time.Second)
	}
	return false
}
func restoreProgram(source, target, sha string) error {
	data, e := os.ReadFile(source)
	if e != nil || Digest(data) != sha {
		return errors.New("恢复程序摘要异常")
	}
	temp := target + ".restore-" + newID()
	defer os.Remove(temp)
	if e = atomicWrite(temp, data); e != nil {
		return e
	}
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0100 == 0 {
		return errors.New("原程序权限不符合登记要求")
	}
	if e = os.Chmod(temp, info.Mode().Perm()); e != nil {
		return e
	}
	if e = os.Rename(temp, target); e != nil {
		return e
	}
	return syncDirectory(filepath.Dir(target))
}
func (x *Executor) apply(r planRecord) {
	a := x.Agent
	lock, e := a.lock()
	if e != nil {
		return
	}
	defer unlock(lock)
	fresh, e := a.loadRecord(r.Plan.ID)
	if e != nil || hashValue(fresh) != hashValue(r) {
		return
	}
	s := r.Plan.Steps[0]
	proof := r.Proof["upgrader"]
	art := proof.Artifact
	target := x.config.Binary
	fail := func(msg string) { a.stepResult(&r, 0, "recovery_required", msg) }
	if r.Plan.Digest != r.digest() || s.Phase != "restarting" || s.Component != "upgrader" || s.InstanceID != "upgrader" || r.Automatic || r.Deployment != x.config.DeploymentHash || r.KeyHash == "" || proof.Registration != x.registration || !slices.Contains(x.config.Admins, r.Plan.Actor) || a.blocked() || art.Component != "upgrader" || s.SHA256 != art.SHA256 || s.To != art.Version || !digestPattern.MatchString(s.SHA256) || !digestPattern.MatchString(proof.OriginalSHA) {
		fail("代理任务身份无法核实，请人工核对")
		return
	}
	dir := filepath.Join(a.componentDir("upgrader"), "backups", r.Plan.ID)
	old := filepath.Join(dir, "program")
	tmp := target + ".new-" + r.Plan.ID
	defer os.Remove(tmp)
	if r.Plan.Phase == "restarting" {
		ctx, stop := context.WithTimeout(context.Background(), 40*time.Second)
		defer stop()
		c, e := a.componentCatalog()
		v := c.Entries["upgrader"]
		idx, combo, err := a.verifyComponentIndex(v, c.Marks)
		status, se := x.status(ctx)
		p, pe := a.availableProbe(ctx)
		if se != nil || status.BinaryVersion != s.From || e != nil || err != nil || pe != nil || p.PolicyHash != r.PolicyHash || p.Target != r.Target || Digest(v.Compatibility.Raw) != r.Combination || !compatible(combo.Combinations, map[string]string{"platform": r.Target.Version, "upgrader": s.From}) && len(r.Plan.Steps) == 1 || !slices.ContainsFunc(idx.Releases, func(candidate cp.Artifact) bool { return hashValue(candidate) == hashValue(art) }) || !slices.Contains(art.FromVersions, s.From) || art.Protocol != AgentVersion || art.StateFormat != "v1" || semver.Compare(art.MinExecutor, ExecutorVersion) > 0 || art.Architecture != a.Deployment.Architecture || fileDigest(target) != proof.OriginalSHA || x.verify(ctx, s.From, proof.OriginalSHA) != nil {
			a.stepResult(&r, 0, "skipped", "执行器复验签名、策略或原代理失败")
			return
		}
		a.observedAgent = &status
		if err := a.verifyRecord(ctx, &r, true); err != nil {
			a.stepResult(&r, 0, "skipped", "执行器复核未通过，"+err.Error())
			return
		}
		if os.MkdirAll(dir, 0700) != nil || restoreProgram(target, old, proof.OriginalSHA) != nil || cp.VerifyPackage(a.packagePath(art.SHA256), art, a.PublicKey, tmp) != nil {
			a.stepResult(&r, 0, "failed", "旧代理备份或候选程序校验失败，原服务保持运行")
			return
		}
		for _, name := range []string{"deployment.json", "component-index.json", "components/upgrader/registration.json"} {
			data, e := os.ReadFile(filepath.Join(a.StateDir, name))
			if e != nil || atomicWrite(filepath.Join(dir, filepath.Base(name)), data) != nil {
				a.stepResult(&r, 0, "failed", "代理状态备份失败")
				return
			}
		}
		info, err := os.Stat(old)
		if err != nil || os.Chmod(tmp, info.Mode().Perm()) != nil || a.saveRecord(&r, "verifying", "正在重启代理并核对平台连接") != nil {
			a.stepResult(&r, 0, "failed", "保存代理进度或程序权限失败，原代理未停机")
			return
		}
		x.switchAgent(&r, old, tmp, x.control, x.healthy)
		return
	}
	x.switchAgent(&r, old, "", x.control, x.healthy)
}

func (x *Executor) switchAgent(r *planRecord, old, tmp string, control func(string) error, healthy func(string, string) bool) {
	a := x.Agent
	s := r.Plan.Steps[0]
	proof := r.Proof["upgrader"]
	art := proof.Artifact
	fail := func(msg string) { a.stepResult(r, 0, "recovery_required", msg) }
	if tmp != "" && control("stop") == nil && x.replace(tmp, art.BinarySHA256, proof.OriginalSHA) == nil && control("start") == nil && healthy(s.To, art.BinarySHA256) {
		a.stepResult(r, 0, "succeeded", "新代理程序、登记、历史及双向探测均通过")
		return
	}
	// 断电后仅根据持久意图和受保护的旧程序恢复，永不重复尝试候选版本。
	if digest := fileDigest(x.config.Binary); digest != proof.OriginalSHA && digest != art.BinarySHA256 {
		fail("当前程序与原版和候选摘要均不符，禁止覆盖")
		return
	}
	if r.RecoveryAttempted {
		fail("代理恢复曾中断，请人工核对恢复点及服务状态")
		return
	}
	r.RecoveryAttempted = true
	if a.saveRecord(r, "verifying", "候选验证失败或执行中断，正在恢复原程序") != nil {
		return
	}
	if fileDigest(old) != proof.OriginalSHA || control("stop") != nil || x.rollback(old, proof.OriginalSHA, art.BinarySHA256) != nil || control("start") != nil || !healthy(s.From, proof.OriginalSHA) {
		fail("原代理未能确认恢复，请核对对应任务的 backups 目录及代理服务日志")
		return
	}
	a.stepResult(r, 0, "rolled_back", "代理升级未通过验证，已恢复旧程序并核对连接")
}
func (x *Executor) replace(src, sha, original string) error {
	lock, e := ExclusiveLock(filepath.Join(x.Agent.StateDir, "agent.lock"))
	if e != nil {
		return e
	}
	defer unlock(lock)
	if fileDigest(src) != sha || fileDigest(x.config.Binary) != original {
		return errors.New("候选程序已变化")
	}
	if e = os.Rename(src, x.config.Binary); e != nil {
		return e
	}
	return syncDirectory(filepath.Dir(x.config.Binary))
}
func (x *Executor) rollback(src, sha, candidate string) error {
	lock, e := ExclusiveLock(filepath.Join(x.Agent.StateDir, "agent.lock"))
	if e != nil {
		return e
	}
	defer unlock(lock)
	if actual := fileDigest(x.config.Binary); actual != sha && actual != candidate {
		return errors.New("程序身份已变化")
	}
	return restoreProgram(src, x.config.Binary, sha)
}

// ResolvePlan 只由本机运维在人工恢复后调用。核实实际版本并保留原故障和恢复点，永不继续后续步骤。
func (x *Executor) ResolvePlan(ctx context.Context, id, actor, reason string) error {
	a := x.Agent
	if strings.TrimSpace(actor) == "" || len(actor) > 100 || strings.TrimSpace(reason) == "" || len(reason) > 500 || strings.ContainsAny(actor+reason, "\r\n") {
		return errors.New("请提供处理人和不含敏感信息的恢复依据")
	}
	lock, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock(lock)
	r, err := a.loadRecord(id)
	if err != nil || r.Plan.Phase != "recovery_required" || r.Plan.Digest != r.digest() || r.Deployment != a.deploymentHash() || a.blocked() {
		return errors.New("计划、登记或应用恢复状态无法确认")
	}
	if runtime.GOOS == "darwin" || r.Plan.Steps[0].Component == "upgrader" {
		x.config, _, err = a.registry("upgrader")
		if err != nil {
			return err
		}
		status, err := x.status(ctx)
		if err != nil || x.verify(ctx, status.BinaryVersion, fileDigest(x.config.Binary)) != nil {
			return errors.New("代理双向探测未通过")
		}
		a.observedAgent = &status
	}
	p, err := a.availableProbe(ctx)
	if err != nil || a.checkEndpoints(ctx, p) != nil || !p.Activity.Known || p.Schema == "" || p.Schema != p.RequiredSchema {
		return errors.New("应用、数据库或媒体状态未确认")
	}
	for i, step := range r.Plan.Steps {
		if step.Phase != "recovery_required" {
			continue
		}
		version := p.Version
		if step.Component == "platform" {
			t := a.readTask()
			if t == nil || t.ID != r.PlatformTask || !slices.Contains([]string{"resolved", "succeeded", "rolled_back", "failed"}, t.Phase) || !(p.Version == step.From && p.Build == r.Target.Build || p.Version == step.To && p.Build == r.PlatformBuild) {
				return errors.New("请先按原应用流程核实关联任务及恢复状态")
			}
		} else {
			proof := r.Proof[step.InstanceID]
			item := a.component(step.InstanceID, actor)
			version = item.Version
			if item.registration != proof.Registration || len(item.Blocked) > 0 || !(version == step.From && item.BinarySHA256 == proof.OriginalSHA || version == step.To && (item.BinarySHA256 == proof.Artifact.BinarySHA256 || item.sight != nil && item.Build == proof.Artifact.Build && sightTargetImages(item.sight.images, proof.Artifact.Images))) {
				return errors.New("实例权限、运行版本或业务恢复状态未确认")
			}
			if step.Component == "gateway" {
				g, e := gatewayRegistration(a.StateDir, step.InstanceID)
				if e != nil {
					return e
				}
				state, _, e := g.call(ctx, "status", nil)
				if _, lease := os.Lstat(filepath.Join(g.Directory, ".visionnexus-release-active")); !errors.Is(lease, os.ErrNotExist) || e != nil || !state.Connected || state.Draining || state.OwnerVersion != proof.OwnerVersion {
					return ErrGatewayRecovery
				}
			}
		}
		for _, next := range r.Plan.Steps[i+1:] {
			if next.Component == "gateway" {
				if e := GatewayCancel(ctx, a.StateDir, next.InstanceID, id); e != nil {
					return e
				}
			}
		}
		r.Plan.Steps[i].Phase = "resolved"
		return a.saveRecord(&r, "resolved", actor+" 已核实人工恢复，实际版本 "+version+"。"+reason+"。剩余步骤已停止")
	}
	return errors.New("未找到需核实的步骤")
}
