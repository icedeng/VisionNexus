package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

// 覆盖文件只允许映射本站既有服务的镜像 ID。拒绝覆盖站点自定义配置。
type sightImage struct {
	Image string `json:"image"`
}
type sightOverride struct {
	Services map[string]sightImage `json:"services"`
}

func (h sightHost) readOverride() (sightOverride, error) {
	v := sightOverride{Services: map[string]sightImage{}}
	raw, e := os.ReadFile(h.override())
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if e != nil || !gatewayTrustedPath(h.override()) || json.Unmarshal(raw, &v) != nil || len(v.Services) == 0 {
		return v, errSightHost
	}
	want, _ := json.Marshal(v)
	if string(want) != string(raw) {
		return v, errSightHost
	}
	for name, img := range v.Services {
		if !slices.Contains([]string{"api", "controller", "admin-ui", "worker"}, name) || h.Project == "sightcore-remote-worker" && name != "worker" || !strings.HasPrefix(img.Image, "sha256:") || !digestPattern.MatchString(img.Image[7:]) {
			return v, errSightHost
		}
	}
	return v, nil
}
func (a *Agent) sightCompose(ctx context.Context, h sightHost, extra bool, args ...string) error {
	if fileDigest(h.base()) != h.ComposeSHA || fileDigest(h.env()) != h.EnvSHA {
		return errSightHost
	}
	cmd := []string{"compose", "--env-file", h.env(), "-p", h.Project, "-f", h.base()}
	if extra {
		cmd = append(cmd, "-f", h.override())
	}
	if _, e := a.docker(ctx, append(cmd, args...)...); e != nil {
		return errors.New("SightCore 编排操作未完成")
	}
	return nil
}
func (a *Agent) sightBackup(ctx context.Context, h sightHost, dir string, ids, images map[string]string) error {
	save := func(name string, args ...string) error {
		f, e := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return errSightHost
		}
		defer f.Close()
		if _, e = a.run(ctx, nil, f, append([]string{"docker"}, args...)...); e != nil || f.Sync() != nil {
			return errSightHost
		}
		st, e := f.Stat()
		if e != nil || st.Size() < 1 {
			return errSightHost
		}
		return f.Close()
	}
	refs := []string{}
	for _, id := range images {
		if !slices.Contains(refs, id) {
			refs = append(refs, id)
		}
	}
	if save("images.tar", append([]string{"image", "save"}, refs...)...) != nil {
		return errSightHost
	}
	if h.Component == "sightcore" {
		if save("postgres.dump", "compose", "--env-file", h.env(), "-p", h.Project, "-f", h.base(), "exec", "-T", "postgres", "pg_dump", "-U", "sightcore", "-Fc", "sightcore") != nil {
			return errSightHost
		}
	}
	for _, name := range []string{"worker", "api"} {
		if id := ids[name]; id != "" && save(name+"-data.tar", "cp", id+":/data/sightcore/.", "-") != nil {
			return errSightHost
		}
	}
	return syncDirectory(dir)
}
func (a *Agent) sightStart(ctx context.Context, h sightHost, base sightOverride, images map[string]string) error {
	v := sightOverride{Services: maps.Clone(base.Services)}
	for name, img := range images {
		v.Services[name] = sightImage{img}
	}
	raw, e := json.Marshal(v)
	if e != nil || atomicWrite(h.override(), raw) != nil {
		return errSightHost
	}
	for _, service := range h.services() {
		if a.sightCompose(ctx, h, true, "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--force-recreate", "--wait", "--wait-timeout", "65", service) != nil {
			return errSightHost
		}
	}
	return nil
}
func (a *Agent) sightVerify(ctx context.Context, h sightHost, scope sightAction, images map[string]string, art cp.Artifact, version, build string, after time.Time) error {
	deadline, stop := context.WithTimeout(ctx, 110*time.Second)
	defer stop()
	for deadline.Err() == nil {
		live, e := h.request(deadline, "", scope)
		if errors.Is(e, errSightConflict) {
			return e
		}
		if e == nil {
			m := live.Maintenance
			if m.Plan != scope.Plan || m.SHA != scope.SHA || m.Component != scope.Component || m.Node != scope.Node || (m.Phase != "drained" && m.Phase != "verified") || !m.Expires.After(time.Now()) {
				return errSightConflict
			}
		}
		v, b := live.identity(h.Component)
		if e == nil && v == version && b == build && live.healthy() && live.matches(art) && live.Worker.Heartbeat.After(after) {
			got, _, err := a.sightImages(deadline, h)
			if err != nil || !maps.Equal(got, images) {
				return errSightConflict
			}
			if h.Component == "sightcore" {
				if checkEndpoint(deadline, h.Origin+"/health/ready", "SightCore", sightResponse) != nil || checkEndpoint(deadline, "http://127.0.0.1:8088/", "SightCore 后台", sightResponse) != nil {
					return errSightStatus
				}
			}
			if s, e := h.request(deadline, "verify", scope); e == nil && s.healthy() {
				return nil
			} else if errors.Is(e, errSightConflict) {
				return e
			}
		}
		select {
		case <-deadline.Done():
			return errSightStatus
		case <-time.After(3 * time.Second):
		}
	}
	return errSightStatus
}
func sightResponse(r io.Reader) error {
	var b [1]byte
	if _, e := io.ReadFull(r, b[:]); e != nil {
		return errSightStatus
	}
	return nil
}

// 控制面重建共享网络时也会重建本机 Worker，保留计划中已验证的节点版本。
func (r *planRecord) expectedSightImages(step ComponentStep) map[string]string {
	images := maps.Clone(r.Proof[step.InstanceID].OriginalImages)
	for _, done := range r.Plan.Steps {
		if done.Phase != "succeeded" {
			continue
		}
		for service, id := range r.Proof[done.InstanceID].Artifact.Images {
			if _, ok := images[service]; ok {
				images[service] = id
			}
		}
	}
	return images
}

func (a *Agent) applySight(ctx context.Context, r *planRecord, i int) {
	step := r.Plan.Steps[i]
	proof := r.Proof[step.InstanceID]
	art := proof.Artifact
	fail := func(message string) { a.stepResult(r, i, "failed", message) }
	manual := func() {
		a.stepResult(r, i, "recovery_required", "SightCore 恢复待核实。请核对维护锁、镜像、模型与事件水位，禁止自动恢复数据库")
	}
	h, e := a.sightHost(step.InstanceID)
	if e != nil {
		fail(errSightHost.Error())
		return
	}
	base, e := h.readOverride()
	if e != nil {
		fail("已有非托管 Compose 覆盖配置，需手动维护")
		return
	}
	tmp := filepath.Join(a.StateDir, "component-cache", ".sight-"+newID())
	defer os.Remove(tmp)
	if cp.VerifyPackage(a.packagePath(step.SHA256), art, a.componentKey(step.Component), tmp) != nil {
		fail("分析服务签名镜像包复验失败")
		return
	}
	if _, e = a.docker(ctx, "image", "load", "-i", tmp); e != nil {
		fail("分析服务候选镜像未能载入")
		return
	}
	for _, id := range art.Images {
		if a.checkImage(ctx, id, id) != nil {
			fail("候选镜像身份或架构有误")
			return
		}
	}
	old, ids, e := a.sightImages(ctx, h)
	if e != nil || !maps.Equal(old, r.expectedSightImages(step)) || hashValue(sightSoftware(h.Component, old)) != proof.OriginalSHA {
		fail("分析服务原镜像有变化")
		return
	}
	for name, id := range old {
		if v, exists := base.Services[name]; exists && v.Image != id {
			fail(errSightHost.Error())
			return
		}
	}
	dir := filepath.Join(a.componentDir(step.InstanceID), "backups", r.Plan.ID)
	if os.MkdirAll(filepath.Dir(dir), 0700) != nil || os.Mkdir(dir, 0700) != nil || atomicJSON(filepath.Join(dir, "images.json"), old) != nil {
		fail("无法独占创建分析服务恢复点")
		return
	}
	scope := sightAction{Plan: r.Plan.ID, Instance: h.SightID, Component: h.Component, SHA: step.SHA256}
	if h.Component == "sightcore-worker" {
		scope.Node = h.NodeID
	}
	if a.saveRecord(r, "running", "申请 SightCore 维护许可并冻结调度") != nil {
		return
	}
	s, e := h.request(ctx, "drain", scope)
	if e != nil {
		if live, err := h.request(ctx, "", scope); err == nil && live.Maintenance.Phase == "idle" {
			fail("SightCore 未授权排空，请核对业务状态")
		} else {
			manual()
		}
		return
	}
	v, b := s.identity(h.Component)
	if !s.healthy() || !s.matches(art) || v != step.From || time.Until(s.Maintenance.Expires) < 10*time.Minute {
		if _, e = h.request(ctx, "resume", scope); e != nil {
			manual()
		} else {
			fail(errSightStatus.Error())
		}
		return
	}
	next := maps.Clone(old)
	maps.Copy(next, art.Images)
	services := h.services()
	slices.Reverse(services)
	after := time.Now().UTC()
	if a.saveRecord(r, "running", "维护中，保留原镜像、数据库和持久卷") != nil {
		manual()
		return
	}
	if !a.sightUnchanged(h, proof.Registration, base) {
		manual()
		return
	}
	e = a.sightCompose(ctx, h, len(base.Services) > 0, append([]string{"stop", "-t", "60"}, services...)...)
	if e == nil {
		e = a.sightBackup(ctx, h, dir, ids, old)
	}
	if !a.sightUnchanged(h, proof.Registration, base) {
		manual()
		return
	}
	if e == nil && time.Until(s.Maintenance.Expires) > 6*time.Minute && a.saveRecord(r, "running", "核验新镜像、执行节点心跳和模型预热") == nil && a.sightStart(ctx, h, base, next) == nil {
		err := a.sightVerify(ctx, h, scope, next, art, step.To, art.Build, after)
		if errors.Is(err, errSightConflict) {
			manual()
			return
		}
		if err == nil {
			if _, e = h.request(ctx, "resume", scope); e != nil {
				manual()
				return
			}
			_ = a.component(step.InstanceID, "")
			a.stepResult(r, i, "succeeded", "镜像、维护快照、心跳和预热均通过，已恢复调度")
			return
		}
	}
	// 只恢复旧程序，绝不回灌数据卷或重置游标。重连结果不明时禁止重复切换。
	// 仅允许回退本站刚写入的覆盖文件。变更控制面或登记后保留维护锁。
	updated := sightOverride{Services: maps.Clone(base.Services)}
	for service, image := range next {
		updated.Services[service] = sightImage{image}
	}
	if !a.sightUnchanged(h, proof.Registration, base, updated) || a.saveRecord(r, "running", "候选未就绪，恢复原程序并重新验证") != nil {
		manual()
		return
	}
	recovery, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	after = time.Now().UTC()
	if a.sightStart(recovery, h, base, old) != nil || a.sightVerify(recovery, h, scope, old, art, v, b, after) != nil {
		manual()
		return
	}
	if _, e = h.request(recovery, "resume", scope); e != nil {
		manual()
		return
	}
	a.stepResult(r, i, "rolled_back", "已恢复原镜像并确认模型、队列、事件和调度")
}

func (a *Agent) sightUnchanged(h sightHost, reg string, allowed ...sightOverride) bool {
	if _, err := a.sightHost(h.InstanceID); err != nil || fileDigest(filepath.Join(a.componentDir(h.InstanceID), "registration.json")) != reg {
		return false
	}
	current, err := h.readOverride()
	return err == nil && slices.ContainsFunc(allowed, func(v sightOverride) bool { return maps.Equal(v.Services, current.Services) })
}
