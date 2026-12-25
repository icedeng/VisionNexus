package upgrader

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

// 调用者仍持有发布锁。只从同一部署的成功任务定位备份，不扫描或按目录年龄删除。
func (a *Agent) pruneBackups(id string, keep int) error {
	if keep == 0 {
		return nil
	}
	if keep < 1 || keep > maxBackupKeep || !a.Deployment.Verified {
		return errors.New("无法确认备份策略或部署登记")
	}
	current, err := a.checkedTask()
	if err != nil || current == nil || current.ID != id || current.Phase != "succeeded" || current.DeploymentHash != a.deploymentHash() || current.BackupPrunedAt != nil {
		return errors.New("未核实本次升级成功记录")
	}
	tasks, err := a.history()
	if err != nil {
		return err
	}
	if len(tasks) == 0 || !reflect.DeepEqual(*current, tasks[0]) {
		return errors.New("当前任务与最新升级记录不一致")
	}
	for _, task := range tasks {
		if active(task.Phase) || task.Phase == "manual_recovery" || task.Phase == "rollback_failed" {
			return errors.New("存在未完成或待恢复的任务")
		}
	}
	protected := map[string]bool{}
	for _, rec := range a.planRecords() {
		if componentActive(rec.Plan.Phase) {
			return errors.New("组件维护尚未完成，暂停清理")
		}
		if rec.PlatformTask != "" && protectComponentPlan(rec) {
			protected[rec.PlatformTask] = true
		}
	}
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
	var failures []error
	for _, task := range tasks {
		if task.Phase != "succeeded" || task.DeploymentHash != current.DeploymentHash || task.BackupPrunedAt != nil || protected[task.ID] {
			continue
		}
		// 不完整的备份不占用保留名额。本次备份异常时停止全部清理。
		if err := a.validateAndPruneBackup(base, task, keep == 0); err != nil {
			if task.ID == id {
				return err
			}
			failures = append(failures, fmt.Errorf("任务 %s: %w", task.ID, err))
			continue
		}
		if keep > 0 {
			keep--
			continue
		}
		now := time.Now().UTC()
		task.BackupPrunedAt = &now
		// 只更新历史记录，不能覆盖 current.json 或改变任务结果。
		if err := atomicJSON(filepath.Join(a.StateDir, "tasks", task.ID+".json"), task); err != nil {
			return err
		}
	}
	return errors.Join(failures...)
}

func backupDir(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, errors.New("备份目录不存在或不是普通目录")
	}
	dir, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := dir.Stat("."); err != nil || !os.SameFile(info, opened) {
		dir.Close()
		return nil, errors.New("备份目录已变化")
	}
	return dir, nil
}

// 只处理代理写入的确切文件集合，含链接、附加文件或不匹配的现场记录时保留原目录。
func (a *Agent) validateAndPruneBackup(base *os.Root, task Task, remove bool) error {
	if !idPattern.MatchString(task.ID) || task.Backup != "web-"+task.ID || task.StartedAt.IsZero() || task.Before.Schema == "" || task.Before.Database != a.Deployment.Backup {
		return errors.New("无法核实备份归属")
	}
	dir, err := backupDir(base, task.Backup)
	if err != nil {
		return err
	}
	defer dir.Close()
	names := []string{"config.tar.gz", "before.json"}
	if a.Deployment.Mode != "native" {
		names = append(names, ".env")
	}
	switch a.Deployment.Backup {
	case "sqlite":
		names = append(names, "data.db")
	case "postgres":
		names = append(names, "visionnexus.dump")
	default:
		return errors.New("未识别的备份类型")
	}
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil || len(entries) != len(names) {
		return errors.New("备份目录内容不符合预期")
	}
	for _, name := range names {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || name == "before.json" && info.Size() > 64<<10 {
			return errors.New("备份文件异常")
		}
	}
	var before Site
	data, err := dir.ReadFile("before.json")
	if err != nil || json.Unmarshal(data, &before) != nil || before != task.Before {
		return errors.New("备份与任务现场记录不符")
	}
	if !remove {
		return nil
	}
	for _, name := range names {
		if err := dir.Remove(name); err != nil {
			return err
		}
	}
	return base.Remove(task.Backup)
}
