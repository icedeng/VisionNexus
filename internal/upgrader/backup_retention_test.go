package upgrader

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPendingReleases(t *testing.T) {
	current := Target{Version: "v1.0.1-beta.5"}
	var items []CatalogItem
	for _, v := range []string{"v1.0.1-beta.3", "v1.0.1-beta.4", current.Version, "v1.0.1-beta.10", "v1.0.1", "v1.0.0"} {
		items = append(items, CatalogItem{Release: Release{Manifest: Manifest{Version: v}}})
	}
	items[2].Build = "different"
	items[3].FromVersions = []string{current.Version}
	items[5].FromVersions = []string{current.Version}
	items[5].ReplacesVersion = current.Version
	got := pendingReleases(items, current)
	if len(got) != 4 || got[0].Build != "different" || !got[1].CanInstall(current.Version) || got[2].CanInstall(current.Version) || got[3].ReplacesVersion != current.Version {
		t.Fatalf("候选包过滤异常: %+v", got)
	}
}

func TestBackupPolicy(t *testing.T) {
	root := t.TempDir()
	c := NewCenter(root, "", nil)
	p := c.Policy()
	if p.BackupKeep != 0 {
		t.Fatal("默认应保留全部")
	}
	for _, n := range []int{-1, 101} {
		p.BackupKeep = n
		if c.SetPolicy(t.Context(), p, "admin") == nil {
			t.Fatalf("接受了无效数量 %d", n)
		}
	}
	p.BackupKeep = 100
	if err := c.SetPolicy(t.Context(), p, "admin"); err != nil {
		t.Fatal(err)
	}
	c = NewCenter(root, "", nil)
	var probe Probe
	c.Authorize(&probe)
	if probe.BackupKeep != 100 || probe.PolicyVersion != 1 || c.Policy().installPolicy().BackupKeep != 0 {
		t.Fatal("离线策略未持久化、未传给代理或改变了安装授权字段")
	}
}

func savedBackup(t *testing.T, a *Agent, phase string, age int) Task {
	t.Helper()
	task := Task{ID: newID(), StartedAt: time.Now().UTC().Add(-time.Duration(age) * time.Hour)}
	task.Backup = "web-" + task.ID
	task.DeploymentHash = a.deploymentHash()
	task.Before = Site{Database: a.Deployment.Backup, Schema: "0.0.41", Image: "previous"}
	dir := filepath.Join(a.Root, "backups", task.Backup)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := atomicJSON(filepath.Join(dir, "before.json"), task.Before); err != nil {
		t.Fatal(err)
	}
	files := []string{"config.tar.gz", "data.db"}
	if a.Deployment.Backup == "postgres" {
		files = []string{"config.tar.gz", ".env", "visionnexus.dump"}
	}
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("backup"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.save(&task, phase, phase); err != nil {
		t.Fatal(err)
	}
	return task
}

func TestBackupRetention(t *testing.T) {
	root := t.TempDir()
	a := &Agent{Root: root, StateDir: filepath.Join(root, "upgrader")}
	if err := os.MkdirAll(filepath.Join(a.StateDir, "tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	a.Deployment = Deployment{Verified: true, Mode: "native", Backup: "sqlite"}
	other := savedBackup(t, a, "succeeded", 8)
	a.Deployment.Service = "current"
	old := savedBackup(t, a, "succeeded", 7)
	failed := savedBackup(t, a, "failed", 6)
	rolled := savedBackup(t, a, "rolled_back", 5)
	previous := savedBackup(t, a, "succeeded", 4)
	current := savedBackup(t, a, "succeeded", 1)
	base := filepath.Join(root, "backups")
	for _, name := range []string{"daily", "weekly"} {
		if err := os.Mkdir(filepath.Join(base, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.pruneBackups(current.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(base, old.Backup)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.pruneBackups(current.ID, 2); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(base, old.Backup)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("未清理旧备份: %v", err)
	}
	for _, name := range []string{other.Backup, failed.Backup, rolled.Backup, previous.Backup, current.Backup, "daily", "weekly"} {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	var history Task
	if readJSON(filepath.Join(a.StateDir, "tasks", old.ID+".json"), &history) != nil || history.BackupPrunedAt == nil || history.Backup != old.Backup || history.Phase != "succeeded" || a.readTask().ID != current.ID {
		t.Fatal("清理后历史或当前任务错误")
	}
}

func TestUnsafeBackupRetention(t *testing.T) {
	for _, problem := range []string{"extra", "symlink", "before", "incomplete-current", "recovery", "history", "root-link"} {
		t.Run(problem, func(t *testing.T) {
			root := t.TempDir()
			a := &Agent{Root: root, StateDir: filepath.Join(root, "upgrader"), Deployment: Deployment{Verified: true, Mode: "native", Backup: "sqlite"}}
			if err := os.MkdirAll(filepath.Join(a.StateDir, "tasks"), 0700); err != nil {
				t.Fatal(err)
			}
			old := savedBackup(t, a, "succeeded", 3)
			if problem == "recovery" {
				savedBackup(t, a, "manual_recovery", 2)
			}
			current := savedBackup(t, a, "succeeded", 1)
			base := filepath.Join(root, "backups")
			dir := filepath.Join(base, old.Backup)
			var err error
			switch problem {
			case "extra":
				err = os.WriteFile(filepath.Join(dir, "notes"), []byte("manual"), 0600)
			case "symlink":
				if err = os.Remove(filepath.Join(dir, "data.db")); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink("config.tar.gz", filepath.Join(dir, "data.db"))
			case "before":
				err = atomicJSON(filepath.Join(dir, "before.json"), Site{})
			case "incomplete-current":
				err = os.Remove(filepath.Join(base, current.Backup, "data.db"))
			case "history":
				err = os.WriteFile(filepath.Join(a.StateDir, "tasks", old.ID+".json"), []byte("{"), 0600)
			case "root-link":
				if err = os.Rename(base, base+"-other"); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(base+"-other", base)
			}
			if err != nil {
				t.Fatal(err)
			}
			if a.pruneBackups(current.ID, 1) == nil {
				t.Fatal("未识别异常")
			}
			if _, err := os.Stat(filepath.Join(dir, "config.tar.gz")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
