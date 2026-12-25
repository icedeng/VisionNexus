package upgrader

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

func (a *Agent) ComponentWorker(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			a.runNextComponent(ctx, now)
		}
	}
}
func (a *Agent) runNextComponent(ctx context.Context, now time.Time) {
	if !a.mu.TryLock() {
		return
	}
	defer a.mu.Unlock()
	records := a.planRecords()
	for i := range records {
		r := &records[i]
		p := &r.Plan
		switch p.Phase {
		case "restarting":
			if now.Sub(p.UpdatedAt) > 3*time.Minute {
				if lock, err := a.lock(); err == nil {
					defer unlock(lock)
					if fresh, err := a.loadRecord(p.ID); err == nil && fresh.Plan.Phase == "restarting" && fresh.Plan.Digest == p.Digest {
						a.stepResult(&fresh, 0, "skipped", "独立执行器未按时接管，原代理仍在运行，请核实执行器")
					}
				}
			}
			return
		case "verifying", "recovery_required":
			return
		case "running":
			a.reconcileComponent(r)
			return
		case "scheduled":
			if a.scheduleRevoked(r) {
				a.stepResult(r, 0, "skipped", "主机登记、授权或组件策略已变更，预约已撤销")
				return
			}
			if p.ScheduledAt == nil || now.Before(*p.ScheduledAt) {
				continue
			}
		case "queued":
		default:
			continue
		}
		for j := range p.Steps {
			if p.Steps[j].Phase == "succeeded" {
				continue
			}
			a.runComponent(ctx, r, j)
			return
		}
		_ = a.saveRecord(r, "succeeded", "所有组件已验证")
		return
	}
}
func (a *Agent) stepResult(r *planRecord, i int, phase, msg string) {
	s := &r.Plan.Steps[i]
	if phase != "succeeded" && phase != "recovery_required" {
		for _, next := range r.Plan.Steps[i:] {
			if next.Component == "gateway" {
				ctx, stop := context.WithTimeout(context.Background(), 6*time.Second)
				_ = GatewayCancel(ctx, a.StateDir, next.InstanceID, r.Plan.ID)
				stop()
			}
		}
	}
	s.Phase = phase
	s.Message = msg
	if phase == "succeeded" && i+1 < len(r.Plan.Steps) {
		phase = "queued"
		msg = "已验证，准备复检下一步"
	} else if i > 0 && phase != "succeeded" && phase != "recovery_required" {
		phase = "partial"
	}
	_ = a.saveRecord(r, phase, msg)
}
func (a *Agent) reconcileComponent(r *planRecord) {
	for i, s := range r.Plan.Steps {
		if s.Phase != "running" {
			continue
		}
		if s.Component == "gateway" {
			lock, e := a.lock()
			if e != nil {
				return
			}
			defer unlock(lock)
			ctx, stop := context.WithTimeout(context.Background(), 12*time.Minute)
			defer stop()
			proof := r.Proof[s.InstanceID]
			if _, reg, err := a.registry(s.InstanceID); err != nil || reg != proof.Registration {
				a.stepResult(r, i, "recovery_required", "网关登记已变化，请人工核实")
				return
			}
			err := GatewayRecover(ctx, a.StateDir, s.InstanceID, r.Plan.ID, s.To, proof.Artifact.BinarySHA256)
			a.gatewayResult(r, i, err)
			return
		}
		if s.Component == "platform" {
			t := a.readTask()
			if t != nil && t.ID == r.PlatformTask {
				switch t.Phase {
				case "succeeded", "rolled_back", "failed", "skipped":
					a.stepResult(r, i, t.Phase, t.Message)
					return
				}
			}
		}
		a.stepResult(r, i, "recovery_required", "执行过程曾中断，请核对程序身份、恢复点和业务状态")
		return
	}
}
func (a *Agent) runComponent(ctx context.Context, r *planRecord, i int) {
	s := &r.Plan.Steps[i]
	if b, e := os.ReadFile(a.recordPath(r.Plan.ID) + ".stop"); e == nil && string(b) == r.Plan.Digest {
		a.stepResult(r, i, "cancelled", "管理员取消后续步骤")
		return
	}
	lock, err := a.lock()
	if err != nil {
		if r.Plan.ScheduledAt != nil && time.Now().After(r.WindowEnd) {
			a.stepResult(r, i, "skipped", "发布锁被占用，已错过窗口")
		}
		return
	}
	defer unlock(lock)
	if r.Plan.Phase == "scheduled" && !a.windowFresh(r) {
		if time.Since(*r.Plan.ScheduledAt) < 2*time.Minute && time.Until(r.WindowEnd) > 10*time.Minute {
			return
		}
		a.stepResult(r, i, "skipped", "维护窗口未能重新取得签名索引")
		return
	}
	if err = a.verifyRecord(ctx, r, true); err != nil {
		if r.Automatic && err.Error() == "等待所属平台批准有效的网关维护许可" && time.Until(r.WindowEnd) >= 10*time.Minute {
			return
		}
		a.stepResult(r, i, "skipped", err.Error())
		return
	}
	if s.Component == "upgrader" {
		s.Phase = "restarting"
		_ = a.saveRecord(r, "restarting", "已冻结维护操作，等待独立执行器切换代理")
		return
	}
	s.Phase = "running"
	switch s.Component {
	case "sightcore", "sightcore-worker":
		if a.saveRecord(r, "running", "核对 SightCore 镜像和登记") != nil {
			return
		}
		wait, stop := context.WithTimeout(ctx, 14*time.Minute)
		defer stop()
		a.applySight(wait, r, i)
	case "gateway":
		art := r.Proof[s.InstanceID].Artifact
		tmp := filepath.Join(a.StateDir, "component-cache", ".gateway-"+newID())
		defer os.Remove(tmp)
		if cp.VerifyPackage(a.packagePath(s.SHA256), art, a.PublicKey, tmp) != nil {
			a.stepResult(r, i, "failed", "网关包解包失败")
			return
		}
		if a.saveRecord(r, "running", "等待排空、备份并验证所属平台重连") != nil {
			return
		}
		wait, stop := context.WithTimeout(ctx, 12*time.Minute)
		defer stop()
		err := GatewayApply(wait, a.StateDir, s.InstanceID, r.Plan.ID, s.To, tmp, art.BinarySHA256)
		a.gatewayResult(r, i, err)
	case "platform":
		f, rel := a.preflight(ctx, s.ArtifactID, r.Plan.Actor, false)
		if len(f.Blocked) > 0 || f.Activity.Block(true) != "" || rel.Version != s.To || rel.Build != r.PlatformBuild {
			a.stepResult(r, i, "skipped", "应用预检未通过")
			return
		}
		t := a.task(f, rel)
		r.PlatformTask = t.ID
		t.ComponentPlanID = r.Plan.ID
		if a.saveRecord(r, "running", "备份并切换应用") != nil {
			return
		}
		if a.save(t, "queued", "组合计划已确认应用升级") != nil {
			a.stepResult(r, i, "recovery_required", "无法保存关联应用任务")
			return
		}
		a.installLocked(t, rel, false)
		a.reconcileComponent(r)
	default:
		a.stepResult(r, i, "failed", "未支持此组件")
	}
}

func (a *Agent) gatewayResult(r *planRecord, i int, err error) {
	switch {
	case errors.Is(err, ErrGatewayRecovery):
		a.stepResult(r, i, "recovery_required", err.Error())
	case errors.Is(err, ErrGatewayRolledBack):
		a.stepResult(r, i, "rolled_back", err.Error())
	case err != nil:
		a.stepResult(r, i, "failed", err.Error())
	default:
		a.stepResult(r, i, "succeeded", "网关切换及所属平台连接验证通过")
	}
}

// 长期预约须在窗口前重新确认发布身份，断网时不沿用预约当天的旧缓存。
func (a *Agent) windowFresh(r *planRecord) bool {
	c, e := a.componentCatalog()
	if e != nil {
		return false
	}
	for _, step := range r.Plan.Steps {
		if step.Component == "platform" {
			continue
		}
		v := c.Entries[step.Component]
		if !v.Offline && v.CheckedAt.Before(r.Plan.ScheduledAt.Add(-3*time.Minute)) {
			return false
		}
	}
	return true
}

// 本机撤权不依赖下一次联网检查。全局来源和策略另由切换前的应用探测复核。
func (a *Agent) scheduleRevoked(r *planRecord) bool {
	if r.Deployment != a.deploymentHash() || r.Plan.Digest != r.digest() {
		return true
	}
	for id, proof := range r.Proof {
		_, hash, err := a.registry(id)
		if err != nil || hash != proof.Registration {
			return true
		}
		policy := ComponentPolicy{Mode: "notify"}
		err = readJSON(filepath.Join(a.componentDir(id), "policy.json"), &policy)
		if err != nil && !errors.Is(err, os.ErrNotExist) || policy != proof.Policy {
			return true
		}
	}
	return false
}

// 应用备份可能耗时较长，冻结入口后再次检查组合授权。
func (a *Agent) platformPlanAllowed(t *Task, p Probe) bool {
	r, err := a.loadRecord(t.ComponentPlanID)
	if err != nil || r.PlatformTask != t.ID || r.Plan.Phase != "running" || a.scheduleRevoked(&r) || r.PolicyVersion != p.PolicyVersion || r.PolicyHash != p.PolicyHash || r.PlatformIndex.SHA256 != p.PlatformIndexSHA || r.PlatformIndex.Sequence != p.PlatformSequence || p.Activity.Block(true) != "" {
		return false
	}
	for i, step := range r.Plan.Steps {
		if step.Component == "platform" && step.Phase == "running" && step.ArtifactID == t.PackageID && step.To == t.Version && r.PlatformBuild == t.Build && slices.Contains(p.PlatformArchives, step.SHA256) {
			return r.Plan.ScheduledAt == nil || time.Until(r.WindowEnd) >= time.Duration(len(r.Plan.Steps)-i)*10*time.Minute
		}
	}
	return false
}
