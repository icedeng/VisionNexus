package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"time"
)

type StorageUsage struct {
	Count          int   `json:"count"`
	Bytes          int64 `json:"bytes" format:"int64"`
	Removable      int   `json:"removable"`
	RemovableBytes int64 `json:"removable_bytes" format:"int64"`
}

func (u *StorageUsage) add(size int64, remove bool) {
	u.Count++
	u.Bytes += size
	if remove {
		u.Removable++
		u.RemovableBytes += size
	}
}

type CleanupResult struct {
	Time    time.Time `json:"time"`
	Actor   string    `json:"actor"`
	Removed int       `json:"removed"`
	Message string    `json:"message"`
}
type StorageReport struct {
	Components  []ComponentStorage `json:"components,omitempty"`
	Backups     StorageUsage       `json:"backups"`
	Packages    StorageUsage       `json:"packages"`
	Images      StorageUsage       `json:"images"`
	History     StorageUsage       `json:"history"`
	LastCleanup *CleanupResult     `json:"last_cleanup,omitempty"`
	Token       string             `json:"token,omitempty"`
	Warning     string             `json:"warning,omitempty"`
}
type CleanupInput struct {
	Token string `json:"token"`
}
type storageTicket struct {
	token, actor, digest string
	until                time.Time
}

// 只允许执行代理根据当前现场和保存的策略重新计算出的清单。客户端不能提交路径或镜像名称。
type storagePlan struct {
	Report          StorageReport
	Policy          StoragePolicy
	Revision        int64
	Target          Target
	Site            Site
	TasksDigest     string
	Backups         []Task
	Packages        []CatalogItem
	Images          []storageImage
	History         []Task
	ComponentDigest string
	ComponentFiles  []componentCacheRecord
	ProtectedTasks  map[string]bool
}

func (p *storagePlan) count() int {
	return len(p.Backups) + len(p.Packages) + len(p.Images) + len(p.History) + len(p.ComponentFiles)
}
func (a *Agent) storageRequest(r *http.Request, actor string) (int, any) {
	fail := func(msg string) (int, any) { return 409, map[string]string{"msg": msg} }
	if !a.Deployment.Verified || actor == "" {
		return fail("需要管理员身份和已登记的升级代理")
	}
	var in CleanupInput
	execute := r.Method == http.MethodPost
	if execute {
		if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in) != nil || !idPattern.MatchString(in.Token) {
			return fail("请先预览清理范围")
		}
	}
	if !a.mu.TryLock() {
		return fail("已有升级、上传或清理任务正在执行")
	}
	defer a.mu.Unlock()
	if a.componentBusy() {
		return fail("组件维护尚未完成，暂不可清理")
	}
	lock, err := a.lock()
	if err != nil {
		return fail("其他发布或备份正在执行")
	}
	defer unlock(lock)
	a.planMu.Lock()
	defer a.planMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	probe, err := a.probe(ctx, "read")
	if err != nil {
		return fail("无法读取当前应用和存储策略")
	}
	plan, err := a.planStorage(ctx, probe, "")
	if err != nil {
		return fail(err.Error())
	}
	if !execute {
		if plan.count() > 0 {
			ticket := storageTicket{newID(), actor, hashValue(plan), time.Now().Add(5 * time.Minute)}
			a.storagePreview = ticket
			plan.Report.Token = ticket.token
		}
		return 200, plan.Report
	}
	ticket := a.storagePreview
	if ticket.token != in.Token || ticket.actor != actor || time.Now().After(ticket.until) || ticket.digest != hashValue(plan) || plan.count() == 0 {
		return fail("预览已过期或清理范围发生变化，请刷新后重新确认")
	}
	a.storagePreview = storageTicket{}
	result, err := a.executeStorage(ctx, plan, actor)
	if err != nil {
		return fail(err.Error())
	}
	return 200, result
}

// 在 install 持有部署锁和代理锁期间执行。清理失败不改变本次升级结果。
func (a *Agent) autoCleanup(id string, probe Probe) error {
	a.planMu.Lock()
	defer a.planMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	plan, err := a.planStorage(ctx, probe, id)
	if err != nil {
		return err
	}
	_, err = a.executeStorage(ctx, plan, "升级成功后自动清理")
	return err
}

func (a *Agent) planStorage(ctx context.Context, probe Probe, successID string) (storagePlan, error) {
	p := storagePlan{Target: probe.Target, Revision: probe.PolicyVersion, Policy: StoragePolicy{BackupKeep: probe.BackupKeep}}
	if probe.Storage != nil {
		p.Policy = *probe.Storage
	}
	if err := p.Policy.validate(); err != nil {
		return p, err
	}
	d := a.Deployment
	if !d.Verified || d.Mode != probe.Mode || d.OS != probe.OS || d.Architecture != probe.Architecture || probe.Schema == "" || probe.Schema != probe.RequiredSchema {
		return p, errors.New("当前部署平台或数据库结构与登记不一致")
	}
	current, err := a.checkedTask()
	if err != nil {
		return p, err
	}
	tasks, err := a.history()
	if err != nil {
		return p, err
	}
	if (current == nil && len(tasks) != 0) || current != nil && (len(tasks) == 0 || !reflect.DeepEqual(*current, tasks[0])) {
		return p, errors.New("当前升级记录与最新历史不一致，已停止清理")
	}
	if successID != "" && (current == nil || current.ID != successID || current.Phase != "succeeded" || current.DeploymentHash != a.deploymentHash() || current.Version != probe.Version || current.Build != probe.Build) {
		return p, errors.New("未核实本次升级成功记录")
	}
	for _, t := range tasks {
		if active(t.Phase) || t.Phase == "manual_recovery" || t.Phase == "rollback_failed" {
			return p, errors.New("存在进行中或待恢复的任务，暂停清理")
		}
	}
	p.TasksDigest = hashValue(tasks)
	records := a.planRecords()
	p.ComponentDigest = hashValue(records)
	p.ProtectedTasks = map[string]bool{}
	for _, rec := range records {
		if componentActive(rec.Plan.Phase) {
			return p, errors.New("组件维护或恢复尚未完成，已暂停清理")
		}
		if rec.PlatformTask != "" && protectComponentPlan(rec) {
			p.ProtectedTasks[rec.PlatformTask] = true
		}
	}
	var last CleanupResult
	if readJSON(filepath.Join(a.StateDir, "last-cleanup.json"), &last) == nil {
		p.Report.LastCleanup = &last
	}
	// 仅查看占用时不读业务库或做快照。实际删除前会完整检查部署。
	if d.Mode != "native" {
		app, e := a.container(ctx, d.Service, true)
		if e != nil {
			return p, e
		}
		p.Site = Site{Image: app.Image, Reference: app.Config.Image}
	}
	if err = a.planTaskFiles(&p, tasks, successID); err != nil {
		return p, err
	}
	protected, err := a.planPackages(&p, tasks)
	if err != nil {
		return p, err
	}
	for _, task := range tasks {
		if p.ProtectedTasks[task.ID] {
			protected[task.Before.Image], protected[task.Before.Reference] = true, true
			protected[task.PreviousImage], protected[task.TargetImage] = true, true
		}
	}
	images, err := a.storageImages(ctx, tasks, p.Site, p.Policy.ImageKeep, protected)
	if err != nil {
		return p, err
	}
	for _, im := range images {
		p.Report.Images.add(im.Size, im.Remove)
		if im.Remove {
			p.Images = append(p.Images, im)
		}
	}
	if err = a.planComponentStorage(&p, records); err != nil {
		return p, err
	}
	return p, nil
}

func (a *Agent) executeStorage(ctx context.Context, p storagePlan, actor string) (CleanupResult, error) {
	var result CleanupResult
	if p.count() > 0 {
		site, err := a.backend.inspect(ctx)
		if err != nil || site.Schema != p.Target.Schema || site.Database != p.Target.Database || (a.Deployment.Mode != "native" && (site.Image != p.Site.Image || site.Reference != p.Site.Reference)) {
			return result, errors.New("部署或运行版本发生变化，已停止清理")
		}
		probe, err := a.probe(ctx, "read")
		if err != nil || probe.Target != p.Target || probe.PolicyVersion != p.Revision || p.Revision < 1 || probe.Storage == nil && p.Policy != (StoragePolicy{BackupKeep: probe.BackupKeep}) || probe.Storage != nil && *probe.Storage != p.Policy {
			return result, errors.New("应用或存储策略已变化，请重新预览")
		}
		tasks, err := a.history()
		if err != nil || hashValue(tasks) != p.TasksDigest {
			return result, errors.New("升级记录已变化，请重新预览")
		}
		if hashValue(a.planRecords()) != p.ComponentDigest {
			return result, errors.New("组件计划已变化，请重新预览")
		}
	}
	failed := 0
	record := func(err error) {
		if err != nil {
			failed++
			slog.Warn("跳过清理项", "error", err)
		} else {
			result.Removed++
		}
	}
	for _, t := range p.Backups {
		record(a.removeBackup(t))
	}
	for _, item := range p.Packages {
		record(a.removePackage(item))
	}
	for _, item := range p.ComponentFiles {
		record(a.removeComponentCache(item))
	}
	for _, image := range p.Images {
		record(a.removeStorageImage(ctx, image))
	}
	for _, task := range p.History {
		record(a.compactTask(task))
	}
	result.Actor = actor
	result.Time = time.Now().UTC()
	result.Message = fmt.Sprintf("已清理 %d 项", result.Removed)
	if failed > 0 {
		result.Message += fmt.Sprintf("，%d 项未完成，请查看代理日志", failed)
	}
	if err := atomicJSON(filepath.Join(a.StateDir, "last-cleanup.json"), result); err != nil {
		return result, errors.New(result.Message + "，保存清理记录失败，请刷新核实")
	}
	return result, nil
}
