package upgrader

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

// 组件索引与原平台索引分别拉取、验签。仅应用接触私有源凭据。
func (s source) componentFiles(ctx context.Context, kind string) (signedIndex, error) {
	dir := "components/" + kind + "/" + s.channel
	if kind == "compatibility" {
		dir = kind + "/" + s.channel
	}
	if s.github {
		dir = "channel-" + kind + "-" + s.channel
	}
	var out signedIndex
	for _, part := range []struct {
		name  string
		data  *[]byte
		limit int64
	}{{"index.json", &out.Raw, cp.MaxIndex}, {"index.sig", &out.Signature, ed25519.SignatureSize}} {
		data, e := s.indexFile(ctx, dir, part.name, part.limit, kind == "compatibility")
		if e != nil {
			return out, e
		}
		*part.data = data
	}
	return out, nil
}
func (c *Center) componentRPC(ctx context.Context, path, actor, key string, in, out any) error {
	if c.socket == "" {
		return errors.New("请先接入升级代理")
	}
	method := "GET"
	var body io.Reader
	if in != nil {
		method = "POST"
		data, e := json.Marshal(in)
		if e != nil {
			return e
		}
		body = bytes.NewReader(data)
	}
	req, e := http.NewRequestWithContext(ctx, method, "http://upgrader"+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("X-Upgrade-Actor", actor)
	req.Header.Set("Idempotency-Key", key)
	res, e := c.client.Do(req)
	if e != nil {
		return errors.New("升级代理暂不可用，请稍后查看原任务")
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, 12<<20))
	if res.StatusCode >= 300 {
		var failure struct{ Msg string }
		if dec.Decode(&failure) == nil && failure.Msg != "" {
			return errors.New(failure.Msg)
		}
		return errors.New("需更新宿主机代理")
	}
	if out == nil {
		return nil
	}
	return dec.Decode(out)
}
func (c *Center) componentSource(p Policy, kind string) (source, error) {
	if !cp.IsSightCore(kind) {
		return sourceFor(p, c.key)
	}
	if p.Source == "offline" {
		return source{}, errors.New("纯离线模式")
	}
	p.Source = "private"
	p.Root = os.Getenv("VISIONNEXUS_SIGHTCORE_UPDATE_ROOT")
	s, err := sourceFor(p, os.Getenv("VISIONNEXUS_SIGHTCORE_UPDATE_KEY"))
	s.token = ""
	return s, err
}
func (c *Center) refreshComponents(ctx context.Context, p Policy, ids []string) error {
	if c.socket == "" || p.Source == "offline" || c.fault != nil {
		return nil
	}
	var view Components
	if err := c.componentRPC(ctx, "/components/observe", "", "", ids, &view); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, v := range view.Items {
		if (v.Component == "gateway" || v.Component == "upgrader" || cp.IsSightCore(v.Component)) && (len(ids) == 0 || slices.Contains(ids, v.InstanceID)) {
			names[v.Component] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 42*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	type result struct {
		src   source
		index signedIndex
		err   error
	}
	files := map[string]*result{}
	for kind := range names {
		r := &result{}
		files[kind] = r
		wg.Go(func() {
			r.src, r.err = c.componentSource(p, kind)
			if r.err != nil {
				r.err = errComponentConfig
				return
			}
			r.index, r.err = r.src.componentFiles(ctx, kind)
			if r.err == nil {
				_, r.err = cp.VerifyIndex(r.index.Raw, r.index.Signature, r.src.public, kind, p.Channel, time.Now())
			}
		})
	}
	wg.Wait()
	var failure error
	combos := map[bool]result{}
	for kind, r := range files {
		if c.Policy().Version != p.Version {
			return errors.New("更新策略已变化")
		}
		sight := cp.IsSightCore(kind)
		combo, ok := combos[sight]
		if r.err == nil && !ok {
			combo.index, combo.err = r.src.componentFiles(ctx, "compatibility")
			if combo.err == nil {
				_, combo.err = cp.VerifyCompatibility(combo.index.Raw, combo.index.Signature, r.src.public, p.Channel, time.Now())
			}
			combos[sight] = combo
		}
		v := componentIndex{Kind: kind, Channel: p.Channel, PolicyVersion: p.Version}
		if r.err != nil {
			v.Error = componentCheckError(r.err.Error())
		} else if combo.err != nil {
			v.Error = componentCheckError(combo.err.Error())
		} else {
			v.Index, v.Compatibility = r.index, combo.index
		}
		err := c.componentRPC(ctx, "/components/index", "", "", v, nil)
		if err != nil && v.Error == "" {
			v.Error = componentCheckError(err.Error())
			err = c.componentRPC(ctx, "/components/index", "", "", v, nil)
		}
		if err != nil {
			failure = err
		}
	}
	return failure
}
func (c *Center) CheckComponents(ctx context.Context, ids []string) error {
	if !c.checking.TryLock() {
		return errors.New("正在检查更新")
	}
	defer c.checking.Unlock()
	if len(ids) == 0 || slices.Contains(ids, "platform") {
		return c.check(ctx, nil, nil, ids)
	}
	return c.refreshComponents(ctx, c.Policy(), ids)
}
func (c *Center) Components(ctx context.Context, actor string) Components {
	e := c.Environment(ctx)
	status, _ := c.Status(ctx, e.Target)
	p := NewComponent("platform", "platform", "视频平台")
	p.Version = e.Version
	p.Build = e.Build
	p.Service = status.Service
	p.CheckedAt = e.LastCheckedAt
	p.Error = e.CheckError
	if e.Policy.AutoInstall {
		p.Policy.Mode = "install"
	} else if e.Policy.AutoDownload {
		p.Policy.Mode = "download"
	}
	for _, u := range e.Updates {
		if u.BlockedReason == "" && u.Purpose == "agent" {
			p.Latest = u.Version
			p.Notes = u.Notes
			p.Size = u.Size
			p.SHA256 = u.SHA256
			break
		}
	}
	if p.Latest == "" {
		for _, u := range e.Updates {
			if u.BlockedReason == "" && u.Purpose == "manual" {
				p.Latest = u.Version
				p.Notes = u.Notes
				p.Size = u.Size
				p.Blocked = []string{"该版本仅提供手动安装包"}
				break
			}
		}
	}
	if p.Latest == "" && e.LastCheckedAt != nil && e.CheckError == "" {
		c.mu.Lock()
		cache := c.state.Cache
		marks := c.state.Marks
		c.mu.Unlock()
		if src, err := sourceFor(e.Policy, c.key); err == nil {
			if idx, _, err := src.verify(cache, marks[src.domain()]); err == nil {
				for _, art := range idx.Releases {
					if art.Version == p.Version && art.OS == e.OS && art.Architecture == e.Architecture && art.ArtifactType == e.Target.Artifact() {
						p.Latest = p.Version
						break
					}
				}
			}
		}
		if p.Latest == "" {
			p.Error = "未找到适用于本机的签名产物"
		}
	}
	for _, r := range status.Releases {
		if r.Version == p.Latest && p.SHA256 != "" && r.ArchiveSHA256 != p.SHA256 {
			continue
		}
		if r.BlockedReason == "" && r.ReplacesVersion == "" && semver.Compare(r.Version, p.Version) > 0 && (p.Latest == "" || semver.Compare(r.Version, p.Latest) >= 0) {
			p.SHA256 = r.ArchiveSHA256
			p.ArtifactID = r.ID
			p.Notes = r.Notes
			p.Latest = r.Version
			p.Cached = true
		}
	}
	var view Components
	if !slices.Contains(status.Capabilities, "components_v1") || c.componentRPC(ctx, "/components", actor, "", nil, &view) != nil {
		if e.AgentState != "unconfigured" {
			up := NewComponent("upgrader", "upgrader", "宿主机升级代理")
			up.Protocol = e.AgentVersion
			up.Blocked = []string{"需首次接入或等待宿主机代理恢复"}
			view.Items = []Component{up}
		}
		if plan, ok := c.progress(""); ok {
			view.Plans = []ComponentPlan{plan.visible(actor)}
		}
	}
	if !e.Capabilities["install"] {
		p.Blocked = e.BlockedReasons["install"]
	}
	for i := range view.Items {
		v := &view.Items[i]
		if v.PolicyVersion != e.Policy.Version && v.CheckedAt != nil {
			v.Latest = ""
			v.ArtifactID = ""
			v.Error = "更新策略已变化，请重新检查"
			v.Cached = false
		}
	}
	c.rememberPlans(view.Plans)
	view.Items = append([]Component{p}, view.Items...)
	return view
}
func (c *Center) progress(id string) (ComponentPlan, bool) {
	var p ComponentPlan
	dir := filepath.Dir(c.socket)
	if c.socket == "" {
		return p, false
	}
	for _, base := range []string{dir, os.Getenv("VISIONNEXUS_EXECUTOR_PROGRESS")} {
		var curr ComponentPlan
		var expected ComponentPlan
		if filepath.IsAbs(base) && readJSON(filepath.Join(base, "component-progress.json"), &curr) == nil && idPattern.MatchString(curr.ID) && readJSON(filepath.Join(c.dir, "component-confirmed", curr.ID+".json"), &expected) == nil && curr.ID == expected.ID && curr.Actor == expected.Actor && curr.Digest == expected.Digest && curr.UpdatedAt.After(p.UpdatedAt) {
			p = curr
		}
	}
	if p.Digest == "" || !idPattern.MatchString(p.ID) || id != "" && id != p.ID || len(p.Steps) == 0 || p.Steps[0].Component != "upgrader" {
		return p, false
	}
	if time.Since(p.UpdatedAt) > 3*time.Minute && componentActive(p.Phase) {
		p.Message = "重连超时，等待核实代理状态，禁止重复安装"
	}
	return p, true
}

// 仅预下载当前管理员可维护的已登记组件，不创建升级计划或发起网关审批。
func (c *Center) DownloadComponent(ctx context.Context, actor, id, artifact, digest string) error {
	if actor == "" || c.Policy().Source == "offline" || !digestPattern.MatchString(digest) {
		return errors.New("需要在线更新源和已校验的组件目标")
	}
	for _, item := range c.Components(ctx, actor).Items {
		if item.InstanceID == id && item.Component != "platform" && item.ArtifactID != "" && item.ArtifactID == artifact && item.SHA256 == digest && len(item.Blocked) == 0 && item.Error == "" && len(item.Modes) > 0 {
			return c.stageComponents(ctx, ComponentPlan{Steps: []ComponentStep{{InstanceID: id, Component: item.Component, ArtifactID: artifact, SHA256: digest}}})
		}
	}
	return errors.New("目标已变化或无权下载，请重新检查组件")
}

func (c *Center) stageComponents(ctx context.Context, p ComponentPlan) error {
	policy := c.Policy()
	if policy.Source == "offline" {
		return nil
	}
	for _, step := range p.Steps {
		if step.Component == "platform" {
			continue
		}
		var v componentIndex
		if err := c.componentRPC(ctx, "/components/source/"+step.InstanceID, "", "", nil, &v); err != nil {
			return err
		}
		s, e := c.componentSource(policy, step.Component)
		if e != nil {
			return e
		}
		idx, e := cp.VerifyIndex(v.Index.Raw, v.Index.Signature, s.public, step.Component, policy.Channel, time.Now())
		if e != nil {
			return e
		}
		found := false
		for _, art := range idx.Releases {
			if art.ID != step.ArtifactID || art.SHA256 != step.SHA256 {
				continue
			}
			found = true
			if v.PolicyVersion != policy.Version {
				return errors.New("更新策略已变更，请重新检查")
			}
			if v.Cached {
				break
			}
			f, err := s.fetch(ctx, Artifact{ID: art.ID, Version: art.Version, Path: art.Path, Size: art.Size, SHA256: art.SHA256}, c.dir, func(int64) {})
			if err != nil {
				return err
			}
			if c.Policy().Version != policy.Version || cp.VerifyPackage(f.Name(), art, s.public, "") != nil {
				discardFile(f)
				return errors.New("组件签名复验失败或授权已变化")
			}
			err = c.agent(ctx, "/components/cache", f, art.Size, nil, nil)
			discardFile(f)
			if err != nil {
				return err
			}
			break
		}
		if !found {
			return errors.New("已签名目标发生变化，请重新检查")
		}
	}
	return nil
}
func (c *Center) ComponentAction(ctx context.Context, path, actor, key string, in any) (any, error) {
	var out any
	if path == "/plans" {
		out = &ComponentPlan{}
	} else if len(path) > len("/plans/") && path[:7] == "/plans/" {
		out = &ComponentPlan{}
		if filepath.Base(path) == "preflight" {
			var p ComponentPlan
			if e := c.componentRPC(ctx, filepath.Dir(path), actor, "", nil, &p); e != nil {
				return nil, e
			}
			if p.Actor != actor || p.Phase != "draft" && p.Phase != "ready" {
				return nil, errors.New("计划已提交或管理员不匹配")
			}
			if e := c.stageComponents(ctx, p); e != nil {
				return nil, e
			}
		}
	} else {
		out = &ComponentPolicy{}
	}
	if filepath.Base(path) == "execute" {
		var plan ComponentPlan
		confirmation, ok := in.(*ComponentConfirm)
		if !ok || c.componentRPC(ctx, filepath.Dir(path), actor, "", nil, &plan) != nil || plan.Actor != actor || plan.ComponentConfirm != *confirmation || plan.Digest == "" {
			return nil, errors.New("未能确认原计划，请按任务号核实")
		}
		if plan.Phase == "ready" && len(plan.Steps) > 0 && plan.Steps[0].Component == "upgrader" {
			dir := filepath.Join(c.dir, "component-confirmed")
			if !idPattern.MatchString(plan.ID) || os.MkdirAll(dir, 0700) != nil || atomicJSON(filepath.Join(dir, plan.ID+".json"), plan) != nil {
				return nil, errors.New("无法保存主机任务确认记录")
			}
		}
	}
	if err := c.componentRPC(ctx, path, actor, key, in, out); err != nil {
		if in == nil && len(path) == 39 {
			if p, ok := c.progress(filepath.Base(path)); ok {
				return p.visible(actor), nil
			}
		}
		return nil, err
	}
	return out, nil
}
func (c *Center) autoComponents(ctx context.Context, p Policy) {
	if c.socket == "" || p.Source == "offline" || !p.AutoCheck {
		return
	}
	var view Components
	if c.componentRPC(ctx, "/components", "", "", nil, &view) != nil {
		return
	}
	for _, item := range view.Items {
		if item.ArtifactID == "" || len(item.Blocked) > 0 || item.Error != "" || item.Policy.Mode == "notify" || item.Policy.Actor == "" {
			continue
		}
		if e := c.stageComponents(ctx, ComponentPlan{Steps: []ComponentStep{{InstanceID: item.InstanceID, Component: item.Component, ArtifactID: item.ArtifactID, SHA256: item.SHA256}}}); e != nil {
			continue
		}
		if item.Policy.Mode == "install" {
			_ = c.componentRPC(ctx, "/components/auto/"+item.InstanceID, item.Policy.Actor, "", struct{}{}, nil)
		}
	}
}
