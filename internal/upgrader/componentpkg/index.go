// Package componentpkg implements the signed component catalog, separate from
// legacy platform packages. It contains no installation or service commands.
package componentpkg

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"time"

	"golang.org/x/mod/semver"
)

const (
	MaxIndex              = 2 << 20
	MaxManifest           = 64 << 10
	MaxBinary             = 256 << 20
	MaxPackage            = MaxBinary + 1<<20
	MaxImage        int64 = 6 << 30
	MaxImagePackage int64 = MaxImage + 1<<20
)

// Manifest 只描述程序和兼容性。站点上的路径、服务名和权限不得从包传入。
type Manifest struct {
	Product              string            `json:"product"`
	Component            string            `json:"component"`
	Channel              string            `json:"channel"`
	Version              string            `json:"version"`
	Build                string            `json:"build"`
	OS                   string            `json:"os"`
	Architecture         string            `json:"architecture"`
	BinarySHA256         string            `json:"binary_sha256"`
	BinarySize           int64             `json:"binary_size"`
	Protocol             string            `json:"protocol"`
	StateFormat          string            `json:"state_format"`
	MinExecutor          string            `json:"min_executor"`
	Deployments          []string          `json:"deployments"`
	FromVersions         []string          `json:"from_versions"`
	RequiredCapabilities []string          `json:"required_capabilities"`
	Impact               string            `json:"impact"`
	Notes                string            `json:"notes"`
	KeyID                string            `json:"key_id"`
	SchemaRevision       string            `json:"schema_revision,omitempty"`
	Images               map[string]string `json:"images,omitempty"`
	ControllerProtocol   string            `json:"controller_protocol,omitempty"`
	Runtime              string            `json:"runtime,omitempty"`
}

type Artifact struct {
	Manifest
	ID     string `json:"id"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type Index struct {
	Product     string     `json:"product"`
	Component   string     `json:"component"`
	Channel     string     `json:"channel"`
	Sequence    int64      `json:"sequence"`
	PublishedAt time.Time  `json:"published_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	Releases    []Artifact `json:"releases"`
}

type Reference struct {
	Sequence int64  `json:"sequence"`
	SHA256   string `json:"sha256"`
}

type Compatibility struct {
	Product      string               `json:"product"`
	Channel      string               `json:"channel"`
	Sequence     int64                `json:"sequence"`
	PublishedAt  time.Time            `json:"published_at"`
	ExpiresAt    time.Time            `json:"expires_at"`
	Indexes      map[string]Reference `json:"indexes"`
	Combinations []map[string]string  `json:"combinations"`
}

var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var build = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
var token = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
var ErrSignature = errors.New("组件签名校验失败，请核对更新源和公钥")
var ErrIndexMismatch = errors.New("组件索引与兼容清单不同步")

func hashHex(raw []byte) string          { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func KeyID(pub ed25519.PublicKey) string { return hashHex(pub)[:16] }
func validVersion(s string) bool {
	return len(s) <= 96 && semver.IsValid(s) && s == semver.Canonical(s)
}
func channelOK(s string) bool { return s == "stable" || s == "beta" }
func componentOK(s string) bool {
	return s == "gateway" || s == "upgrader" || IsSightCore(s)
}
func IsSightCore(s string) bool { return s == "sightcore" || s == "sightcore-worker" }
func (m Manifest) maxPayload() int64 {
	if IsSightCore(m.Component) {
		return MaxImage
	}
	return MaxBinary
}
func unique(ss []string, valid func(string) bool) bool {
	if len(ss) == 0 || len(ss) > 100 {
		return false
	}
	for i, s := range ss {
		if !valid(s) || slices.Contains(ss[:i], s) {
			return false
		}
	}
	return true
}
func (m Manifest) Validate(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize || m.Product != "visionnexus" || m.KeyID != KeyID(pub) || !componentOK(m.Component) || !channelOK(m.Channel) ||
		!validVersion(m.Version) || m.Channel == "stable" && semver.Prerelease(m.Version) != "" || !build.MatchString(m.Build) || m.OS != "linux" ||
		(m.Architecture != "amd64" && m.Architecture != "arm64") || !digest.MatchString(m.BinarySHA256) || m.BinarySize <= 0 || m.BinarySize > m.maxPayload() ||
		!token.MatchString(m.Protocol) || !token.MatchString(m.StateFormat) || !validVersion(m.MinExecutor) || m.Impact == "" || len(m.Impact) > 4096 || len(m.Notes) > 16000 ||
		!unique(m.Deployments, func(s string) bool { return s == "systemd" || s == "compose" }) || !unique(m.RequiredCapabilities, token.MatchString) ||
		!unique(m.FromVersions, func(s string) bool { return validVersion(s) && semver.Compare(s, m.Version) < 0 }) {
		return errors.New("组件清单身份、构建、兼容性或负载信息无效")
	}
	if m.Component == "upgrader" && !slices.Contains(m.RequiredCapabilities, "self_update_v1") || m.Component == "gateway" && (!slices.Contains(m.RequiredCapabilities, "gateway_maintenance_v1") || !slices.Equal(m.Deployments, []string{"systemd"})) {
		return errors.New("缺少受支持的组件升级能力或部署方式")
	}
	if IsSightCore(m.Component) {
		return m.validateImages()
	}
	if m.Images != nil || m.SchemaRevision != "" || m.ControllerProtocol != "" || m.Runtime != "" {
		return errors.New("独立程序包不得声明镜像或数据库配置")
	}
	return nil
}
func (m Manifest) Filename() string {
	return fmt.Sprintf("visionnexus-%s-%s-%s-%s.visionnexus-component.tar.gz", m.Component, m.Version, m.OS, m.Architecture)
}
func (m Manifest) RelativePath() string {
	return path.Join("components", m.Component, "releases", m.Version, m.OS+"-"+m.Architecture, m.Filename())
}
func (a Artifact) Validate(pub ed25519.PublicKey) error {
	if err := a.Manifest.Validate(pub); err != nil {
		return err
	}
	if a.ID != a.Filename() || a.Path != a.RelativePath() || !digest.MatchString(a.SHA256) || a.Size <= 0 || a.Size > a.maxPayload()+(1<<20) {
		return errors.New("组件发布路径、长度或摘要无效")
	}
	return nil
}
func verifyJSON(raw, sig []byte, pub ed25519.PublicKey, max int, out any) error {
	if len(raw) > max {
		return errors.New("组件签名文件超限")
	}
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, raw, sig) {
		return ErrSignature
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("组件签名数据格式无效")
	}
	return nil
}
func validTime(seq int64, published, expires, now time.Time) bool {
	return seq > 0 && !published.IsZero() && !published.After(now.Add(5*time.Minute)) && expires.After(now) && expires.After(published)
}
func VerifyIndex(raw, sig []byte, pub ed25519.PublicKey, component, channel string, now time.Time) (Index, error) {
	var idx Index
	if err := verifyJSON(raw, sig, pub, MaxIndex, &idx); err != nil {
		return Index{}, err
	}
	if idx.Product != "visionnexus" || !componentOK(component) || idx.Component != component || idx.Channel != channel || !channelOK(channel) || !validTime(idx.Sequence, idx.PublishedAt, idx.ExpiresAt, now) || idx.Releases == nil {
		return Index{}, errors.New("组件索引身份、序号或有效期无效")
	}
	seen := map[string]bool{}
	for _, a := range idx.Releases {
		if err := a.Validate(pub); err != nil {
			return Index{}, err
		}
		if a.Component != component || a.Channel != channel || seen[a.ID] {
			return Index{}, errors.New("组件索引身份冲突或产物重复")
		}
		seen[a.ID] = true
	}
	return idx, nil
}
func VerifyCompatibility(raw, sig []byte, pub ed25519.PublicKey, channel string, now time.Time) (Compatibility, error) {
	var c Compatibility
	if err := verifyJSON(raw, sig, pub, MaxIndex, &c); err != nil {
		return Compatibility{}, err
	}
	if c.Product != "visionnexus" || c.Channel != channel || !channelOK(channel) || !validTime(c.Sequence, c.PublishedAt, c.ExpiresAt, now) || len(c.Indexes) == 0 || len(c.Combinations) == 0 {
		return Compatibility{}, errors.New("兼容清单身份、序号或有效期无效")
	}
	sight := c.Indexes["sightcore"].Sequence > 0 || c.Indexes["sightcore-worker"].Sequence > 0
	for name, r := range c.Indexes {
		if IsSightCore(name) != sight || name != "platform" && !componentOK(name) || r.Sequence < 1 || !digest.MatchString(r.SHA256) {
			return Compatibility{}, errors.New("兼容清单索引引用无效")
		}
	}
	for _, row := range c.Combinations {
		if sight && (len(row) != 4 || row["platform"] == "" || row["upgrader"] == "" || row["sightcore"] == "" || row["sightcore-worker"] == "") ||
			!sight && (row["sightcore"] != "" || row["sightcore-worker"] != "") {
			return Compatibility{}, errors.New("SightCore 兼容组合必须独立声明平台、代理、控制面和执行节点")
		}
		if len(row) == 0 || row["gateway_owner"] != "" && row["gateway"] == "" {
			return Compatibility{}, errors.New("组件组合缺少目标")
		}
		for name, v := range row {
			if name != "platform" && name != "gateway_owner" && !componentOK(name) || !validVersion(v) {
				return Compatibility{}, errors.New("兼容组合组件或版本无效")
			}
		}
	}
	return c, nil
}

// Check 独立检查每个索引的序号和内容。发布和运行端都不能只比较版本号。
func (r Reference) Check(raw []byte, seq int64) error {
	h := sha256.Sum256(raw)
	if seq != r.Sequence || hex.EncodeToString(h[:]) != r.SHA256 {
		return ErrIndexMismatch
	}
	return nil
}
