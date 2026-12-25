package upgrader

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"golang.org/x/mod/semver"
)

// 只统计单层普通文件。目录里有链接或未知子目录时不递归处理。
func directorySize(parent *os.Root, name string) (int64, error) {
	dir, err := backupDir(parent, name)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	files, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return 0, err
	}
	var total int64
	for _, f := range files {
		info, err := dir.Lstat(f.Name())
		if err != nil || !info.Mode().IsRegular() {
			return 0, errors.New("目录中存在非普通文件")
		}
		total += info.Size()
	}
	return total, nil
}

func (a *Agent) planTaskFiles(p *storagePlan, tasks []Task, successID string) error {
	base, err := os.OpenRoot(a.Root)
	if err != nil {
		return err
	}
	defer base.Close()
	backups, err := backupDir(base, "backups")
	if err != nil {
		return err
	}
	defer backups.Close()
	if realDirectory(filepath.Join(a.StateDir, "tasks")) != nil {
		return errors.New("无法核实历史任务目录")
	}
	hash := a.deploymentHash()
	kept := 0
	for i, task := range tasks {
		if task.DeploymentHash != hash {
			continue
		}
		if !task.HistoryPruned {
			path := filepath.Join(a.StateDir, "tasks", task.ID+".json")
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				return errors.New("历史任务文件异常")
			}
			trim := !p.ProtectedTasks[task.ID] && p.Policy.HistoryKeep > 0 && i > 0 && p.Report.History.Count >= p.Policy.HistoryKeep && (task.Phase == "succeeded" || task.Phase == "skipped" || task.Phase == "failed" && task.Backup == "")
			p.Report.History.add(info.Size(), trim)
			if trim {
				body, _ := json.MarshalIndent(compactHistory(task), "", "  ")
				p.Report.History.RemovableBytes -= min(info.Size(), int64(len(body)+1))
				p.History = append(p.History, task)
			}
		}
		if task.ID == successID && (task.BackupPrunedAt != nil || task.Backup != "web-"+task.ID) {
			return errors.New("当前备份记录异常")
		}
		if task.BackupPrunedAt != nil || task.Backup != "web-"+task.ID {
			continue
		}
		size, err := directorySize(backups, task.Backup)
		valid := err == nil && a.validateAndPruneBackup(backups, task, false) == nil
		if !valid {
			if task.ID == successID || i == 0 && task.Phase == "succeeded" {
				return errors.New("最近一次升级的备份不完整，暂停清理")
			}
			p.Report.Warning = "已跳过内容异常或不完整的目录。"
		}
		remove := false
		if valid && task.Phase == "succeeded" {
			kept++
			remove = !p.ProtectedTasks[task.ID] && p.Policy.BackupKeep > 0 && kept > p.Policy.BackupKeep
			if remove {
				p.Backups = append(p.Backups, task)
			}
		}
		if err == nil {
			p.Report.Backups.add(size, remove)
		}
	}
	return nil
}

func (a *Agent) removeBackup(task Task) error {
	root, err := os.OpenRoot(a.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	base, err := backupDir(root, "backups")
	if err != nil {
		return err
	}
	defer base.Close()
	if err := a.validateAndPruneBackup(base, task, true); err != nil {
		return err
	}
	now := time.Now().UTC()
	task.BackupPrunedAt = &now
	return atomicJSON(filepath.Join(a.StateDir, "tasks", task.ID+".json"), task)
}

// 历史详情可以清理，但必须留下重试去重、调度和资源归属需要的字段。
func compactHistory(t Task) Task {
	t.HistoryPruned = true
	t.Events = nil
	t.Message = ""
	t.Activity = Activity{}
	t.TargetEnv = ""
	t.PreviousBuild = ""
	return t
}
func (a *Agent) compactTask(expected Task) error {
	path := filepath.Join(a.StateDir, "tasks", expected.ID+".json")
	var t Task
	if readJSON(path, &t) != nil {
		return errors.New("无法读取历史任务")
	}
	expected.BackupPrunedAt = t.BackupPrunedAt
	if !reflect.DeepEqual(t, expected) {
		return errors.New("任务已变化，跳过清理")
	}
	return atomicJSON(path, compactHistory(t))
}

var packageFiles = []string{"image.tar", "manifest.json", "manifest.sig", "release.json"}

func validPackageDir(dir *os.Root) bool {
	entries, err := fs.ReadDir(dir.FS(), ".")
	return err == nil && slices.EqualFunc(entries, packageFiles, func(e fs.DirEntry, name string) bool { return e.Name() == name && e.Type().IsRegular() })
}

// 按语义版本对历史在线包去重计数。预检、计划、恢复、离线导入、当前和更新版本均不删除。
func (a *Agent) planPackages(p *storagePlan, tasks []Task) (map[string]bool, error) {
	protected := a.componentPlatformPackages()
	images := map[string]bool{}
	for i, t := range tasks {
		if i == 0 || p.ProtectedTasks[t.ID] || t.DeploymentHash != a.deploymentHash() || t.Phase != "succeeded" && t.Phase != "skipped" {
			protected[t.PackageID] = true
		}
	}
	now := time.Now()
	for _, ticket := range a.tickets {
		if ticket.ExpiresAt.After(now) {
			protected[ticket.PackageID] = true
		}
	}
	var plan Plan
	if err := readJSON(filepath.Join(a.StateDir, "plan.json"), &plan); err == nil {
		if !idPattern.MatchString(plan.PackageID) || plan.ExpiresAt.IsZero() {
			return nil, errors.New("升级计划异常，暂停清理")
		}
		if plan.ExpiresAt.After(now) {
			protected[plan.PackageID] = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("无法核对升级计划")
	}
	root, err := os.OpenRoot(a.StateDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	base, err := backupDir(root, "catalog")
	if err != nil {
		return nil, err
	}
	defer base.Close()
	items := a.catalog()
	slices.SortStableFunc(items, func(x, y CatalogItem) int { return semver.Compare(y.Version, x.Version) })
	seen := map[string]bool{}
	for _, item := range items {
		if protected[item.ID] {
			images[item.ImageID] = true
			images[item.Image] = true
		}
		size, err := directorySize(base, item.ID)
		if err != nil {
			p.Report.Warning = "已跳过内容异常或不完整的目录。"
			continue
		}
		remove := false
		if p.Policy.PackageKeep > 0 && semver.IsValid(item.Version) && semver.IsValid(p.Target.Version) && semver.Compare(item.Version, p.Target.Version) < 0 && !item.CanInstall(p.Target.Version) && slices.Contains([]string{"official", "github", "private"}, item.Source) && item.OS == p.Target.OS && item.Architecture == p.Target.Architecture && item.ArtifactType == p.Target.Artifact() {
			seen[item.Version] = true
			if len(seen) > p.Policy.PackageKeep && !protected[item.ID] && item.ImageID != p.Site.Image && item.Image != p.Site.Reference {
				dir, err := backupDir(base, item.ID)
				if err != nil {
					return nil, err
				}
				remove = validPackageDir(dir)
				dir.Close()
				if remove {
					p.Packages = append(p.Packages, item)
				} else {
					p.Report.Warning = "已跳过内容异常或不完整的目录。"
				}
			}
		}
		p.Report.Packages.add(size, remove)
	}
	return images, nil
}
func (a *Agent) removePackage(item CatalogItem) error {
	path, err := packageDir(a.StateDir, item.ID)
	if err != nil {
		return err
	}
	state, err := os.OpenRoot(a.StateDir)
	if err != nil {
		return err
	}
	defer state.Close()
	base, err := backupDir(state, "catalog")
	if err != nil {
		return err
	}
	defer base.Close()
	dir, err := backupDir(base, item.ID)
	if err != nil {
		return err
	}
	defer dir.Close()
	if !validPackageDir(dir) {
		return errors.New("发布包目录异常")
	}
	var record catalogRecord
	manifest, err := Verify(path, a.PublicKey)
	if err != nil || readJSON(filepath.Join(path, "release.json"), &record) != nil || !reflect.DeepEqual(record.CatalogItem, item) || !reflect.DeepEqual(manifest, item.Manifest) {
		return errors.New("发布包归属或签名复核失败")
	}
	for _, name := range packageFiles {
		if err := dir.Remove(name); err != nil {
			return err
		}
	}
	return base.Remove(item.ID)
}
