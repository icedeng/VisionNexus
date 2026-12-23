package upgrader

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const hostPassfile = "secrets/visionnexus.pgpass"

var pgName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// 只接受本机已有的 PostgreSQL。连接目标从已登记的应用配置独立核对，禁止传入密码、连接覆盖或脚本。
func (a *Agent) hostConnection(app containerInfo) (string, error) {
	u, err := url.Parse(app.env("VISIONNEXUS_DATABASE_DSN"))
	if err != nil || u.Scheme != "postgres" || u.User == nil || !pgName.MatchString(u.User.Username()) || !pgName.MatchString(strings.TrimPrefix(u.Path, "/")) || u.Fragment != "" || app.env("DB_DRIVER") != "postgres" || app.env("PGPASSFILE") != "/run/secrets/visionnexus.pgpass" {
		return "", errors.New("宿主 PostgreSQL 连接配置不符")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	_, password := u.User.Password()
	ip := net.ParseIP(u.Hostname())
	if err != nil || port == 0 || password || ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return "", errors.New("宿主 PostgreSQL 需要私网 IPv4、端口和独立密码文件")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Get("sslmode") != "disable" {
		return "", errors.New("宿主 PostgreSQL 连接参数无效")
	}
	for k, v := range q {
		if len(v) != 1 || (k != "sslmode" && k != "TimeZone" && k != "application_name" && k != "default_query_exec_mode" && k != "connect_timeout") {
			return "", errors.New("宿主 PostgreSQL 存在未登记的连接参数")
		}
	}
	for _, e := range app.Config.Env {
		if strings.HasPrefix(e, "PG") && !strings.HasPrefix(e, "PGPASSFILE=") || strings.HasPrefix(e, "DB_") && !strings.HasPrefix(e, "DB_DRIVER=") {
			return "", errors.New("宿主 PostgreSQL 连接环境存在覆盖")
		}
	}
	addrs, err := net.InterfaceAddrs()
	local := false
	for _, addr := range addrs {
		if n, ok := addr.(*net.IPNet); ok && n.IP.Equal(ip) {
			local = true
		}
	}
	if err != nil || !local {
		return "", errors.New("数据库地址不属于本机网卡")
	}
	pass := filepath.Join(a.Root, hostPassfile)
	st, err := os.Lstat(pass)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() == 0 || realDirectory(filepath.Dir(pass)) != nil {
		return "", errors.New("数据库密码文件缺失或权限异常")
	}
	u.RawQuery = url.Values{"passfile": {pass}, "connect_timeout": {"5"}, "sslmode": {"disable"}}.Encode()
	return u.String(), nil
}

func (a *Agent) inspectHostPG(ctx context.Context, app containerInfo, discover bool) (string, string, int64, error) {
	conn, err := a.hostConnection(app)
	if err != nil {
		return "", "", 0, err
	}
	const query = `SELECT (SELECT version FROM public.versions ORDER BY id DESC LIMIT 1), pg_database_size(current_database()), oid, extract(epoch from pg_postmaster_start_time()) FROM pg_database WHERE datname=current_database() AND NOT pg_is_in_recovery()`
	b, err := a.run(ctx, nil, nil, "psql", "-XwqAt", "-v", "ON_ERROR_STOP=1", "-d", conn, "-c", query)
	fields := strings.Split(strings.TrimSpace(string(b)), "|")
	if err != nil || len(fields) != 4 || fields[2] == "" || fields[3] == "" {
		return "", "", 0, errors.New("无法独立核对宿主 PostgreSQL 结构与实例")
	}
	size, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || size <= 0 {
		return "", "", 0, errors.New("无法确认宿主 PostgreSQL 数据量")
	}
	id := Digest([]byte(conn + "|" + fields[2]))
	if discover {
		a.Deployment.HostDatabase = id
	} else if id != a.Deployment.HostDatabase {
		return "", "", 0, errors.New("宿主 PostgreSQL 连接或数据库标识已变化")
	}
	return strings.TrimPrefix(fields[0], "v"), id + "|" + fields[3], size, nil
}
