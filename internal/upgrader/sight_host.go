package upgrader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

// 宿主机只登记部署身份。模型、任务和业务参数仍由 SightCore 数据库管理。
type sightHost struct {
	componentRegistration
	SightID     string `json:"sight_id"`
	NodeID      string `json:"node_id"`
	Directory   string `json:"directory"`
	Origin      string `json:"origin"`
	EnvSHA      string `json:"env_sha256"`
	TokenSHA    string `json:"token_sha256"`
	KeyID       string `json:"key_id"`
	WorkerLocal bool   `json:"worker_local"`
	token       string
}
type sightAction struct {
	Plan      string `json:"plan_id"`
	Instance  string `json:"instance_id"`
	Component string `json:"component"`
	Node      string `json:"node_id"`
	SHA       string `json:"sha256"`
}
type sightSnapshot struct {
	images       map[string]string
	Instance     string `json:"instance_id"`
	Version      string `json:"software_version"`
	Build        string `json:"build"`
	Protocol     string `json:"contract_version"`
	Controller   string `json:"controller_protocol"`
	Schema       string `json:"schema_revision"`
	Deployment   string `json:"deployment"`
	ControllerOK bool   `json:"controller_healthy"`
	TasksOK      bool   `json:"tasks_healthy"`
	QueueOK      bool   `json:"queue_healthy"`
	Worker       struct {
		Node         string    `json:"node_id"`
		Version      string    `json:"software_version"`
		Build        string    `json:"build"`
		Protocol     string    `json:"protocol"`
		Runtime      string    `json:"runtime"`
		Architecture string    `json:"architecture"`
		Deployment   string    `json:"deployment"`
		Heartbeat    time.Time `json:"last_heartbeat_at"`
	} `json:"worker"`
	Maintenance struct {
		sightAction
		Phase   string    `json:"phase"`
		Blocked []string  `json:"blocked"`
		Expires time.Time `json:"expires_at"`
	} `json:"maintenance"`
}

func (s *sightSnapshot) matches(art cp.Artifact) bool {
	return s != nil && s.Schema == art.SchemaRevision && s.Controller == art.ControllerProtocol && s.Worker.Protocol == s.Controller && s.Worker.Runtime == art.Runtime && art.Protocol == s.Protocol
}
func sightVersion(version string) string { return "v" + strings.TrimPrefix(version, "v") }
func (s sightSnapshot) identity(kind string) (string, string) {
	if kind == "sightcore-worker" {
		return sightVersion(s.Worker.Version), s.Worker.Build
	}
	return sightVersion(s.Version), s.Build
}

var sightSecret = regexp.MustCompile(`^[A-Za-z0-9_-]{32,256}$`)
var errSightHost = errors.New("SightCore 主机登记、专用维护身份或编排配置不符")
var errSightConflict = errors.New("SightCore 维护身份、快照或许可已变化，保留现场")
var errSightStatus = errors.New("SightCore 维护状态、节点心跳或队列未通过检查")

func (h sightHost) base() string {
	if h.Project == "sightcore-remote-worker" {
		return filepath.Join(h.Directory, "compose.remote-worker.yaml")
	}
	return filepath.Join(h.Directory, "compose.yaml")
}
func (h sightHost) env() string      { return filepath.Join(h.Directory, ".env") }
func (h sightHost) override() string { return filepath.Join(h.Directory, "compose.override.yaml") }
func (a *Agent) sightHost(id string) (sightHost, error) {
	var h sightHost
	dir := a.componentDir(id)
	reg := filepath.Join(dir, "registration.json")
	secret := filepath.Join(dir, "maintenance.token")
	key := a.componentKey("sightcore")
	if !serviceName.MatchString(id) || readJSON(reg, &h) != nil || !cp.IsSightCore(h.Component) || h.InstanceID != id || !serviceName.MatchString(h.SightID) || h.NodeID == "" || h.DeploymentHash != a.deploymentHash() || len(key) == 0 || KeyID(key) != h.KeyID || h.Project == a.Deployment.Project || h.Project != "sightcore" && (h.Project != "sightcore-remote-worker" || h.Component != "sightcore-worker" || h.WorkerLocal) || h.Project == "sightcore" && h.Component == "sightcore-worker" && !h.WorkerLocal {
		return h, errSightHost
	}
	u, e := url.Parse(h.Origin)
	if e != nil || u.User != nil || u.Hostname() == "" || h.Origin != u.Scheme+"://"+u.Host || (h.Project == "sightcore-remote-worker" && u.Scheme != "https") || (h.Project == "sightcore" && h.Origin != "http://127.0.0.1:8010") {
		return h, errSightHost
	}
	for _, path := range []string{reg, secret, h.base(), h.env(), filepath.Join(a.StateDir, "sightcore-public.pem")} {
		if !filepath.IsAbs(path) || path != filepath.Clean(path) || !gatewayTrustedPath(path) {
			return h, errSightHost
		}
	}
	st, e := os.Stat(secret)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 257 || fileDigest(secret) != h.TokenSHA || fileDigest(h.base()) != h.ComposeSHA || fileDigest(h.env()) != h.EnvSHA || h.ComposeSHA == "" || h.EnvSHA == "" {
		return h, errSightHost
	}
	raw, e := os.ReadFile(secret)
	h.token = strings.TrimSpace(string(raw))
	if e != nil || !sightSecret.MatchString(h.token) || strings.HasPrefix(h.token, "sc_") {
		return h, errSightHost
	}
	return h, nil
}
func (h sightHost) request(ctx context.Context, action string, scope sightAction) (sightSnapshot, error) {
	var s sightSnapshot
	method, path := http.MethodGet, h.Origin+"/internal/v1/maintenance"
	var input io.Reader
	if action != "" {
		method = http.MethodPost
		path += "/" + action
		body, _ := json.Marshal(scope)
		input = bytes.NewReader(body)
	}
	req, e := http.NewRequestWithContext(ctx, method, path, input)
	if e != nil {
		return s, errSightHost
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 6 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: localHTTP.CheckRedirect}
	res, e := client.Do(req)
	if e != nil {
		return s, errSightStatus
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var result struct{ Error struct{ Code string } }
		if res.StatusCode == http.StatusForbidden || json.NewDecoder(io.LimitReader(res.Body, 65536)).Decode(&result) == nil && (result.Error.Code == "MAINTENANCE_CHANGED" || result.Error.Code == "MAINTENANCE_CONFLICT" || result.Error.Code == "MAINTENANCE_TARGET" || result.Error.Code == "MAINTENANCE_EXPIRED") {
			return s, errSightConflict
		}
		return s, errSightStatus
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&s) != nil || s.Instance != h.SightID || s.Deployment != "compose" || s.Worker.Node != h.NodeID || (s.Worker.Deployment != "local" && s.Worker.Deployment != "remote") || (s.Worker.Deployment == "local") != h.WorkerLocal || !semver.IsValid(sightVersion(s.Version)) || !semver.IsValid(sightVersion(s.Worker.Version)) {
		return s, errSightStatus
	}
	if action != "" && action != "resume" {
		m := s.Maintenance
		if m.Plan != scope.Plan || m.Component != scope.Component || m.Node != scope.Node || m.SHA != scope.SHA || !m.Expires.After(time.Now()) || m.Phase != map[string]string{"drain": "drained", "verify": "verified"}[action] {
			return s, errSightStatus
		}
	}
	if action == "resume" && s.Maintenance.Phase != "idle" {
		return s, errSightStatus
	}
	return s, nil
}
func (s sightSnapshot) healthy() bool {
	return s.ControllerOK && s.TasksOK && s.QueueOK && time.Since(s.Worker.Heartbeat) < 90*time.Second && time.Until(s.Worker.Heartbeat) < 5*time.Second && len(s.Maintenance.Blocked) == 0 && s.Protocol == "v1" && s.Controller == s.Worker.Protocol && s.Schema != ""
}
func (a *Agent) sightComponent(item *Component, r componentRegistration, live bool) {
	item.Component = r.Component
	item.deployment = "compose"
	item.Name = "SightCore 分析服务"
	item.Service = r.Project + " / api · controller · admin-ui"
	h, e := a.sightHost(r.InstanceID)
	item.SightID = h.SightID
	if r.Component == "sightcore-worker" {
		item.Name = "SightCore 执行节点"
		item.Service = r.Project + " / worker"
		item.NodeID = h.NodeID
	}
	if e != nil {
		item.Blocked = append(item.Blocked, e.Error())
		return
	}
	if !live {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if h.Project == "sightcore-remote-worker" {
		p, err := a.probe(ctx, "read")
		if err != nil || p.ComponentPolicy == nil || p.ComponentPolicy.Source == "offline" {
			item.Blocked = append(item.Blocked, "未授权联网核对远端节点")
			return
		}
	}
	s, e := h.request(ctx, "", sightAction{})
	if e != nil {
		item.Blocked = append(item.Blocked, e.Error())
		return
	}
	item.sight = &s
	item.Version, item.Build = s.identity(item.Component)
	item.Protocol = s.Protocol
	item.Owner = s.Instance
	item.Capabilities = []string{"sightcore_maintenance_v1"}
	item.Notes = "数据库 " + s.Schema + " · Worker " + s.Worker.Node + " · " + s.Worker.Runtime
	if !s.healthy() || s.Maintenance.Phase != "idle" || item.Build == "unknown" || item.Build == "" {
		item.Blocked = append(item.Blocked, errSightStatus.Error())
	}
	if h.WorkerLocal || r.Component == "sightcore-worker" {
		arch := map[string]string{"arm64": "arm64", "aarch64": "arm64", "amd64": "amd64", "x86_64": "amd64"}[s.Worker.Architecture]
		if arch != a.Deployment.Architecture {
			item.Blocked = append(item.Blocked, "执行节点架构与主机不符")
		}
	}
	images, _, e := a.sightImages(ctx, h)
	if e != nil {
		item.Blocked = append(item.Blocked, e.Error())
		return
	}
	s.images = images
	item.BinarySHA256 = hashValue(sightSoftware(h.Component, images))
}
func (h sightHost) services() []string {
	if h.Component == "sightcore-worker" {
		return []string{"worker"}
	}
	names := []string{"api", "controller", "admin-ui"}
	if h.WorkerLocal {
		names = append(names, "worker")
	}
	return names
}
func (a *Agent) sightImages(ctx context.Context, h sightHost) (map[string]string, map[string]string, error) {
	images, ids := map[string]string{}, map[string]string{}
	for _, name := range h.services() {
		out, e := a.docker(ctx, "ps", "-aq", "--no-trunc", "--filter", "label=com.docker.compose.project="+h.Project, "--filter", "label=com.docker.compose.service="+name)
		id := strings.TrimSpace(string(out))
		if e != nil || !digestPattern.MatchString(id) {
			return nil, nil, errSightHost
		}
		var c containerInfo
		out, e = a.docker(ctx, "inspect", "--type", "container", "--format", "{{json .}}", id)
		if e != nil || json.Unmarshal(out, &c) != nil || !c.State.Running || c.ID != id || !strings.HasPrefix(c.Image, "sha256:") || !digestPattern.MatchString(c.Image[7:]) {
			return nil, nil, errSightHost
		}
		labels := c.Config.Labels
		files := labels["com.docker.compose.project.config_files"]
		if labels["com.docker.compose.project.working_dir"] != h.Directory || files != h.base() && files != h.base()+","+h.override() || labels["com.docker.compose.project"] != h.Project || labels["com.docker.compose.service"] != name || name == "worker" && c.env("SIGHTCORE_WORKER_ID") != h.NodeID || name == "api" && c.State.Health.Status != "healthy" {
			return nil, nil, errSightHost
		}
		if name != "admin-ui" {
			volume := h.Project + "_artifacts"
			if name == "worker" {
				volume = h.Project + "_worker-data"
			}
			ok := false
			for _, m := range c.Mounts {
				if m.Destination == "/data/sightcore" && m.Name == volume && m.Type == "volume" && m.Driver == "local" && m.RW {
					ok = true
				}
			}
			meta, err := a.docker(ctx, "volume", "inspect", volume, "--format", "{{.Driver}}|{{.Scope}}|{{len .Options}}")
			if !ok || err != nil || strings.TrimSpace(string(meta)) != "local|local|0" {
				return nil, nil, errSightHost
			}
		}
		images[name] = c.Image
		ids[name] = id
	}
	return images, ids, nil
}

func sightSoftware(kind string, images map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range images {
		if kind == "sightcore-worker" || k != "worker" {
			out[k] = v
		}
	}
	return out
}
func sightTargetImages(actual, want map[string]string) bool {
	for name, id := range want {
		if actual[name] != id {
			return false
		}
	}
	return len(want) > 0
}
