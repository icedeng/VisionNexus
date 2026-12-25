package upgrader

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
	"golang.org/x/mod/semver"
)

// 这两个值由制包时注入。AgentVersion 只表示协议。
var BinaryVersion, BinaryBuild string

const ExecutorVersion = "v1.0.0"

var agentCapabilities = []string{"components_v1", "self_update_v1", "gateway_maintenance_v1", "plans_v1"}
var runningDigest = sync.OnceValue(func() string {
	path, err := os.Executable()
	if err != nil {
		return ""
	}
	if runtime.GOOS == "linux" {
		path = "/proc/self/exe"
	}
	return fileDigest(path)
})

func fileDigest(path string) string {
	f, e := os.Open(path)
	if e != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

type ComponentPolicy struct {
	Mode     string `json:"mode"`
	Revision int64  `json:"revision"`
	Actor    string `json:"actor,omitempty"`
}
type Component struct {
	PolicyVersion int64           `json:"policy_version,omitempty"`
	InstanceID    string          `json:"instance_id"`
	Component     string          `json:"component"`
	Name          string          `json:"name"`
	HostID        string          `json:"host_id"`
	Service       string          `json:"service"`
	Owner         string          `json:"owner"`
	Version       string          `json:"version"`
	Build         string          `json:"build"`
	BinarySHA256  string          `json:"binary_sha256"`
	Protocol      string          `json:"protocol"`
	Capabilities  []string        `json:"capabilities"`
	Latest        string          `json:"latest"`
	ArtifactID    string          `json:"artifact_id"`
	Size          int64           `json:"size"`
	Notes         string          `json:"notes"`
	Blocked       []string        `json:"blocked"`
	CheckedAt     *time.Time      `json:"checked_at,omitempty"`
	Error         string          `json:"error"`
	Policy        ComponentPolicy `json:"policy"`
	Modes         []string        `json:"modes"`
	BackupBytes   int64           `json:"backup_bytes"`
	SHA256        string          `json:"sha256"`
	Cached        bool            `json:"cached"`
	SightID       string          `json:"sight_id,omitempty"`
	NodeID        string          `json:"node_id,omitempty"`
	GatewayID     string          `json:"gateway_id,omitempty"`
	OwnerVersion  string          `json:"owner_version,omitempty"`
	sight         *sightSnapshot
	registration  string
	artifact      cp.Artifact
	deployment    string
}
type Components struct {
	Items []Component     `json:"items"`
	Plans []ComponentPlan `json:"plans"`
}

func NewComponent(id, kind, name string) Component {
	return Component{InstanceID: id, Component: kind, Name: name, HostID: "local", Policy: ComponentPolicy{Mode: "notify"}, Modes: []string{}, Capabilities: []string{}, Blocked: []string{}}
}

// 只有宿主机运维可登记执行目标。此结构无管理端写接口。
type componentRegistration struct {
	InstanceID     string   `json:"instance_id"`
	HostID         string   `json:"host_id"`
	Component      string   `json:"component"`
	Admins         []string `json:"admins"`
	Unit           string   `json:"unit"`
	Project        string   `json:"project,omitempty"`
	Service        string   `json:"service,omitempty"`
	Binary         string   `json:"binary,omitempty"`
	DeploymentHash string   `json:"deployment_hash,omitempty"`
	ExecutorSHA    string   `json:"executor_sha256,omitempty"`
	ComposeSHA     string   `json:"compose_sha256,omitempty"`
	Auto           bool     `json:"allow_auto,omitempty"`
}

func (a *Agent) componentDir(id string) string { return filepath.Join(a.StateDir, "components", id) }
func (a *Agent) registry(id string) (componentRegistration, string, error) {
	var r componentRegistration
	if !serviceName.MatchString(id) || id == "platform" {
		return r, "", errors.New("无效的组件实例")
	}
	path := filepath.Join(a.componentDir(id), "registration.json")
	if readJSON(path, &r) != nil || r.InstanceID != id || !serviceName.MatchString(r.HostID) || (id == "upgrader" && r.Component != "upgrader") || (id != "upgrader" && (r.Component != "gateway" && !cp.IsSightCore(r.Component))) {
		return r, "", errors.New("请先在宿主机登记该实例")
	}
	return r, fileDigest(path), nil
}
func (a *Agent) packagePath(sha string) string {
	return filepath.Join(a.StateDir, "component-cache", sha+".tar.gz")
}
func (a *Agent) componentIDs() []string {
	ids := []string{"upgrader"}
	ds, _ := os.ReadDir(filepath.Join(a.StateDir, "components"))
	for _, d := range ds {
		if d.IsDir() && d.Name() != "platform" && d.Name() != "upgrader" && serviceName.MatchString(d.Name()) {
			ids = append(ids, d.Name())
		}
	}
	return ids
}
func (a *Agent) component(id, actor string) Component { return a.inspectComponent(id, actor, true) }

// 运行快照只用于显示和提醒。执行、预检均须重新取证，离线快照不能用于维护授权。
type componentSample struct {
	Registration                                                  string
	At                                                            time.Time
	Version, Build, SHA, Owner, OwnerVersion, GatewayID, Protocol string
	Capabilities                                                  []string
	Sight                                                         *sightSnapshot
}

func (a *Agent) inspectComponent(id, actor string, live bool) Component {
	item := NewComponent(id, "gateway", "公网接入网关")
	item.deployment = "systemd"
	r, reg, err := a.registry(id)
	item.registration = reg
	if id == "upgrader" {
		item.Component = "upgrader"
		item.Name = "宿主机升级代理"
		item.Version = BinaryVersion
		item.Build = BinaryBuild
		item.BinarySHA256 = runningDigest()
		item.Capabilities = agentCapabilities
		item.Protocol = AgentVersion
		if s := a.observedAgent; s != nil {
			item.Version = s.BinaryVersion
			item.BinarySHA256 = s.BinarySHA256
			item.Capabilities = s.Capabilities
		}
	}
	if err != nil {
		item.Blocked = append(item.Blocked, err.Error())
	} else {
		item.HostID = r.HostID
		item.Service = r.Unit
		if id == "upgrader" {
			if r.Project != "" {
				item.deployment = "compose"
				item.Service = r.Project + " / " + r.Service
			}
			if !a.executorReady(r) {
				item.Blocked = append(item.Blocked, "独立执行器未接入、登记已变化或心跳过期")
			}
		} else if cp.IsSightCore(r.Component) {
			a.sightComponent(&item, r, live)
		} else if live {
			g, e := GatewayStatus(a.StateDir, id)
			if e != nil {
				item.Blocked = append(item.Blocked, "网关状态或所属平台待核实")
			} else {
				item.Service = g.Unit
				item.BinarySHA256 = g.SHA256
				item.Version = g.Version
				item.Owner = g.OwnerID
				item.OwnerVersion = g.OwnerVersion
				item.Protocol = g.Protocol
				item.Capabilities = g.Capabilities
				item.GatewayID = g.GatewayID
			}
		}
		if id != "upgrader" {
			path := filepath.Join(a.componentDir(id), "observed.json")
			var last componentSample
			if live && semver.IsValid(item.Version) && digestPattern.MatchString(item.BinarySHA256) && len(item.Blocked) == 0 {
				_ = atomicJSON(path, componentSample{Registration: reg, At: time.Now().UTC(), Version: item.Version, Build: item.Build, SHA: item.BinarySHA256, Owner: item.Owner, OwnerVersion: item.OwnerVersion, GatewayID: item.GatewayID, Protocol: item.Protocol, Capabilities: item.Capabilities, Sight: item.sight})
			} else if item.Version == "" && readJSON(path, &last) == nil && last.Registration == reg && !last.At.IsZero() {
				item.Version, item.Build, item.Owner, item.OwnerVersion, item.GatewayID = last.Version, last.Build, last.Owner, last.OwnerVersion, last.GatewayID
				item.Notes = "最近一次核实于 " + last.At.Format(time.RFC3339)
				if !live && time.Since(last.At) >= 0 && time.Since(last.At) < 90*time.Second && len(item.Blocked) == 0 {
					item.Protocol, item.BinarySHA256, item.Capabilities, item.sight = last.Protocol, last.SHA, last.Capabilities, last.Sight
				} else {
					item.Blocked = append(item.Blocked, "当前状态未确认，"+item.Notes)
				}
			}
		}
		if actor != "" && !slices.Contains(r.Admins, actor) {
			item.Blocked = append(item.Blocked, "主机未授权当前管理员")
		} else {
			item.Modes = []string{"notify", "download"}
			if id != "upgrader" && r.Auto {
				item.Modes = append(item.Modes, "install")
			}
		}
	}
	if !semver.IsValid(item.Version) || !digestPattern.MatchString(item.BinarySHA256) {
		item.Blocked = append(item.Blocked, "构建待识别，请完成首次接入")
	}
	if !a.Deployment.Verified {
		item.Blocked = append(item.Blocked, "站点尚未通过部署验收")
	}
	if err := readJSON(filepath.Join(a.componentDir(id), "policy.json"), &item.Policy); err != nil && !errors.Is(err, os.ErrNotExist) {
		item.Blocked = append(item.Blocked, "策略损坏，请核对")
	}
	_ = filepath.WalkDir(filepath.Join(a.componentDir(id), "backups"), func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if f, e := d.Info(); e == nil {
				item.BackupBytes += f.Size()
			}
		}
		return nil
	})
	return item
}
func (a *Agent) componentList(actor string) Components {
	view := Components{Items: []Component{}, Plans: []ComponentPlan{}}
	for _, id := range a.componentIDs() {
		r, _, _ := a.registry(id)
		item := a.inspectComponent(id, actor, r.Project != "sightcore-remote-worker")
		a.candidate(&item)
		view.Items = append(view.Items, item)
	}
	for _, rec := range a.planRecords() {
		view.Plans = append(view.Plans, rec.Plan.visible(actor))
	}
	return view
}

type componentIndex struct {
	Offline              bool
	Kind, Channel        string
	PolicyVersion        int64
	Index, Compatibility signedIndex
	CheckedAt            time.Time
	Error                string
	Cached               bool
}
type componentCatalog struct {
	Marks   map[string]watermark
	Entries map[string]componentIndex
}

func (a *Agent) componentCatalog() (componentCatalog, error) {
	c := componentCatalog{Marks: map[string]watermark{}, Entries: map[string]componentIndex{}}
	err := readJSON(filepath.Join(a.StateDir, "component-index.json"), &c)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil || c.Marks == nil || c.Entries == nil {
		return c, errors.New("组件索引记录损坏")
	}
	return c, nil
}
func (a *Agent) componentKey(kind string) ed25519.PublicKey {
	if cp.IsSightCore(kind) {
		key, e := ReadPublicKey(filepath.Join(a.StateDir, "sightcore-public.pem"))
		if e != nil || key.Equal(a.PublicKey) {
			return nil
		}
		return key
	}
	return a.PublicKey
}
func (a *Agent) verifyComponentIndex(v componentIndex, marks map[string]watermark) (cp.Index, cp.Compatibility, error) {
	now := time.Now()
	var combo cp.Compatibility
	if marks == nil {
		return cp.Index{}, combo, errors.New("缺少签名序号记录")
	}
	keyPub := a.componentKey(v.Kind)
	idx, e := cp.VerifyIndex(v.Index.Raw, v.Index.Signature, keyPub, v.Kind, v.Channel, now)
	if e != nil {
		return idx, combo, e
	}
	combo, e = cp.VerifyCompatibility(v.Compatibility.Raw, v.Compatibility.Signature, keyPub, v.Channel, now)
	if e != nil {
		return idx, combo, e
	}
	if e = combo.Indexes[v.Kind].Check(v.Index.Raw, idx.Sequence); e != nil {
		return idx, combo, e
	}
	for name, mark := range map[string]watermark{v.Kind: {idx.Sequence, Digest(v.Index.Raw)}, "compatibility": {combo.Sequence, Digest(v.Compatibility.Raw)}} {
		key := KeyID(keyPub) + "/visionnexus/" + name + "/" + v.Channel
		old := marks[key]
		if old.Sequence > mark.Sequence || old.Sequence == mark.Sequence && old.Digest != mark.Digest {
			return idx, combo, errComponentRollback
		}
		marks[key] = mark
	}
	return idx, combo, nil
}

var errComponentConfig = errors.New("组件更新源或验签公钥未正确配置")
var errComponentRollback = errors.New("拒绝回退或同序号不同内容的组件清单")

// 保持旧版 RPC 的 Error 字段，只持久化固定提示，不回显远端响应或凭据。
func componentCheckError(message string) string {
	for _, e := range []error{errNoIndex, errNoSignature, errNoMatrix, errSourceDenied,
		errSourceConnect, errSourceInvalid, errComponentConfig, errComponentRollback,
		cp.ErrSignature, cp.ErrIndexMismatch} {
		if message == e.Error() {
			return message
		}
	}
	return "组件清单校验失败，请核对通道、内容和有效期"
}

func (a *Agent) acceptComponentIndex(v componentIndex) error {
	if v.Kind != "gateway" && v.Kind != "upgrader" && !cp.IsSightCore(v.Kind) {
		return errors.New("组件类型不受支持")
	}
	c, e := a.componentCatalog()
	if e != nil {
		return e
	}
	v.CheckedAt = time.Now().UTC()
	if v.Error == "" {
		if _, _, e = a.verifyComponentIndex(v, c.Marks); e != nil {
			return e
		}
	} else {
		prev := c.Entries[v.Kind]
		v.Index = signedIndex{}
		v.Compatibility = signedIndex{}
		v.CheckedAt = time.Time{}
		if prev.PolicyVersion == v.PolicyVersion && prev.Channel == v.Channel {
			v.CheckedAt = prev.CheckedAt
			v.Index = prev.Index
			v.Compatibility = prev.Compatibility
		}
		v.Error = componentCheckError(v.Error)
	}
	c.Entries[v.Kind] = v
	return atomicJSON(filepath.Join(a.StateDir, "component-index.json"), c)
}
func (a *Agent) candidate(item *Component) {
	c, e := a.componentCatalog()
	if e != nil {
		item.Error = e.Error()
		return
	}
	v, ok := c.Entries[item.Component]
	if !ok {
		return
	}
	item.PolicyVersion = v.PolicyVersion
	if !v.CheckedAt.IsZero() {
		item.CheckedAt = &v.CheckedAt
	}
	if v.Error != "" {
		item.Error = v.Error
		return
	}
	var releases []cp.Artifact
	{
		idx, _, e := a.verifyComponentIndex(v, c.Marks)
		if e != nil {
			item.Error = e.Error()
			return
		}
		releases = idx.Releases
	}
	for _, art := range releases {
		if art.OS != a.Deployment.OS || art.Architecture != a.Deployment.Architecture || !slices.Contains(art.Deployments, item.deployment) || semver.Compare(art.Version, item.Latest) <= 0 {
			continue
		}
		item.artifact = art
		item.Latest = art.Version
	}
	if item.Latest == "" {
		item.Error = "没有匹配此架构和部署方式的签名产物"
		return
	}
	art := item.artifact
	item.Size = art.Size
	item.Notes = strings.TrimSpace(item.Notes + "\n" + art.Notes + "\n" + art.Impact)
	if art.Version == item.Version && !cp.IsSightCore(item.Component) && item.BinarySHA256 != "" && art.BinarySHA256 != item.BinarySHA256 {
		item.Blocked = append(item.Blocked, "同版本程序摘要不同，禁止覆盖，请核实发行构建")
	}
	if !semver.IsValid(item.Version) || semver.Compare(art.Version, item.Version) <= 0 {
		return
	}
	if cp.IsSightCore(item.Component) && !item.sight.matches(art) {
		item.Blocked = append(item.Blocked, "SightCore 数据库修订、控制协议或推理运行时不匹配")
	}
	item.ArtifactID = art.ID
	item.SHA256 = art.SHA256
	if !slices.Contains(art.FromVersions, item.Version) || art.Protocol != item.Protocol || art.StateFormat != "v1" || semver.Compare(art.MinExecutor, ExecutorVersion) > 0 {
		item.Blocked = append(item.Blocked, "来源版本、协议、状态格式或执行器版本不兼容")
	}
	for _, cap := range art.RequiredCapabilities {
		if !slices.Contains(item.Capabilities, cap) {
			item.Blocked = append(item.Blocked, "缺少能力 "+cap)
		}
	}
	if f, err := os.Lstat(a.packagePath(art.SHA256)); err == nil && f.Mode().IsRegular() && f.Size() == art.Size {
		item.Cached = true
	}
}

func (p ComponentPlan) visible(actor string) ComponentPlan {
	if actor != p.Actor {
		p.ComponentConfirm = ComponentConfirm{}
	}
	return p
}
