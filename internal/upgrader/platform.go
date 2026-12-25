package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Deployment 仅由宿主机登记。应用和网页不能指定路径、容器、备份命令或服务名。
type Deployment struct {
	Root          string            `json:"root"`
	Mode          string            `json:"mode"`
	OS            string            `json:"os"`
	Architecture  string            `json:"architecture"`
	Project       string            `json:"project,omitempty"`
	Service       string            `json:"service"`
	Postgres      string            `json:"postgres,omitempty"`
	HostPostgres  bool              `json:"host_postgres,omitempty"`
	HostDatabase  string            `json:"host_database,omitempty"`
	Media         string            `json:"media,omitempty"`
	HealthURL     string            `json:"health_url"`
	Mounts        map[string]string `json:"mounts"`
	Backup        string            `json:"backup"`
	ComposeDigest string            `json:"compose_sha256,omitempty"`
	Verified      bool              `json:"verified"`
}

// Site 仅记录不可变标识和摘要，避免任务历史携带环境文件或数据库凭据。
type Site struct {
	Image        string `json:"image"`
	Reference    string `json:"reference"`
	Config       string `json:"config"`
	Env          string `json:"env"`
	Dependencies string `json:"dependencies"`
	Database     string `json:"database"`
	Schema       string `json:"schema"`
}

func (a *Agent) lock() (*os.File, error) { return ExclusiveLock(a.LockPath) }
func ExclusiveLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, errors.New("另一个发布或维护任务正在执行")
	}
	return f, nil
}

var serviceName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,100}$`)

func (d Deployment) validate(root string) error {
	if d.Root != root || !filepath.IsAbs(root) || filepath.Clean(root) != root || !serviceName.MatchString(d.Service) {
		return errors.New("登记路径或应用服务名称无效")
	}
	u, err := url.Parse(d.HealthURL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Port() == "" || u.Path != "/health" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("仅允许登记本机 127.0.0.1 健康检查地址")
	}
	if d.Architecture != "amd64" && d.Architecture != "arm64" {
		return errors.New("尚未支持此架构")
	}
	if d.HostPostgres && (d.Mode != "standalone" || d.Verified && !digestPattern.MatchString(d.HostDatabase)) || !d.HostPostgres && d.HostDatabase != "" {
		return errors.New("仅独立三服务可登记宿主 PostgreSQL")
	}
	switch d.Mode {
	case "native":
		if d.OS != runtime.GOOS || d.Architecture != runtime.GOARCH || d.OS != "linux" && d.OS != "darwin" && d.OS != "windows" || d.Backup != "sqlite" {
			return errors.New("原生服务平台或备份方式不受支持")
		}
		if d.OS == "windows" && d.Service != "VisionNexus" {
			return errors.New("Windows 应用服务名应为 VisionNexus")
		}
	case "quick", "production", "standalone":
		if runtime.GOOS != "linux" || d.OS != "linux" || !serviceName.MatchString(d.Project) {
			return errors.New("仅已验收 Linux 宿主机可使用 Docker 代理")
		}
		if d.Mode == "quick" {
			if d.Backup != "sqlite" {
				return errors.New("快速部署仅支持内置 SQLite")
			}
		} else if !serviceName.MatchString(d.Postgres) || !serviceName.MatchString(d.Media) || d.Backup != "postgres" || d.Service == d.Postgres || d.Service == d.Media || d.Postgres == d.Media {
			return errors.New("三服务名称或备份方式无效")
		}
		if d.Verified && !digestPattern.MatchString(d.ComposeDigest) {
			return errors.New("缺少受控编排文件摘要")
		}
	default:
		return errors.New("尚未登记部署方式")
	}
	return nil
}
func (a *Agent) loadDeployment() error {
	path := filepath.Join(a.StateDir, "deployment.json")
	body, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var d Deployment
	if err := json.Unmarshal(body, &d); err != nil {
		return errors.New("部署清单损坏，请重新核对")
	}
	if !d.Verified {
		return nil
	}
	if err := d.validate(a.Root); err != nil {
		return err
	}
	a.Deployment = d
	a.HealthURL = d.HealthURL
	return nil
}

// Discover 只读取配置、实际容器和结构版本。输出需由运维在演练后以摘要二次确认。
func (a *Agent) Discover(ctx context.Context, d Deployment) (Deployment, string, error) {
	d.Root = a.Root
	d.Verified = false
	d.OS = runtime.GOOS
	d.Architecture = runtime.GOARCH
	d.Mounts = map[string]string{}
	d.Backup = "sqlite"
	if d.Mode == "native" {
		d.Mounts["configs"] = "configs"
	} else {
		if d.Mode != "quick" {
			d.Backup = "postgres"
		}
		b, err := os.ReadFile(filepath.Join(a.Root, "docker-compose.yml"))
		if err != nil {
			return d, "", err
		}
		d.ComposeDigest = Digest(b)
	}
	if err := d.validate(a.Root); err != nil {
		return d, "", err
	}
	a.Deployment = d
	if d.Mode != "native" {
		info, err := a.container(ctx, d.Service, true)
		if err != nil {
			return d, "", err
		}
		arch, err := a.docker(ctx, "image", "inspect", info.Image, "--format", "{{.Architecture}}")
		if err != nil {
			return d, "", errors.New("无法确定实际应用镜像架构")
		}
		d.Architecture = strings.TrimSpace(string(arch))
		a.Deployment = d
	}
	if _, err := a.site(ctx, true, true); err != nil {
		return d, "", err
	}
	d = a.Deployment
	d.Verified = true
	if err := d.validate(a.Root); err != nil {
		return d, "", err
	}
	b, err := json.Marshal(d)
	return d, Digest(b), err
}
func (a *Agent) Register(ctx context.Context, d Deployment, confirmation string) error {
	f, err := a.lock()
	if err != nil {
		return err
	}
	defer unlock(f)
	current, err := a.checkedTask()
	if err != nil {
		return err
	}
	if a.componentBusy() || current != nil && (active(current.Phase) || current.Phase == "manual_recovery" || current.Phase == "rollback_failed") {
		return errors.New("存在未完成或需恢复的任务，不能变更登记")
	}
	found, id, err := a.Discover(ctx, d)
	if err != nil {
		return err
	}
	if confirmation != id {
		return errors.New("登记摘要不匹配，请重新探测并核对")
	}
	return atomicJSON(filepath.Join(a.StateDir, "deployment.json"), found)
}

func (a *Agent) inspect(ctx context.Context) (Site, error) { return a.site(ctx, true, false) }
func (a *Agent) site(ctx context.Context, healthy, discover bool) (Site, error) {
	d := a.Deployment
	if !discover && !d.Verified {
		return Site{}, errors.New("部署尚未登记或未完成平台验收")
	}
	if err := d.validate(a.Root); err != nil {
		return Site{}, err
	}
	for _, p := range []string{a.Root, a.StateDir, filepath.Join(a.Root, "backups"), filepath.Join(a.Root, a.configPath())} {
		if err := realDirectory(p); err != nil {
			return Site{}, err
		}
	}
	if !discover {
		var onDisk Deployment
		b, err := os.ReadFile(filepath.Join(a.StateDir, "deployment.json"))
		if err != nil || json.Unmarshal(b, &onDisk) != nil {
			return Site{}, errors.New("无法确认登记信息")
		}
		expected, _ := json.Marshal(d)
		actual, _ := json.Marshal(onDisk)
		if Digest(actual) != Digest(expected) {
			return Site{}, errors.New("部署登记已变更，请重启代理")
		}
	}
	var s Site
	var err error
	if d.Mode == "native" {
		s, err = a.nativeSite(ctx, healthy)
	} else {
		s, err = a.dockerSite(ctx, healthy, discover)
	}
	if err != nil {
		return Site{}, err
	}
	s.Database = d.Backup
	if s.Database == "sqlite" {
		s.Schema, err = a.sqliteSnapshot(ctx, "")
		if err != nil {
			return Site{}, err
		}
	}
	if d.Mode == "native" {
		guard, e := os.ReadFile(filepath.Join(s.Image, "schema.guard"))
		if e != nil || strings.TrimSpace(string(guard)) != s.Schema {
			return Site{}, errors.New("原生版本的结构保护声明与实际数据库不符")
		}
	}
	if !validSchema.MatchString(s.Schema) {
		return Site{}, errors.New("无法独立核实数据库结构版本")
	}
	config, err := a.configFiles()
	if err != nil {
		return Site{}, err
	}
	s.Config = config.digest()
	return s, nil
}

var validSchema = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func realDirectory(path string) error {
	p, err := filepath.EvalSymlinks(path)
	if err != nil || p != filepath.Clean(path) {
		return fmt.Errorf("目录缺失或存在链接，请核对 %s", filepath.Base(path))
	}
	st, err := os.Stat(path)
	if err != nil || !st.IsDir() {
		return errors.New("部署目录不可用")
	}
	return nil
}
func (a *Agent) configPath() string {
	switch a.Deployment.Mode {
	case "native":
		return "configs"
	case "quick":
		return "data"
	}
	return "data/configs"
}

func (a *Agent) prepare(ctx context.Context, t *Task, m Manifest, dir string) error {
	if a.Deployment.Mode == "native" {
		return a.prepareNative(ctx, t, m, dir)
	}
	return a.prepareDocker(ctx, t, m, dir)
}
func (a *Agent) switchVersion(ctx context.Context, t *Task, m Manifest) error {
	if a.Deployment.Mode == "native" {
		return a.switchNative(ctx, t.Before.Image, t.TargetImage, t.TargetEnv)
	}
	env, err := a.nextEnv(t, m)
	if err != nil || Digest(env) != t.TargetEnv {
		return errors.New("目标环境与准备时不同")
	}
	if err := a.checkImage(ctx, m.Image, t.TargetImage); err != nil {
		return err
	}
	return a.applyDocker(ctx, t.Before.Env, env)
}

// 回滚前独立读库并校验现场归属；服务故障时不能依赖应用自身报告。
func (a *Agent) canRollback(ctx context.Context, t *Task) error {
	if !idPattern.MatchString(t.ID) || t.Backup != "web-"+t.ID || t.Before.Schema == "" || t.TargetImage == "" || t.PreviousImage != t.Before.Image {
		return errors.New("缺少有效备份或来源证明")
	}
	now, err := a.site(ctx, false, false)
	if err != nil {
		return err
	}
	if now.Schema != t.Before.Schema || now.Database != t.Before.Database || now.Dependencies != t.Before.Dependencies {
		return errors.New("结构、配置、挂载或依赖已变化，禁止自动回退")
	}
	if (now.Image != t.TargetImage && now.Image != t.Before.Image) || (now.Env != t.TargetEnv && now.Env != t.Before.Env) {
		return errors.New("无法确定当前版本归属")
	}
	if now.Config != t.Before.Config {
		if now.Image != t.TargetImage || now.Env != t.TargetEnv {
			return errors.New("无法确认配置变更归属")
		}
		if err := a.checkConfig(t, now.Config, false); err != nil {
			return err
		}
	}
	if a.Deployment.Mode == "native" {
		return a.verifyNative(ctx, t.Before.Image, t.Before.Reference)
	}
	if err := a.checkImage(ctx, t.Before.Reference, t.Before.Image); err != nil {
		return err
	}
	_, err = a.previousEnv(t)
	return err
}
func (a *Agent) rollback(ctx context.Context, t *Task) error {
	if err := a.canRollback(ctx, t); err != nil {
		return err
	}
	if a.Deployment.Mode == "native" {
		current, err := currentNative(a.Root)
		if err != nil {
			return err
		}
		return a.switchNative(ctx, current, t.Before.Image, t.Before.Reference)
	}
	old, err := a.previousEnv(t)
	if err != nil {
		return err
	}
	env, err := os.ReadFile(filepath.Join(a.Root, ".env"))
	if err != nil {
		return err
	}
	hash := Digest(env)
	if hash != t.TargetEnv && hash != t.Before.Env {
		return errors.New("现场环境已变化，终止回退")
	}
	return a.applyDocker(ctx, hash, old)
}
