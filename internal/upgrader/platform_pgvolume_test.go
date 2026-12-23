package upgrader

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestStandalonePostgresVolume(t *testing.T) {
	const metadata = "local|local|0|site|pgdata|2026-12-21T03:18:15Z"
	meta := metadata
	a := Agent{Deployment: Deployment{Mode: "standalone", Project: "site"}}
	a.runner = func(_ context.Context, _ io.Reader, _ io.Writer, args ...string) ([]byte, error) {
		if !strings.HasPrefix(strings.Join(args, " "), "docker volume inspect site_pgdata --format ") {
			t.Fatal("检查了非本项目卷")
		}
		return []byte(meta), nil
	}
	ctx := context.Background()
	first, err := a.postgresVolume(ctx, "site_pgdata")
	if err != nil || first != "volume:site_pgdata@2026-12-21T03:18:15Z" {
		t.Fatal(first, err)
	}
	meta = strings.Replace(metadata, "12-21", "12-22", 1)
	if second, err := a.postgresVolume(ctx, "site_pgdata"); err != nil || first == second {
		t.Fatal("未区分同名重建的卷")
	}
	for _, change := range [][2]string{{"local|local", "nfs|local"}, {"|0|", "|1|"}, {"|site|", "|other|"}, {"|pgdata|", "|other|"}, {"2026-12-21T03:18:15Z", ""}} {
		meta = strings.Replace(metadata, change[0], change[1], 1)
		if _, err := a.postgresVolume(ctx, "site_pgdata"); err == nil {
			t.Fatal("接受了不匹配的卷", meta)
		}
	}
	meta = metadata
	if _, err := a.postgresVolume(ctx, "other_pgdata"); err == nil {
		t.Fatal("接受了其他项目的卷")
	}
	a.Deployment.Mode = "production"
	if _, err := a.postgresVolume(ctx, "site_pgdata"); err == nil {
		t.Fatal("生产模式应保持原有挂载限制")
	}
}
