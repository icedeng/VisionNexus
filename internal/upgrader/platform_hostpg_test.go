package upgrader

import (
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostPostgresIdentityAndPassfile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{Root: root, Deployment: Deployment{Mode: "standalone", HostPostgres: true}}
	pass := filepath.Join(root, hostPassfile)
	if err := os.Mkdir(filepath.Dir(pass), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pass, []byte("test-only"), 0600); err != nil {
		t.Fatal(err)
	}
	app := containerInfo{}
	app.Config.Env = []string{"DB_DRIVER=postgres", "PGPASSFILE=/run/secrets/visionnexus.pgpass", ""}
	for _, dsn := range []string{"postgres://user:password@10.0.0.1:5432/db?sslmode=disable", "postgres://user@10.0.0.1:5432/db?sslmode=disable&host=other", "postgres://user@127.0.0.1:5432/db?sslmode=disable", "postgres://user@10.0.0.1:5432/db?sslmode=disable&passfile=other"} {
		app.Config.Env[2] = "VISIONNEXUS_DATABASE_DSN=" + dsn
		if _, err := a.hostConnection(app); err == nil {
			t.Fatal("接受了不支持的数据库配置")
		}
	}
	// 只使用网卡地址测试连接参数，不连接真实数据库。
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip string
	for _, addr := range addrs {
		if n, ok := addr.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			ip = n.IP.String()
			break
		}
	}
	if ip == "" {
		t.Skip("没有私网 IPv4 网卡")
	}
	app.Config.Env[2] = "VISIONNEXUS_DATABASE_DSN=postgres://user@" + ip + ":15432/db?sslmode=disable&default_query_exec_mode=describe_exec"
	oid := "42"
	a.runner = func(_ context.Context, _ io.Reader, _ io.Writer, args ...string) ([]byte, error) {
		if args[0] != "psql" {
			t.Fatal("不应执行其他命令")
		}
		u, err := url.Parse(args[5])
		if err != nil || u.Query().Get("passfile") != pass || strings.Contains(u.String(), "test-only") || u.Query().Has("default_query_exec_mode") {
			t.Fatal("代理连接参数异常")
		}
		return []byte("0.0.41|12345|" + oid + "|123.456\n"), nil
	}
	schema, dep, n, err := a.inspectHostPG(t.Context(), app, true)
	if err != nil || schema != "0.0.41" || dep == "" || n != 12345 {
		t.Fatal("未能登记本机 PostgreSQL", err)
	}
	if _, _, _, err = a.inspectHostPG(t.Context(), app, false); err != nil {
		t.Fatal(err)
	}
	oid = "43"
	if _, _, _, err = a.inspectHostPG(t.Context(), app, false); err == nil {
		t.Fatal("数据库替换后应重新登记")
	}
	if err = os.Chmod(pass, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = a.hostConnection(app); err == nil {
		t.Fatal("接受了其他用户可读的口令文件")
	}
}
