package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type containerInfo struct {
	ID     string `json:"Id"`
	Image  string
	Config struct {
		Image  string
		Labels map[string]string
		Env    []string
	}
	State struct {
		Running   bool
		StartedAt string
		Health    struct{ Status string }
	}
	Mounts []struct {
		Type, Name, Driver, Source, Destination string
		RW                                      bool
	}
}

func (c containerInfo) env(key string) string {
	for _, pair := range c.Config.Env {
		if v, ok := strings.CutPrefix(pair, key+"="); ok {
			return v
		}
	}
	return ""
}
func (a *Agent) container(ctx context.Context, service string, healthy bool) (containerInfo, error) {
	var info containerInfo
	project := a.Deployment.Project
	ids, err := a.docker(ctx, "ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service="+service)
	id := strings.TrimSpace(string(ids))
	if err != nil || !digestPattern.MatchString(id) {
		return info, fmt.Errorf("服务 %s 没有唯一匹配的容器", service)
	}
	b, err := a.docker(ctx, "inspect", "--type", "container", "--format", "{{json .}}", id)
	if err != nil || json.Unmarshal(b, &info) != nil || id != info.ID {
		return info, errors.New("容器元数据读取失败")
	}
	labels := info.Config.Labels
	if labels["com.docker.compose.project"] != project || labels["com.docker.compose.service"] != service || labels["com.docker.compose.project.working_dir"] != a.Root || labels["com.docker.compose.project.config_files"] != filepath.Join(a.Root, "docker-compose.yml") {
		return info, errors.New("容器项目、服务或编排文件与登记不符")
	}
	if healthy && (!info.State.Running || info.State.Health.Status != "healthy") {
		return info, fmt.Errorf("服务 %s 尚未通过健康检查", service)
	}
	return info, nil
}
func (a *Agent) checkImage(ctx context.Context, reference, id string) error {
	b, err := a.docker(ctx, "image", "inspect", reference, "--format", "{{.Id}}|{{.Architecture}}|{{.Os}}")
	if err != nil || strings.TrimSpace(string(b)) != id+"|"+a.Deployment.Architecture+"|linux" {
		return errors.New("镜像标识或架构与登记不符")
	}
	return nil
}

// 仅允许默认本地卷。local 驱动也能通过选项挂载宿主目录或网络盘，因此须同时核对选项。
func (a *Agent) checkSocketVolume(ctx context.Context, name, container string, healthy bool) error {
	meta, err := a.docker(ctx, "volume", "inspect", name, "--format", "{{.Driver}}|{{.Scope}}|{{len .Options}}")
	if err != nil || strings.TrimSpace(string(meta)) != "local|local|0" {
		return errors.New("代理通信卷必须是未配置挂载选项的本地卷")
	}
	// 故障回退时目标应用可能已经停止，不能依赖容器内的命令。健康复核时再验证两端目录。
	if healthy {
		dir := filepath.Join(a.StateDir, "socket")
		if err := realDirectory(dir); err != nil {
			return err
		}
		local, err := a.run(ctx, nil, nil, "stat", "-c", "%d:%i", dir)
		if err != nil || len(local) == 0 {
			return errors.New("无法核对代理通信目录")
		}
		remote, err := a.docker(ctx, "exec", container, "stat", "-c", "%d:%i", "/app/upgrader")
		if err != nil || strings.TrimSpace(string(local)) != strings.TrimSpace(string(remote)) {
			return errors.New("应用与代理未挂载同一通信目录")
		}
	}
	return nil
}

// Docker Desktop 的独立三服务可使用 Compose 创建的 pgdata 卷。登记创建时间，防止同名重建后沿用旧清单。
func (a *Agent) postgresVolume(ctx context.Context, name string) (string, error) {
	d := a.Deployment
	if d.Mode != "standalone" || d.HostPostgres || name != d.Project+"_pgdata" {
		return "", errors.New("数据库卷与独立三服务项目不匹配")
	}
	const format = `{{.Driver}}|{{.Scope}}|{{len .Options}}|{{index .Labels "com.docker.compose.project"}}|{{index .Labels "com.docker.compose.volume"}}|{{.CreatedAt}}`
	meta, err := a.docker(ctx, "volume", "inspect", name, "--format", format)
	created, ok := strings.CutPrefix(strings.TrimSpace(string(meta)), "local|local|0|"+d.Project+"|pgdata|")
	if err != nil || !ok || created == "" {
		return "", errors.New("无法确认 PostgreSQL 卷归属或本地存储方式")
	}
	return "volume:" + name + "@" + created, nil
}

func (a *Agent) dockerSite(ctx context.Context, healthy, discover bool) (s Site, err error) {
	d := a.Deployment
	if os.Getenv("DOCKER_HOST") != "" || os.Getenv("DOCKER_CONTEXT") != "" {
		return s, errors.New("请使用本机默认 Docker 引擎")
	}
	endpoint, e := a.docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if e != nil || strings.TrimSpace(string(endpoint)) != "unix:///var/run/docker.sock" {
		return s, errors.New("Docker 引擎并非已登记的本机套接字")
	}
	compose, err := os.ReadFile(filepath.Join(a.Root, "docker-compose.yml"))
	if err != nil || Digest(compose) != d.ComposeDigest {
		return s, errors.New("编排文件已变化，请重新核实并登记")
	}
	if !strings.Contains(string(compose), "VISIONNEXUS_SCHEMA_GUARD:") {
		return s, errors.New("编排缺少禁止自动迁移的环境配置")
	}
	env, err := os.ReadFile(filepath.Join(a.Root, ".env"))
	if err != nil {
		return s, errors.New("无法读取应用环境")
	}
	s.Env = Digest(env)
	app, err := a.container(ctx, d.Service, healthy)
	if err != nil {
		return s, err
	}
	s.Image = app.Image
	s.Reference = app.Config.Image
	if app.env("VISIONNEXUS_DEPLOYMENT") != d.Mode || app.env("VISIONNEXUS_UPGRADER_SOCKET") != "/app/upgrader/agent.sock" {
		return s, errors.New("应用部署标识或升级套接字未生效")
	}
	if !strings.HasPrefix(s.Image, "sha256:") || !digestPattern.MatchString(strings.TrimPrefix(s.Image, "sha256:")) || strings.HasPrefix(s.Reference, "-") || s.Reference == "" {
		return s, errors.New("当前镜像标识无效")
	}
	if err := a.checkImage(ctx, s.Reference, s.Image); err != nil {
		return s, err
	}
	mounts := map[string]string{}
	socket := d.Service + ":/app/upgrader"
	pgdata := d.Postgres + ":/var/lib/postgresql/data"
	pgSource := filepath.Join(a.Root, "data/postgres")
	socketSource := filepath.Join(a.Root, "upgrader/socket") + ":ro"
	add := func(service string, c containerInfo) error {
		for _, m := range c.Mounts {
			key := service + ":" + m.Destination
			if key == pgdata && m.Type == "volume" && m.Driver == "local" && m.RW {
				source, err := a.postgresVolume(ctx, m.Name)
				if err != nil {
					return err
				}
				pgSource = source
				mounts[key] = source
				continue
			}
			// Docker Desktop 的共享目录不提供 Linux 套接字语义。通信目录必须只读。
			if key == socket && m.Type == "volume" && m.Driver == "local" && !m.RW && m.Name == d.Project+"_upgrader-socket" {
				if err := a.checkSocketVolume(ctx, m.Name, c.ID, healthy); err != nil {
					return err
				}
				socketSource = "volume:" + m.Name + ":ro"
				mounts[key] = socketSource
				continue
			}
			if m.Type != "bind" || !strings.HasPrefix(m.Source, a.Root+string(os.PathSeparator)) || m.Destination == "/var/run/docker.sock" {
				return errors.New("存在未支持的卷或外部宿主机映射")
			}
			real, e := filepath.EvalSymlinks(m.Source)
			if e != nil || real != m.Source {
				return errors.New("挂载源缺失或含链接")
			}
			mounts[key] = m.Source
			if !m.RW {
				mounts[key] += ":ro"
			}
		}
		return nil
	}
	if err := add(d.Service, app); err != nil {
		return s, err
	}
	if mounts[socket] != socketSource {
		return s, errors.New("应用未只读挂载登记的代理通信目录")
	}
	required := map[string]string{}
	if d.Mode == "quick" {
		required[d.Service+":/opt/media/bin/configs"] = "data"
		if app.env("VISIONNEXUS_DATABASE_DSN") != "" || app.env("DB_NAME") != "" || app.env("DB_HOST") != "" {
			return s, errors.New("快速部署外部数据库需专项备份方案")
		}
	} else {
		media, e := a.container(ctx, d.Media, true)
		if e != nil {
			return s, e
		}
		if e = add(d.Media, media); e != nil {
			return s, e
		}
		required[d.Service+":/app/configs"] = "data/configs"
		required[d.Service+":/app/configs/recordings"] = "data/recordings"
		required[d.Media+":/opt/media/conf"] = "data/zlm-config"
		required[d.Media+":/app/configs/recordings"] = "data/recordings"
		if app.env("VISIONNEXUS_MEDIA_IP") != d.Media {
			return s, errors.New("媒体服务与登记不符")
		}
		var dependency string
		var n int64
		if d.HostPostgres {
			if mounts[d.Service+":/run/secrets/visionnexus.pgpass"] != filepath.Join(a.Root, hostPassfile)+":ro" {
				return s, errors.New("宿主库密码文件未按约定只读挂载")
			}
			s.Schema, dependency, n, e = a.inspectHostPG(ctx, app, discover)
			if e != nil {
				return s, e
			}
		} else {
			db, e := a.container(ctx, d.Postgres, true)
			if e != nil {
				return s, e
			}
			if e = add(d.Postgres, db); e != nil {
				return s, e
			}
			if mounts[pgdata] != pgSource {
				return s, errors.New("PostgreSQL 数据挂载与部署目录或项目卷不一致")
			}
			dsn, e := url.Parse(app.env("VISIONNEXUS_DATABASE_DSN"))
			if e != nil || dsn.Scheme != "postgres" || dsn.Host != d.Postgres+":5432" || dsn.Path != "/"+db.env("POSTGRES_DB") {
				return s, errors.New("依赖服务或数据库与登记不符")
			}
			dependency = db.ID + "|" + db.State.StartedAt
			schema, e := a.docker(ctx, "exec", db.ID, "sh", "-c", `exec psql -XqAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:?}" -d "${POSTGRES_DB:?}" -c 'SELECT version FROM versions ORDER BY id DESC LIMIT 1'`)
			if e != nil {
				return s, errors.New("无法独立读取 PostgreSQL 结构")
			}
			s.Schema = strings.TrimPrefix(strings.TrimSpace(string(schema)), "v")
			if healthy {
				size, e := a.docker(ctx, "exec", db.ID, "sh", "-c", `exec psql -XqAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:?}" -d "${POSTGRES_DB:?}" -c 'SELECT pg_database_size(current_database())'`)
				if e != nil {
					return s, errors.New("PostgreSQL 数据量读取失败")
				}
				n, e = strconv.ParseInt(strings.TrimSpace(string(size)), 10, 64)
				if e != nil {
					return s, errors.New("PostgreSQL 数据量无效")
				}
			}
		}
		s.Dependencies = Digest([]byte(dependency + "|" + media.ID + "|" + media.State.StartedAt))
		if healthy {
			if n <= 0 || !space(filepath.Join(a.Root, "backups"), n) {
				return s, errors.New("PostgreSQL 备份容量无法确认或不足")
			}
			if !discover && d.Mode == "production" {
				if _, e := a.run(ctx, nil, nil, "./check-storage.sh"); e != nil {
					return s, errors.New("生产挂载及存储校验失败")
				}
			}
		}
	}
	for k, relative := range required {
		if mounts[k] != filepath.Join(a.Root, relative) {
			return s, fmt.Errorf("挂载 %s 与部署目录不一致", k)
		}
	}
	if discover {
		a.Deployment.Mounts = mounts
		d.Mounts = mounts
	} else if !maps.Equal(mounts, d.Mounts) {
		return s, errors.New("数据挂载已变化")
	}
	if healthy {
		key := a.imageKey()
		ref := s.Reference
		if d.Mode != "quick" {
			ref = strings.TrimPrefix(ref, "visionnexus-v1-service:")
		}
		if _, err := setEnv(env, key, ref, ref); err != nil {
			return s, err
		}
		if _, err := setEnv(env, "VISIONNEXUS_SCHEMA_GUARD", app.env("VISIONNEXUS_SCHEMA_GUARD"), ""); err != nil {
			return s, err
		}
	}
	return s, nil
}
func space(path string, need int64) bool {
	available, err := freeBytes(path)
	return err == nil && available-(1<<30) >= need
}
func (a *Agent) imageKey() string {
	if a.Deployment.Mode == "quick" {
		return "VISIONNEXUS_IMAGE"
	}
	return "VISIONNEXUS_SERVICE_IMAGE_TAG"
}
func setEnv(body []byte, key, old, next string) ([]byte, error) {
	re := regexp.MustCompile(`(?m)^[\t ]*(?:export[\t ]+)?` + regexp.QuoteMeta(key) + `[\t ]*=.*$`)
	matches := re.FindAll(body, -1)
	if len(matches) != 1 || string(matches[0]) != key+"="+old {
		return nil, fmt.Errorf("环境参数 %s 缺失、重复或与运行值不符", key)
	}
	return re.ReplaceAllLiteral(body, []byte(key+"="+next)), nil
}
func (a *Agent) previousEnv(t *Task) ([]byte, error) {
	if t.Backup != "web-"+t.ID || !idPattern.MatchString(t.ID) {
		return nil, errors.New("备份编号无效")
	}
	b, err := os.ReadFile(filepath.Join(a.Root, "backups", t.Backup, ".env"))
	if err != nil || Digest(b) != t.Before.Env {
		return nil, errors.New("环境备份缺失或已变化")
	}
	return b, nil
}
func (a *Agent) nextEnv(t *Task, m Manifest) ([]byte, error) {
	env, err := a.previousEnv(t)
	if err != nil {
		return nil, err
	}
	ref, next := t.Before.Reference, m.Image
	if a.Deployment.Mode != "quick" {
		ref = strings.TrimPrefix(ref, "visionnexus-v1-service:")
		next = m.Version
	}
	env, err = setEnv(env, a.imageKey(), ref, next)
	if err != nil {
		return nil, err
	}
	guard := regexp.MustCompile(`(?m)^VISIONNEXUS_SCHEMA_GUARD=(.*)$`).FindSubmatch(env)
	if len(guard) != 2 || !validSchema.MatchString(m.SchemaTo) {
		return nil, errors.New("缺少结构保护配置")
	}
	return setEnv(env, "VISIONNEXUS_SCHEMA_GUARD", string(guard[1]), m.SchemaTo)
}
func (a *Agent) prepareDocker(ctx context.Context, t *Task, m Manifest, dir string) error {
	env, err := a.nextEnv(t, m)
	if err != nil {
		return err
	}
	if err := a.renderedTarget(ctx, env, m); err != nil {
		return err
	}
	root, err := a.docker(ctx, "info", "--format", "{{.DockerRootDir}}")
	if err != nil || !space(strings.TrimSpace(string(root)), 2*m.Size) {
		return errors.New("Docker 存储空间不足或无法确认")
	}
	if m.Image == t.Before.Reference || m.ImageID == t.Before.Image {
		return errors.New("目标镜像与现有标签或内容冲突")
	}
	if _, err := a.docker(ctx, "image", "inspect", m.Image, "--format", "{{.Id}}"); err != nil {
		// inspect 失败也可能是守护进程出错，必须再确认该标签确实空闲。
		found, e := a.docker(ctx, "image", "ls", "--quiet", "--no-trunc", m.Image)
		if e != nil || len(found) != 0 {
			return errors.New("目标镜像标签不可用")
		}
		if _, e := a.docker(ctx, "load", "--input", filepath.Join(dir, "image.tar")); e != nil {
			return errors.New("无法导入已校验镜像")
		}
	}
	if err := a.checkImage(ctx, m.Image, m.ImageID); err != nil {
		return err
	}
	t.TargetImage = m.ImageID
	t.TargetEnv = Digest(env)
	return nil
}
func (a *Agent) applyDocker(ctx context.Context, expected string, next []byte) error {
	envPath := filepath.Join(a.Root, ".env")
	env, err := os.ReadFile(envPath)
	if err != nil || Digest(env) != expected {
		return errors.New("环境文件在切换前已变化")
	}
	if err := atomicWrite(envPath, next); err != nil {
		return err
	}
	_, err = a.docker(ctx, "compose", "-p", a.Deployment.Project, "--env-file", ".env", "-f", "docker-compose.yml", "up", "-d", "--no-deps", "--no-build", "--pull", "never", "--wait", "--wait-timeout", "180", a.Deployment.Service)
	if err != nil {
		return errors.New("应用容器重建失败")
	}
	return nil
}

// 在启动命令之前检查 Compose 渲染结果。只看模板里是否出现变量无法证明保护值实际传给了应用。
func (a *Agent) renderedTarget(ctx context.Context, env []byte, m Manifest) error {
	f, err := os.CreateTemp(a.StateDir, ".target-*.env")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(env)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	command := []string{"compose", "-p", a.Deployment.Project, "--env-file", f.Name(), "-f", "docker-compose.yml", "config", "--format", "json"}
	output, err := a.docker(ctx, command...)
	if err != nil {
		return errors.New("无法验证目标应用的 Compose 配置")
	}
	var rendered struct {
		Services map[string]struct {
			Image       string
			Environment map[string]*string
		}
	}
	if json.Unmarshal(output, &rendered) != nil {
		return errors.New("无法解析目标应用配置")
	}
	app := rendered.Services[a.Deployment.Service]
	if app.Image != m.Image {
		return errors.New("目标服务未引用签名镜像")
	}
	for key, want := range map[string]string{"VISIONNEXUS_SCHEMA_GUARD": m.SchemaTo, "VISIONNEXUS_UPGRADER_SOCKET": "/app/upgrader/agent.sock", "VISIONNEXUS_DEPLOYMENT": a.Deployment.Mode} {
		if actual := app.Environment[key]; actual == nil || *actual != want {
			return fmt.Errorf("目标服务缺少 %s 的有效配置", key)
		}
	}
	return nil
}
