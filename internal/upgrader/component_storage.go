package upgrader

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

// 同一包可供多个实例使用，汇总只计一次。恢复程序在备份内单列，不重复计入总量。
type ComponentStorage struct {
	InstanceID string       `json:"instance_id"`
	Name       string       `json:"name"`
	Backups    StorageUsage `json:"backups"`
	Programs   StorageUsage `json:"programs"`
	Packages   StorageUsage `json:"packages"`
	History    StorageUsage `json:"history"`
	Protected  []string     `json:"protected"`
}

func (v *ComponentStorage) protect(text string) {
	if !slices.Contains(v.Protected, text) {
		v.Protected = append(v.Protected, text)
	}
}

type componentCacheRecord struct {
	Artifact   cp.Artifact `json:"artifact"`
	Source     string      `json:"source"`
	Deployment string      `json:"deployment"`
}

func (a *Agent) componentReceipt(sha string) (componentCacheRecord, bool) {
	var rec componentCacheRecord
	path := a.packagePath(sha) + ".json"
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 || readJSON(path, &rec) != nil || rec.Artifact.SHA256 != sha || rec.Artifact.Validate(a.componentKey(rec.Artifact.Component)) != nil || rec.Deployment != a.deploymentHash() || rec.Artifact.OS != a.Deployment.OS || rec.Artifact.Architecture != a.Deployment.Architecture {
		return rec, false
	}
	return rec, true
}

// 入库前已按当前索引完整验签。先落盘来源，杜绝离线导入中断后被标成在线缓存。
func (a *Agent) storeComponentPackage(tmp string, art cp.Artifact, offline bool) error {
	if art.Validate(a.componentKey(art.Component)) != nil {
		return errors.New("组件入库信息无效")
	}
	path := a.packagePath(art.SHA256)
	dir := filepath.Dir(path)
	if realDirectory(dir) != nil || filepath.Dir(tmp) != dir {
		return errors.New("组件缓存目录不可用")
	}
	rec := componentCacheRecord{Artifact: art, Source: "online", Deployment: a.deploymentHash()}
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return errors.New("组件缓存不是普通文件")
		}
		if prev, ok := a.componentReceipt(art.SHA256); !ok || prev.Source != "online" {
			offline = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if offline {
		rec.Source = "offline"
	}
	if err := atomicJSON(path+".json", rec); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func protectComponentPlan(rec planRecord) bool {
	switch rec.Plan.Phase {
	case "succeeded", "cancelled", "skipped":
		for _, step := range rec.Plan.Steps {
			if !slices.Contains([]string{"succeeded", "cancelled", "skipped", "queued"}, step.Phase) {
				return true
			}
		}
		return false
	}
	return true
}

// 原平台上传时也会回收过期缓存，必须与存储预览使用相同的计划引用。
func (a *Agent) componentPlatformPackages() map[string]bool {
	keep := map[string]bool{}
	for _, r := range a.planRecords() {
		if !protectComponentPlan(r) {
			continue
		}
		for _, s := range r.Plan.Steps {
			if s.Component == "platform" {
				keep[s.ArtifactID] = true
			}
		}
	}
	return keep
}

func (a *Agent) componentBackups(id, kind string, v *ComponentStorage, total *StorageUsage) {
	base := filepath.Join(a.componentDir(id), "backups")
	if _, err := os.Lstat(base); errors.Is(err, os.ErrNotExist) {
		return
	}
	if realDirectory(base) != nil {
		v.protect("备份目录无法核实")
		return
	}
	dirs, err := os.ReadDir(base)
	if err != nil {
		v.protect("备份目录不可读")
		return
	}
	for _, d := range dirs {
		if !d.IsDir() {
			v.protect("跳过未识别的备份条目")
			continue
		}
		path := filepath.Join(base, d.Name())
		var size int64
		err := filepath.WalkDir(path, func(name string, entry fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if entry.IsDir() {
				return nil
			}
			st, e := entry.Info()
			if e != nil || !st.Mode().IsRegular() {
				return errors.New("异常备份条目")
			}
			size += st.Size()
			if name == filepath.Join(path, "program") {
				v.Programs.add(st.Size(), false)
			}
			return nil
		})
		if err != nil {
			v.protect("部分备份占用无法核实")
		}
		v.Backups.add(size, false)
		total.add(size, false)
	}
	if len(dirs) > 0 {
		if id == "upgrader" {
			v.protect("独立执行器保护代理恢复点")
		} else if cp.IsSightCore(kind) {
			v.protect("保留分析服务恢复点")
		} else {
			v.protect("保留网关程序与状态备份")
		}
	}
}

func (a *Agent) planComponentStorage(p *storagePlan, records []planRecord) error {
	platform := ComponentStorage{InstanceID: "platform", Name: "视频平台", Backups: p.Report.Backups, Packages: p.Report.Packages, History: p.Report.History, Protected: []string{"保护当前版本、近期回退点及在用资源"}}
	views := map[string]*ComponentStorage{"platform": &platform}
	owners := map[string][]Component{}
	refs := map[string]bool{}
	rollback := map[string]string{}
	ids := a.componentIDs()
	for _, id := range ids {
		r, _, _ := a.registry(id)
		c := a.inspectComponent(id, "", r.Project != "sightcore-remote-worker")
		if r.Project == "sightcore-remote-worker" {
			c.BinarySHA256 = ""
		}
		v := &ComponentStorage{InstanceID: id, Name: c.Name, Protected: []string{}}
		a.componentBackups(id, c.Component, v, &p.Report.Backups)
		views[id] = v
		owners[c.Component] = append(owners[c.Component], c)
	}
	for _, rec := range records {
		info, err := os.Lstat(a.recordPath(rec.Plan.ID))
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("无法核对组件计划文件")
		}
		p.Report.History.add(info.Size(), false)
		for _, s := range rec.Plan.Steps {
			if protectComponentPlan(rec) {
				refs[s.SHA256] = true
			}
			if s.Phase == "succeeded" && rollback[s.InstanceID] == "" {
				rollback[s.InstanceID] = s.From
			}
			if v := views[s.InstanceID]; v != nil {
				v.History.add(info.Size(), false)
				v.protect("保留组合计划与恢复凭据")
			}
		}
	}
	base := filepath.Join(a.StateDir, "component-cache")
	var items []componentCacheRecord
	if _, e := os.Lstat(base); !errors.Is(e, os.ErrNotExist) {
		if realDirectory(base) != nil {
			return errors.New("组件缓存目录无法核实")
		}
		files, e := os.ReadDir(base)
		if e != nil {
			return errors.New("无法读取组件缓存目录")
		}
		for _, file := range files {
			sha, ok := strings.CutSuffix(file.Name(), ".tar.gz")
			if !ok || !digestPattern.MatchString(sha) {
				continue
			}
			st, e := file.Info()
			rec, valid := a.componentReceipt(sha)
			if e != nil || !st.Mode().IsRegular() || !valid || rec.Artifact.Size != st.Size() || len(owners[rec.Artifact.Component]) == 0 {
				if e == nil && st.Mode().IsRegular() {
					p.Report.Packages.add(st.Size(), false)
				}
				p.Report.Warning = "已跳过无法核实归属或内容异常的目录及组件包。"
				continue
			}
			items = append(items, rec)
		}
	}
	slices.SortStableFunc(items, func(x, y componentCacheRecord) int { return semver.Compare(y.Artifact.Version, x.Artifact.Version) })
	seen := map[string]map[string]bool{}
	for _, rec := range items {
		art := rec.Artifact
		instances := owners[art.Component]
		remove := true
		for _, c := range instances {
			id := c.InstanceID
			v := views[id]
			if seen[id] == nil {
				seen[id] = map[string]bool{}
			}
			if rec.Source == "online" && semver.IsValid(c.Version) && semver.Compare(art.Version, c.Version) < 0 {
				seen[id][art.Version] = true
			}
			switch {
			case rec.Source != "online":
				v.protect("离线包或来源未知")
			case refs[art.SHA256]:
				v.protect("待执行、失败或恢复计划引用")
			case c.registration == "" || !semver.IsValid(c.Version) || !digestPattern.MatchString(c.BinarySHA256):
				v.protect("实例或运行版本待核实")
			case semver.Compare(art.Version, c.Version) >= 0 || c.BinarySHA256 == art.BinarySHA256:
				v.protect("当前或更新版本")
			case rollback[id] == art.Version:
				v.protect("最近可回退版本")
			case p.Policy.PackageKeep == 0 || len(seen[id]) <= p.Policy.PackageKeep:
				v.protect("保留范围内的历史包")
			default:
				continue
			}
			remove = false
		}
		if remove && cp.VerifyPackage(a.packagePath(art.SHA256), art, a.componentKey(art.Component), "") != nil {
			remove = false
			p.Report.Warning = "部分组件包验签失败，已保留。"
		}
		for _, c := range instances {
			v := views[c.InstanceID]
			v.Packages.add(art.Size, remove)
			if len(instances) > 1 {
				v.protect("同类实例共享包，全部允许后才清理")
			}
		}
		p.Report.Packages.add(art.Size, remove)
		if remove {
			p.ComponentFiles = append(p.ComponentFiles, rec)
		}
	}
	p.Report.Components = append(p.Report.Components, platform)
	for _, id := range ids {
		if v := views[id]; v != nil {
			p.Report.Components = append(p.Report.Components, *v)
		}
	}
	return nil
}

func (a *Agent) removeComponentCache(expected componentCacheRecord) error {
	art := expected.Artifact
	invalid := errors.New("组件包来源、归属或签名变化，停止清理")
	if expected.Source != "online" || art.Validate(a.componentKey(art.Component)) != nil {
		return invalid
	}
	root, err := os.OpenRoot(a.StateDir)
	if err != nil {
		return invalid
	}
	defer root.Close()
	dir, err := backupDir(root, "component-cache")
	if err != nil {
		return invalid
	}
	defer dir.Close()
	name := art.SHA256 + ".tar.gz"
	st, e := dir.Lstat(name)
	rec, ok := a.componentReceipt(art.SHA256)
	if e != nil || !st.Mode().IsRegular() || !ok || hashValue(expected) != hashValue(rec) || cp.VerifyPackage(a.packagePath(art.SHA256), art, a.componentKey(art.Component), "") != nil {
		return invalid
	}
	if err = dir.Remove(name); err != nil {
		return err
	}
	return dir.Remove(name + ".json")
}
