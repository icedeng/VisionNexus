//go:build unix

package upgrader

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeZLMFlowMigration(t *testing.T) {
	const play = "http://localhost:15123/webhook/on_play?media_server_id=local&secret=sample%2Bvalue"
	const original = "[general]\nflowThreshold=1024\n[hook]\non_flow_report=\non_play=" + play + "\n[rtc]\nport=30000\n\n"
	report := strings.Replace(play, "/on_play", "/on_flow_report", 1)
	rollback := strings.Replace(original, "1024", "0", 1)
	migrated := strings.Replace(rollback, "on_flow_report=", "on_flow_report="+report, 1)
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	for _, tc := range []struct{ name, mode, old string }{{"prod3", "standalone", crlf(original)}, {"lan", "production", original + "\n\n\n\n"}} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _, _ := setupAgent(t, "")
			a.Deployment.Mode = tc.mode
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(a.Root, path), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(mediaConfig, tc.old)
			before, err := a.backend.inspect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			task := &Task{ID: newID(), PreviousVersion: "v1.0.1-beta.6.1", Version: "v1.0.1-beta.7.1", TaskAudit: TaskAudit{Before: before, DeploymentHash: a.deploymentHash()}}
			if err := a.backup(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			check := func(data string, old bool, want string) {
				t.Helper()
				write(mediaConfig, crlf(data))
				now, err := a.backend.inspect(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if now.Config == before.Config {
					t.Fatal("原始摘要必须反映变化")
				}
				err = a.checkConfig(task, now.Config, old)
				if want == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sample") {
					t.Fatalf("预期拒绝 %s，实际 %v", want, err)
				}
			}
			check(migrated, false, "")
			check(rollback, true, "")
			check(rollback, false, "general.flowThreshold")
			check(strings.Replace(migrated, "port=30000", "port=40000", 1), false, "rtc.port")
			check(strings.Replace(migrated, "localhost", "example.org", 1), false, "hook.on_flow_report")
			check(strings.Replace(migrated, "sample", "changed", 1), false, "hook.on_flow_report")
			check(strings.Replace(migrated, "flowThreshold=0", "flowThreshold=0\nflowThreshold=1", 1), false, "general.flowThreshold")
			write("data/configs/config.toml", "different")
			check(migrated, false, "config.toml")
			write("data/configs/config.toml", "config")
			write(filepath.Join("backups", task.Backup, "config.tar.gz"), "corrupt")
			check(migrated, false, "配置快照")
		})
	}
}
