package upgrader

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

type ComponentSelection struct {
	InstanceID string `json:"instance_id"`
	ArtifactID string `json:"artifact_id"`
}
type ComponentRequest struct {
	Items       []ComponentSelection `json:"items"`
	ScheduledAt *time.Time           `json:"scheduled_at,omitempty"`
}
type ComponentConfirm struct {
	PreflightID string `json:"preflight_id"`
	Digest      string `json:"digest"`
}
type ComponentStep struct {
	InstanceID string `json:"instance_id"`
	ArtifactID string `json:"artifact_id"`
	Component  string `json:"component"`
	Name       string `json:"name"`
	From       string `json:"from"`
	To         string `json:"to"`
	SHA256     string `json:"sha256"`
	Phase      string `json:"phase"`
	Message    string `json:"message"`
}
type ComponentPlan struct {
	ID          string     `json:"id"`
	Actor       string     `json:"actor"`
	Phase       string     `json:"phase"`
	Message     string     `json:"message"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	ComponentConfirm
	ExpiresAt *time.Time      `json:"expires_at,omitempty"`
	Steps     []ComponentStep `json:"steps"`
	Blocked   []string        `json:"blocked"`
}
type stepProof struct {
	Artifact                                cp.Artifact
	Registration, OriginalSHA, OwnerVersion string
	Policy                                  ComponentPolicy
	OriginalImages                          map[string]string
}
type planRecord struct {
	PlatformIndex                                              cp.Reference
	PlatformBuild                                              string
	RecoveryAttempted                                          bool
	Plan                                                       ComponentPlan
	Deployment, KeyHash, PolicyHash, Combination, PlatformTask string
	PolicyVersion                                              int64
	Proof                                                      map[string]stepProof
	Target                                                     Target
	Activity                                                   Activity
	Automatic                                                  bool
	SightCombination                                           string
	Initial                                                    map[string]string
	WindowEnd                                                  time.Time
}

func componentActive(phase string) bool {
	return slices.Contains([]string{"queued", "running", "restarting", "verifying", "recovery_required"}, phase)
}
func (a *Agent) recordPath(id string) string {
	return filepath.Join(a.StateDir, "component-plans", id+".json")
}
func (a *Agent) loadRecord(id string) (planRecord, error) {
	var rec planRecord
	if !idPattern.MatchString(id) || readJSON(a.recordPath(id), &rec) != nil || rec.Plan.ID != id || len(rec.Plan.Steps) == 0 || rec.Plan.Actor == "" {
		return rec, errors.New("组件计划不存在或记录损坏")
	}
	return rec, nil
}
func (a *Agent) saveRecord(rec *planRecord, phase, message string) error {
	p := &rec.Plan
	p.Phase = phase
	p.Message = message
	p.UpdatedAt = time.Now().UTC()
	if err := os.MkdirAll(filepath.Dir(a.recordPath(p.ID)), 0700); err != nil {
		return err
	}
	if p.Steps[0].Component == "upgrader" && phase != "draft" && phase != "ready" && phase != "scheduled" {
		dir := filepath.Join(a.StateDir, "socket")
		if runtime.GOOS == "darwin" {
			dir = filepath.Join(a.StateDir, "executor-progress")
		}
		// 停机前必须能写进度。服务恢复后以持久计划为准，避免进度目录故障触发重复回退。
		err := os.MkdirAll(dir, 0700)
		if err == nil {
			err = atomicJSON(filepath.Join(dir, "component-progress.json"), p)
		}
		if err != nil && (phase == "restarting" || phase == "verifying" && !rec.RecoveryAttempted) {
			return err
		}
	}
	return atomicJSON(a.recordPath(p.ID), rec)
}
func (a *Agent) planRecords() []planRecord {
	var out []planRecord
	ds, err := os.ReadDir(filepath.Join(a.StateDir, "component-plans"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return []planRecord{corruptPlan()}
	}
	for _, d := range ds {
		if !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		rec, err := a.loadRecord(strings.TrimSuffix(d.Name(), ".json"))
		if err != nil {
			rec = corruptPlan()
		}
		out = append(out, rec)
	}
	slices.SortFunc(out, func(x, y planRecord) int {
		if componentActive(x.Plan.Phase) != componentActive(y.Plan.Phase) {
			if componentActive(x.Plan.Phase) {
				return -1
			}
			return 1
		}
		return y.Plan.UpdatedAt.Compare(x.Plan.UpdatedAt)
	})
	return out
}
func corruptPlan() planRecord {
	return planRecord{Plan: ComponentPlan{Phase: "recovery_required", Message: "组件任务记录不可读，需人工核实"}}
}
func (a *Agent) componentBusy() bool {
	for _, r := range a.planRecords() {
		if componentActive(r.Plan.Phase) {
			return true
		}
	}
	return false
}
func (a *Agent) availableProbe(ctx context.Context) (Probe, error) {
	if !a.Deployment.Verified || a.blocked() {
		return Probe{}, errors.New("部署未登记或已有应用升级或恢复任务")
	}
	if a.Deployment.Root != "" {
		var disk Deployment
		if readJSON(filepath.Join(a.StateDir, "deployment.json"), &disk) != nil || hashValue(disk) != a.deploymentHash() {
			return Probe{}, errors.New("主机登记已变化，请重新加载代理")
		}
	}
	p, err := a.probe(ctx, "read")
	if err != nil {
		return p, err
	}
	if p.Mode != a.Deployment.Mode || p.OS != a.Deployment.OS || p.Architecture != a.Deployment.Architecture || p.ComponentPolicy == nil || p.ComponentPolicy.Validate() != nil || p.PolicyVersion != p.ComponentPolicy.Version {
		return p, errors.New("平台部署或策略不匹配，请先接入多组件管理")
	}
	return p, nil
}
func (a *Agent) platformStep(id string, p Probe) (ComponentStep, error) {
	for _, r := range a.catalog() {
		if r.ID == id && r.Block(p.Target, false) == "" && r.ReplacesVersion == "" && semver.Compare(r.Version, p.Version) > 0 {
			return ComponentStep{InstanceID: "platform", Component: "platform", Name: "视频平台", From: p.Version, To: r.Version, ArtifactID: id, SHA256: r.ArchiveSHA256, Phase: "queued"}, nil
		}
	}
	return ComponentStep{}, errors.New("请先下载匹配的应用发布包，重新预检")
}

// 仅采用发行方明确验证的版本组合，逆向回退也只经过这些状态。
func compatible(rows []map[string]string, state map[string]string) bool {
	for _, row := range rows {
		if maps.Equal(row, state) {
			return true
		}
	}
	return false
}
func orderSteps(rows []map[string]string, state map[string]string, remaining []ComponentStep) ([]ComponentStep, bool) {
	return orderWith(func(curr map[string]string) bool { return compatible(rows, curr) }, state, remaining)
}
func orderWith(allowed func(map[string]string) bool, state map[string]string, remaining []ComponentStep) ([]ComponentStep, bool) {
	if !allowed(state) {
		return nil, false
	}
	if len(remaining) == 0 {
		return nil, true
	}
	for i, step := range remaining {
		if step.Component != "upgrader" && slices.ContainsFunc(remaining, func(s ComponentStep) bool { return s.Component == "upgrader" }) {
			continue
		}
		if state[step.Component] != step.From {
			continue
		}
		next := maps.Clone(state)
		next[step.Component] = step.To
		if tail, ok := orderWith(allowed, next, slices.Delete(slices.Clone(remaining), i, i+1)); ok {
			return append([]ComponentStep{step}, tail...), true
		}
	}
	return nil, false
}

// 两个发行身份独立签发矩阵，所有共享的前置条件都必须同时成立。
func orderSignedSteps(core, sight []map[string]string, state map[string]string, steps []ComponentStep) ([]ComponentStep, bool) {
	if len(sight) == 0 {
		return orderSteps(core, state, steps)
	}
	if len(core) == 0 {
		return orderSteps(sight, state, steps)
	}
	return orderWith(func(curr map[string]string) bool {
		a, b := maps.Clone(curr), maps.Clone(curr)
		delete(a, "sightcore")
		delete(a, "sightcore-worker")
		delete(b, "gateway")
		delete(b, "gateway_owner")
		return compatible(core, a) && compatible(sight, b)
	}, state, steps)
}
func (a *Agent) createPlan(ctx context.Context, actor string, in ComponentRequest, auto bool) (planRecord, error) {
	var rec planRecord
	p, e := a.availableProbe(ctx)
	if e != nil {
		return rec, e
	}
	now := time.Now().UTC()
	if len(in.Items) == 0 || len(in.Items) > 5 {
		return rec, errors.New("请按单主机选择升级实例")
	}
	rec = planRecord{Plan: ComponentPlan{ID: newID(), Actor: actor, CreatedAt: now, ScheduledAt: in.ScheduledAt, Blocked: []string{}}, Proof: map[string]stepProof{}, PolicyVersion: p.PolicyVersion, PolicyHash: p.PolicyHash, Deployment: a.deploymentHash(), Target: p.Target, Automatic: auto}
	if in.ScheduledAt != nil {
		start, end := p.ComponentPolicy.Window(*in.ScheduledAt)
		if (!auto && !in.ScheduledAt.After(now)) || in.ScheduledAt.Before(now.Add(-time.Minute)) || in.ScheduledAt.Before(start) || end.Sub(*in.ScheduledAt) < 10*time.Minute*time.Duration(len(in.Items)) {
			return rec, errors.New("预约须在维护窗口内，每步至少预留 10 分钟")
		}
		rec.WindowEnd = end
	}
	c, e := a.componentCatalog()
	if e != nil {
		return rec, e
	}
	var combo, sightCombo cp.Compatibility
	var hostID, sightID string
	state := map[string]string{"platform": p.Version, "upgrader": BinaryVersion}
	kinds := map[string]bool{}
	for _, selection := range in.Items {
		id := selection.InstanceID
		if id == "platform" {
			if kinds[id] || auto {
				return rec, errors.New("应用自动任务沿用平台策略")
			}
			step, e := a.platformStep(selection.ArtifactID, p)
			if e != nil {
				return rec, e
			}
			rec.Plan.Steps = append(rec.Plan.Steps, step)
			kinds[id] = true
			continue
		}
		if !slices.Contains(a.componentIDs(), id) {
			return rec, errors.New("实例未登记")
		}
		item := a.component(id, actor)
		a.candidate(&item)
		if len(item.Blocked) > 0 {
			return rec, errors.New(strings.Join(item.Blocked, "，"))
		}
		if item.Error != "" || item.ArtifactID == "" || item.ArtifactID != selection.ArtifactID || kinds[item.Component] {
			return rec, errors.New("请选择不同组件的已核验目标，同类型实例请分别维护")
		}
		if auto && (!slices.Contains(item.Modes, "install") || item.Policy.Mode != "install" || item.Policy.Actor != actor || !p.ComponentPolicy.AutoCheck) {
			return rec, errors.New("组件未授权自动维护")
		}
		kinds[item.Component] = true
		idx := c.Entries[item.Component]
		if idx.PolicyVersion != p.PolicyVersion || idx.Channel != p.ComponentPolicy.Channel {
			return rec, errors.New("策略已变化，请重新检查组件")
		}
		_, checked, e := a.verifyComponentIndex(idx, c.Marks)
		if e != nil {
			return rec, e
		}
		if hostID != "" && hostID != item.HostID {
			return rec, errors.New("只能组合同一主机上的已授权实例")
		}
		hostID = item.HostID
		pinned := &rec.Combination
		proof := stepProof{Artifact: item.artifact, Registration: item.registration, OriginalSHA: item.BinarySHA256, OwnerVersion: item.OwnerVersion, Policy: item.Policy}
		if cp.IsSightCore(item.Component) {
			pinned = &rec.SightCombination
			sightCombo = checked
			if sightID != "" && sightID != item.SightID {
				return rec, errors.New("控制面和执行节点不属于同一 SightCore")
			}
			sightID = item.SightID
			state["sightcore"] = sightVersion(item.sight.Version)
			state["sightcore-worker"] = sightVersion(item.sight.Worker.Version)
			proof.OriginalImages = item.sight.images
		} else {
			combo = checked
		}
		if *pinned != "" && *pinned != Digest(idx.Compatibility.Raw) {
			return rec, errors.New("组合清单不一致，请重新检查")
		}
		*pinned = Digest(idx.Compatibility.Raw)
		if item.Component == "gateway" {
			state["gateway"] = item.Version
			state["gateway_owner"] = item.OwnerVersion
		}
		rec.Proof[id] = proof
		rec.Plan.Steps = append(rec.Plan.Steps, ComponentStep{InstanceID: id, ArtifactID: item.ArtifactID, Component: item.Component, Name: item.Name, From: item.Version, To: item.Latest, SHA256: item.SHA256, Phase: "queued"})
	}
	if a.reserved(rec.Plan.Steps, "") {
		return rec, errors.New("所选实例已有预约，请先核对原计划")
	}
	if len(rec.Proof) == 0 {
		return rec, errors.New("仅升级视频平台请使用原平台预检入口")
	}
	if kinds["platform"] {
		if rec.Combination == "" {
			v := c.Entries["upgrader"]
			if v.Error != "" || v.PolicyVersion != p.PolicyVersion || v.Channel != p.ComponentPolicy.Channel {
				return rec, errors.New("请先统一检查平台和代理签名清单")
			}
			_, combo, e = a.verifyComponentIndex(v, c.Marks)
			if e != nil {
				return rec, e
			}
			rec.Combination = Digest(v.Compatibility.Raw)
		}
		ref, ok := combo.Indexes["platform"]
		if !ok || ref.SHA256 != p.PlatformIndexSHA || ref.Sequence != p.PlatformSequence {
			return rec, errors.New("平台索引与组合不一致，请重新检查")
		}
		rec.PlatformIndex = ref
		for _, step := range rec.Plan.Steps {
			if step.Component != "platform" {
				continue
			}
			for _, entry := range a.catalog() {
				if entry.ID == step.ArtifactID {
					rec.PlatformBuild = entry.Build
				}
			}
			if rec.PlatformBuild == "" || !slices.Contains(p.PlatformArchives, step.SHA256) {
				return rec, errors.New("平台归档未获当前索引授权")
			}
		}
	}
	rec.Initial = state
	order, ok := orderSignedSteps(combo.Combinations, sightCombo.Combinations, state, rec.Plan.Steps)
	if !ok {
		return rec, errors.New("当前、目标或过渡组合未经签名确认，请先处理依赖")
	}
	rec.Plan.Steps = order
	if e = a.saveRecord(&rec, "draft", "确认顺序并执行预检"); e != nil {
		return rec, e
	}
	for _, s := range order {
		if s.Component == "gateway" {
			target := rec.Proof[s.InstanceID].Artifact.BinarySHA256
			if e = GatewayRequestWindow(ctx, a.StateDir, s.InstanceID, rec.Plan.ID, s.To, target, rec.Plan.ScheduledAt, rec.WindowEnd); e != nil {
				rec.Plan.Blocked = append(rec.Plan.Blocked, e.Error())
			} else if reason := GatewayBlocked(a.StateDir, s.InstanceID, rec.Plan.ID, target); reason != "" {
				rec.Plan.Blocked = append(rec.Plan.Blocked, reason)
			}
		}
	}
	return rec, a.saveRecord(&rec, "draft", "等待预检")
}
func (a *Agent) verifyRecord(ctx context.Context, r *planRecord, execution bool) error {
	if execution && (r.Plan.Digest != r.digest() || r.KeyHash == "" || r.Plan.ScheduledAt != nil && time.Now().Before(*r.Plan.ScheduledAt)) {
		return errors.New("计划身份或授权时间不匹配")
	}
	if r.Deployment != a.deploymentHash() {
		return errors.New("部署登记已变化")
	}
	p, e := a.availableProbe(ctx)
	if e != nil {
		return e
	}
	want := r.Target
	expected := maps.Clone(r.Initial)
	if expected == nil {
		return errors.New("缺少升级前的组件版本")
	}
	for _, s := range r.Plan.Steps {
		if s.Phase != "succeeded" {
			continue
		}
		expected[s.Component] = s.To
		if s.Component == "platform" {
			want.Version = s.To
			want.Build = r.PlatformBuild
		}
	}
	agent := BinaryVersion
	if a.observedAgent != nil {
		agent = a.observedAgent.BinaryVersion
	}
	if expected["upgrader"] != agent {
		return errors.New("宿主机代理版本已变化，请重新核对兼容组合")
	}
	if p.PolicyHash != r.PolicyHash || p.PolicyVersion != r.PolicyVersion || p.Target != want {
		return errors.New("应用版本、结构或策略发生变化")
	}
	if e = a.checkEndpoints(ctx, p); e != nil {
		return e
	}
	remaining := 0
	for _, step := range r.Plan.Steps {
		if step.Phase != "succeeded" {
			remaining++
		}
	}
	if execution && r.Plan.ScheduledAt != nil && time.Until(r.WindowEnd) < time.Duration(remaining)*10*time.Minute {
		return errors.New("维护窗口剩余时间不足")
	}
	c, e := a.componentCatalog()
	if e != nil {
		return e
	}
	for _, s := range r.Plan.Steps {
		if s.Component == "platform" {
			if s.Phase == "succeeded" {
				continue
			}
			if want.Version != s.From || r.PlatformIndex.SHA256 != p.PlatformIndexSHA || r.PlatformIndex.Sequence != p.PlatformSequence || !slices.Contains(p.PlatformArchives, s.SHA256) {
				return errors.New("应用包授权已变化")
			}
			current, err := a.platformStep(s.ArtifactID, p)
			if err != nil || current.SHA256 != s.SHA256 || current.To != s.To {
				return errors.New("应用升级包身份发生变化")
			}
			// Docker Desktop 的 Linux 代理在交接前后核对容器与挂载，macOS 执行器只验证后续应用的签名身份。
			if runtime.GOOS == "darwin" && a.observedAgent != nil {
				dir, err := packageDir(a.StateDir, s.ArtifactID)
				if err != nil {
					return err
				}
				m, err := Verify(dir, a.PublicKey)
				if err != nil || m.Version != s.To || m.Build != r.PlatformBuild || m.Block(p.Target, false) != "" || p.Activity.Block(true) != "" {
					return errors.New("应用签名、版本或业务状态未通过复核")
				}
				continue
			}
			f, rel := a.preflight(ctx, s.ArtifactID, r.Plan.Actor, false)
			if len(f.Blocked) > 0 {
				return errors.New(strings.Join(f.Blocked, "，"))
			}
			if rel.Build != r.PlatformBuild {
				return errors.New("应用构建与已确认计划不符")
			}
			if p.Activity.Block(true) != "" {
				return errors.New("组合计划要求平台业务空闲")
			}
			continue
		}
		proof := r.Proof[s.InstanceID]
		v := c.Entries[s.Component]
		item := a.component(s.InstanceID, r.Plan.Actor)
		a.candidate(&item)
		pinned := r.Combination
		if cp.IsSightCore(s.Component) {
			pinned = r.SightCombination
			if item.sight == nil {
				return errSightStatus
			}
			if !maps.Equal(item.sight.images, r.expectedSightImages(s)) {
				return errors.New("SightCore 运行镜像与已确认计划不符")
			}
			if sightVersion(item.sight.Version) != expected["sightcore"] || sightVersion(item.sight.Worker.Version) != expected["sightcore-worker"] {
				return errors.New("SightCore 依赖组合已变化")
			}
		}
		if v.PolicyVersion != p.PolicyVersion || v.Channel != p.ComponentPolicy.Channel || v.Error != "" || item.Error != "" || len(item.Blocked) > 0 || item.registration != proof.Registration || proof.Policy != item.Policy || Digest(v.Compatibility.Raw) != pinned || item.OwnerVersion != proof.OwnerVersion {
			return errors.New(s.Name + "登记、策略、所属平台或兼容清单已变化")
		}
		if s.Phase == "succeeded" {
			if cp.IsSightCore(s.Component) {
				if item.Version != s.To || item.Build != proof.Artifact.Build || !sightTargetImages(item.sight.images, proof.Artifact.Images) {
					return errSightHost
				}
				continue
			}
			if item.BinarySHA256 != proof.Artifact.BinarySHA256 || item.Version != s.To {
				return errors.New("已完成步骤的运行身份发生变化")
			}
			continue
		}
		if item.Version != s.From || item.BinarySHA256 != proof.OriginalSHA || item.ArtifactID != s.ArtifactID || item.SHA256 != s.SHA256 || proof.Artifact.SHA256 != s.SHA256 {
			return errors.New("程序或签名目标发生变化")
		}
		if err := cp.VerifyPackage(a.packagePath(s.SHA256), proof.Artifact, a.componentKey(s.Component), ""); err != nil {
			return errors.New("组件包未就绪或复验失败，请重新下载")
		}
		if s.Component == "gateway" {
			if reason := GatewayBlocked(a.StateDir, s.InstanceID, r.Plan.ID, proof.Artifact.BinarySHA256); reason != "" {
				return errors.New(reason)
			}
		}
	}
	reserve := int64(1 << 30)
	for _, proof := range r.Proof {
		reserve += proof.Artifact.BinarySize
		if cp.IsSightCore(proof.Artifact.Component) {
			reserve += proof.Artifact.BinarySize
		}
	}
	if n, e := freeBytes(a.StateDir); e != nil || n < reserve {
		return errors.New("组件解包和备份预留空间不足")
	}
	return nil
}
func (a *Agent) preflightRecord(ctx context.Context, r *planRecord) error {
	if r.Plan.Phase != "draft" && r.Plan.Phase != "ready" {
		return errors.New("该计划已受理或结束")
	}
	if e := a.verifyRecord(ctx, r, false); e != nil {
		return e
	}
	probe, e := a.availableProbe(ctx)
	if e != nil {
		return e
	}
	r.Activity = probe.Activity
	p := &r.Plan
	p.Blocked = []string{}
	p.PreflightID = newID()
	expiry := time.Now().UTC().Add(5 * time.Minute)
	p.ExpiresAt = &expiry
	p.Digest = r.digest()
	return a.saveRecord(r, "ready", "预检通过，请确认目标和维护时间")
}
func (r *planRecord) digest() string {
	p := r.Plan
	steps := slices.Clone(p.Steps)
	for i := range steps {
		steps[i].Phase = ""
		steps[i].Message = ""
	}
	return hashValue([]any{p.ID, p.Actor, steps, p.ScheduledAt, p.PreflightID, p.ExpiresAt, r.WindowEnd, r.Proof, r.PolicyHash, r.PolicyVersion, r.Deployment, r.Combination, r.SightCombination, r.Initial, r.Activity, r.Target, r.Automatic, r.PlatformIndex, r.PlatformBuild})
}
func (a *Agent) reserved(steps []ComponentStep, except string) bool {
	for _, rec := range a.planRecords() {
		if rec.Plan.Phase != "scheduled" || rec.Plan.ID == except {
			continue
		}
		for _, existing := range rec.Plan.Steps {
			for _, s := range steps {
				if s.InstanceID == existing.InstanceID {
					return true
				}
			}
		}
	}
	return false
}
func (a *Agent) acceptRecord(ctx context.Context, r *planRecord, key string, in ComponentConfirm) error {
	p := &r.Plan
	if len(key) < 16 || len(key) > 128 || in != p.ComponentConfirm || in.Digest == "" {
		return errors.New("请求标识、确认范围或预检号无效")
	}
	h := Digest([]byte(key))
	for _, old := range a.planRecords() {
		if old.Plan.Actor == p.Actor && old.KeyHash == h {
			if old.Plan.ID == p.ID {
				return nil
			}
			return errors.New("请求标识已绑定其他计划")
		}
	}
	if p.Phase != "ready" || p.Digest != r.digest() || a.reserved(p.Steps, p.ID) || p.ExpiresAt == nil || !p.ExpiresAt.After(time.Now()) || a.componentBusy() {
		return errors.New("预检过期、计划已提交或已有任务运行中")
	}
	if a.legacyConflict(r.Plan.Steps, r.PolicyVersion) {
		return errors.New("视频平台已有自动安装计划，暂停原策略并重新检查")
	}
	if err := a.verifyRecord(ctx, r, false); err != nil {
		return err
	}
	r.KeyHash = h
	if p.ScheduledAt != nil {
		return a.saveRecord(r, "scheduled", "已预约，窗口内重新核验授权与现场状态")
	}
	return a.saveRecord(r, "queued", "已受理，等待执行")
}

func (a *Agent) legacyConflict(steps []ComponentStep, version int64) bool {
	if !slices.ContainsFunc(steps, func(s ComponentStep) bool { return s.Component == "platform" }) {
		return false
	}
	var plan Plan
	return readJSON(filepath.Join(a.StateDir, "plan.json"), &plan) == nil && plan.ExpiresAt.After(time.Now()) && plan.Policy.Version == version && plan.Policy.AutoInstall && slices.ContainsFunc(steps, func(s ComponentStep) bool { return s.SHA256 == plan.ArchiveSHA256 })
}
