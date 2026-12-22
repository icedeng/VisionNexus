package upgrader

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestQuickWALBackupAndGuard(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"data", "backups"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	env := "VISIONNEXUS_IMAGE=visionnexus:v1.0.0\nVISIONNEXUS_SCHEMA_GUARD=\nOTHER=keep\n"
	for name, body := range map[string]string{"data/config.toml": "[Data.Database]\nDsn='./configs/data.db'\n", "data/zlm.ini": "[api]", "docker-compose.yml": "services: {}", ".env": env} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "data", "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE versions(id integer primary key,version text); INSERT INTO versions(version) VALUES('0.0.41')`); err != nil {
		t.Fatal(err)
	}
	agent := &Agent{Root: root, Deployment: Deployment{Mode: "quick", Backup: "sqlite"}}
	files, err := agent.configFiles()
	if err != nil {
		t.Fatal(err)
	}
	task := &Task{ID: newID()}
	task.Before = Site{Reference: "visionnexus:v1.0.0", Config: files.digest(), Env: Digest([]byte(env)), Schema: "0.0.41"}
	if err := agent.backup(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO versions(version) VALUES('0.0.42')`); err != nil {
		t.Fatal(err)
	}
	snapshot, err := sqliteReadOnly(filepath.Join(root, "backups", task.Backup, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.Close()
	var version string
	if err := snapshot.QueryRow(schemaQuery).Scan(&version); err != nil || version != "0.0.41" {
		t.Fatalf("快照错误 %q %v", version, err)
	}
	next, err := agent.nextEnv(task, Manifest{Image: "visionnexus:v1.0.1", Proof: Proof{SchemaTo: "0.0.41"}})
	if err != nil || string(next) != "VISIONNEXUS_IMAGE=visionnexus:v1.0.1\nVISIONNEXUS_SCHEMA_GUARD=0.0.41\nOTHER=keep\n" {
		t.Fatalf("环境文件保护失败 %q %v", next, err)
	}
	if _, err := setEnv([]byte(env+"  export VISIONNEXUS_IMAGE=x\n"), agent.imageKey(), task.Before.Reference, "other"); err == nil {
		t.Fatal("允许重复镜像标签")
	}
	if v, err := agent.sqliteSnapshot(t.Context(), ""); err != nil || v != "0.0.42" {
		t.Fatalf("实际结构未更新 %q %v", v, err)
	}
	if _, err := os.Stat(filepath.Join(root, "backups", task.Backup, "config.tar.gz")); err != nil {
		t.Fatal(err)
	}
	if task.Backup != "web-"+task.ID {
		t.Fatal("编号错误")
	}
}
