package upgrader

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

func (a *Agent) importComponent(r *http.Request, offline bool) (cp.Artifact, error) {
	var none cp.Artifact
	if r.ContentLength < 1 || r.ContentLength > cp.MaxImagePackage {
		return none, errors.New("组件包为空或超过 6 GiB + 1 MiB")
	}
	dir := filepath.Join(a.StateDir, "component-cache")
	if os.MkdirAll(dir, 0700) != nil {
		return none, errors.New("无法建立组件暂存目录")
	}
	if n, e := freeBytes(dir); e != nil || n < r.ContentLength+1<<30 {
		return none, errors.New("组件暂存空间不足")
	}
	f, e := os.CreateTemp(dir, ".incoming-")
	if e != nil {
		return none, errors.New("创建暂存文件失败")
	}
	defer discardFile(f)
	if n, e := io.Copy(f, io.LimitReader(r.Body, r.ContentLength+1)); e != nil || n != r.ContentLength || f.Sync() != nil || f.Close() != nil {
		return none, errors.New("组件包写入不完整")
	}
	art, e := cp.ReadOffline(f.Name(), a.PublicKey)
	if e != nil {
		if key := a.componentKey("sightcore"); len(key) > 0 {
			art, e = cp.ReadOffline(f.Name(), key)
		}
	}
	if e != nil {
		return none, e
	}
	if art.OS != a.Deployment.OS || art.Architecture != a.Deployment.Architecture || art.Validate(a.componentKey(art.Component)) != nil {
		return none, errors.New("未支持此组件或目标架构")
	}
	probe, e := a.availableProbe(r.Context())
	if e != nil {
		return none, e
	}
	p := probe.ComponentPolicy
	if offline != (p.Source == "offline") || p.Channel != art.Channel {
		return none, errors.New("更新源或通道与包不匹配")
	}
	c, e := a.componentCatalog()
	if e != nil {
		return none, e
	}
	v := c.Entries[art.Component]
	if offline {
		base := filepath.Join(a.StateDir, "offline", p.Channel)
		if cp.IsSightCore(art.Component) {
			base = filepath.Join(a.StateDir, "offline-sightcore", p.Channel)
		}
		read := func(kind string) signedIndex {
			b, _ := os.ReadFile(filepath.Join(base, kind, "index.json"))
			sig, _ := os.ReadFile(filepath.Join(base, kind, "index.sig"))
			return signedIndex{Raw: b, Signature: sig}
		}
		v = componentIndex{Offline: true, Kind: art.Component, Channel: p.Channel, PolicyVersion: p.Version, Index: read(art.Component), Compatibility: read("compatibility")}
	}
	idx, _, e := a.verifyComponentIndex(v, c.Marks)
	if e != nil || v.Error != "" || v.PolicyVersion != p.Version || !slices.ContainsFunc(idx.Releases, func(it cp.Artifact) bool { return hashValue(it) == hashValue(art) }) {
		return none, errors.New("组件未获当前签名索引和兼容清单授权，请先核对离线索引或重新检查")
	}
	if offline {
		if err := a.acceptComponentIndex(v); err != nil {
			return none, err
		}
	}
	if a.storeComponentPackage(f.Name(), art, offline) != nil {
		return none, errors.New("组件包入库失败")
	}
	return art, nil
}
func decodeComponent(r *http.Request, v any, limit int64) error {
	rd := &io.LimitedReader{R: r.Body, N: limit + 1}
	dec := json.NewDecoder(rd)
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF || rd.N == 0 {
		return errors.New("组件请求格式无效")
	}
	return nil
}
func (a *Agent) componentHTTP(r *http.Request) (int, any) {
	ctx := r.Context()
	actor := r.Header.Get("X-Upgrade-Actor")
	path := r.URL.Path
	fail := func(e error) (int, any) { return 409, map[string]string{"msg": e.Error()} }
	bad := func(msg string) (int, any) { return fail(errors.New(msg)) }
	if r.Method == "GET" && path == "/components/due" {
		var due []string
		for _, rec := range a.planRecords() {
			if rec.Plan.Phase == "scheduled" && rec.Plan.ScheduledAt != nil && time.Until(*rec.Plan.ScheduledAt) < 2*time.Minute && time.Until(rec.WindowEnd) > 0 && !a.windowFresh(&rec) {
				for _, step := range rec.Plan.Steps {
					due = append(due, step.InstanceID)
				}
			}
		}
		return 200, due
	}
	if r.Method == "GET" && path == "/components/notices" {
		var items []ComponentNotice
		for _, id := range a.componentIDs() {
			item := a.inspectComponent(id, actor, false)
			a.candidate(&item)
			if item.Error == "" && item.ArtifactID != "" {
				items = append(items, ComponentNotice{InstanceID: id, Name: item.Name, Version: item.Latest, PolicyVersion: item.PolicyVersion, NeedsMaintenance: len(item.Blocked) > 0})
			}
		}
		return 200, items
	}
	if r.Method == "POST" && path == "/components/observe" {
		var ids []string
		if decodeComponent(r, &ids, 16384) != nil {
			return bad("无效实例列表")
		}
		var view Components
		for _, id := range a.componentIDs() {
			if len(ids) == 0 || slices.Contains(ids, id) {
				view.Items = append(view.Items, a.component(id, ""))
			}
		}
		return 200, view
	}
	if r.Method == "GET" && path == "/components" {
		return 200, a.componentList(actor)
	}
	if r.Method == "GET" && strings.HasPrefix(path, "/components/source/") {
		id := strings.TrimPrefix(path, "/components/source/")
		if !slices.Contains(a.componentIDs(), id) {
			return bad("未登记实例")
		}
		item := a.component(id, actor)
		a.candidate(&item)
		c, e := a.componentCatalog()
		if e != nil {
			return fail(e)
		}
		v := c.Entries[item.Component]
		v.Cached = item.Cached && cp.VerifyPackage(a.packagePath(item.SHA256), item.artifact, a.componentKey(item.Component), "") == nil
		return 200, v
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if r.Method == "GET" && len(parts) == 2 && parts[0] == "plans" && actor != "" {
		rec, e := a.loadRecord(parts[1])
		if e != nil {
			return bad("计划不存在或无权查看")
		}
		return 200, rec.Plan.visible(actor)
	}
	if r.Method != "POST" || actor == "" && path != "/components/index" && path != "/components/cache" {
		return bad("需要管理员权限")
	}
	// 正在执行的步骤持有发布锁。重复确认只读原结果，取消只写入停止后续步骤的意图。
	if len(parts) == 3 && parts[0] == "plans" {
		if rec, err := a.loadRecord(parts[1]); err == nil && rec.Plan.Actor == actor {
			if parts[2] == "execute" && rec.KeyHash != "" {
				var confirm ComponentConfirm
				if decodeComponent(r, &confirm, 4096) != nil || confirm != rec.Plan.ComponentConfirm || Digest([]byte(r.Header.Get("Idempotency-Key"))) != rec.KeyHash {
					return bad("重复提交的授权范围或请求号不匹配")
				}
				return 202, rec.Plan
			}
			if parts[2] == "cancel" && slices.Contains([]string{"running", "restarting", "verifying"}, rec.Plan.Phase) && slices.ContainsFunc(rec.Plan.Steps, func(s ComponentStep) bool { return s.Phase == "queued" }) {
				if atomicWrite(a.recordPath(rec.Plan.ID)+".stop", []byte(rec.Plan.Digest)) != nil {
					return bad("无法保存取消请求")
				}
				rec.Plan.Message = "本步骤完成后取消剩余升级"
				return 202, rec.Plan
			}
		}
	}
	if !a.mu.TryLock() {
		return bad("已有维护任务执行中")
	}
	defer a.mu.Unlock()
	if a.componentBusy() && !strings.HasSuffix(path, "/execute") && !strings.HasSuffix(path, "/cancel") {
		return bad("有组件正在升级或等待恢复")
	}
	switch path {
	case "/components/index":
		var v componentIndex
		if e := decodeComponent(r, &v, 7<<20); e != nil {
			return fail(e)
		}
		if v.Offline {
			return bad("请从离线入口导入")
		}
		if e := a.acceptComponentIndex(v); e != nil {
			return fail(e)
		}
		return 200, true
	case "/components/cache", "/components/import":
		art, e := a.importComponent(r, path == "/components/import")
		if e != nil {
			return fail(e)
		}
		return 201, art
	case "/plans":
		var in ComponentRequest
		if e := decodeComponent(r, &in, 16384); e != nil {
			return fail(e)
		}
		rec, e := a.createPlan(ctx, actor, in, false)
		if e != nil {
			return fail(e)
		}
		return 201, rec.Plan
	}
	if len(parts) != 3 {
		return bad("不支持的操作")
	}
	if parts[0] == "components" {
		auto := parts[1] == "auto"
		id := parts[1]
		if auto {
			id = parts[2]
		}
		if !slices.Contains(a.componentIDs(), id) {
			return bad("未登记实例")
		}
		item := a.component(id, actor)
		if auto {
			a.candidate(&item)
			probe, e := a.availableProbe(ctx)
			if e != nil {
				return fail(e)
			}
			now := time.Now()
			start, end := probe.ComponentPolicy.Window(now)
			if start.Before(now) {
				start = now
			}
			for _, prev := range a.planRecords() {
				if !prev.Automatic || !prev.WindowEnd.Equal(end) {
					continue
				}
				for _, s := range prev.Plan.Steps {
					if s.InstanceID == id && s.SHA256 == item.SHA256 {
						return 200, prev.Plan
					}
				}
			}
			rec, e := a.createPlan(ctx, actor, ComponentRequest{Items: []ComponentSelection{{id, item.ArtifactID}}, ScheduledAt: &start}, true)
			if e != nil {
				return fail(e)
			}
			rec.KeyHash = Digest([]byte(rec.Plan.ID))
			rec.Plan.Digest = rec.digest()
			if e = a.saveRecord(&rec, "scheduled", "等待维护窗口及所属平台授权"); e != nil {
				return fail(e)
			}
			return 202, rec.Plan
		}
		var in ComponentPolicy
		if parts[2] != "policy" || decodeComponent(r, &in, 4096) != nil || !slices.Contains(item.Modes, in.Mode) || item.Policy.Revision != in.Revision {
			return bad("策略已变化或主机未授权")
		}
		in.Actor = actor
		in.Revision++
		if atomicJSON(filepath.Join(a.componentDir(id), "policy.json"), in) != nil {
			return bad("无法保存组件策略")
		}
		return 200, in
	}
	if parts[0] != "plans" {
		return bad("未知操作")
	}
	rec, e := a.loadRecord(parts[1])
	if e != nil || rec.Plan.Actor != actor {
		return bad("无效计划或管理员不匹配")
	}
	switch parts[2] {
	case "preflight":
		e = a.preflightRecord(ctx, &rec)
	case "execute":
		var confirm ComponentConfirm
		if e = decodeComponent(r, &confirm, 4096); e == nil {
			e = a.acceptRecord(ctx, &rec, r.Header.Get("Idempotency-Key"), confirm)
		}
		if e == nil {
			return 202, rec.Plan
		}
	case "cancel":
		if !slices.Contains([]string{"draft", "ready", "scheduled", "queued"}, rec.Plan.Phase) {
			return bad("当前步骤已经开始或结束")
		}
		for _, s := range rec.Plan.Steps {
			if s.Component == "gateway" && s.Phase == "queued" {
				if e = GatewayCancel(ctx, a.StateDir, s.InstanceID, rec.Plan.ID); e != nil {
					return fail(e)
				}
			}
		}
		e = a.saveRecord(&rec, "cancelled", "管理员取消后续步骤")
	default:
		return bad("未知操作")
	}
	if e != nil {
		return fail(e)
	}
	return 200, rec.Plan
}
