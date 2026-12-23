// Package upgrader 实现签名应用产物的宿主机升级，不执行发布包中的脚本。
package upgrader

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const MaxUpload int64 = 2 << 30
const MaxImage int64 = 6 << 30

var versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[a-zA-Z0-9][a-zA-Z0-9.-]{0,60})?$`)
var idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Manifest struct {
	Proof
	Format          int      `json:"format"`
	Product         string   `json:"product"`
	Version         string   `json:"version"`
	Architecture    string   `json:"architecture"`
	OS              string   `json:"os"`
	Image           string   `json:"image"`
	ImageID         string   `json:"image_id"`
	ImageSHA256     string   `json:"image_sha256"`
	ImageSize       int64    `json:"image_size" format:"int64"`
	FromVersions    []string `json:"from_versions"`
	ReplacesVersion string   `json:"replaces_version,omitempty"` // 版本编号调整时唯一指定的来源版本，普通升级为空
	Migration       bool     `json:"migration"`
	Notes           string   `json:"notes"`
}

type Release struct {
	ID string `json:"id"`
	Manifest
}

type Task struct {
	TaskAudit
	ID              string      `json:"id"`
	PackageID       string      `json:"package_id"`
	Version         string      `json:"version"`
	PreviousVersion string      `json:"previous_version"`
	PreviousImage   string      `json:"previous_image"`
	TargetImage     string      `json:"target_image"`
	Phase           string      `json:"phase"`
	Message         string      `json:"message"`
	StartedAt       time.Time   `json:"started_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
	Backup          string      `json:"backup,omitempty"`
	HistoryPruned   bool        `json:"history_pruned,omitempty"`
	BackupPrunedAt  *time.Time  `json:"backup_pruned_at,omitempty"`
	Events          []TaskEvent `json:"events"`
}
type TaskEvent struct {
	Time    time.Time `json:"time"`
	Phase   string    `json:"phase"`
	Message string    `json:"message"`
}

func ReadPublicKey(path string) (ed25519.PublicKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("无效的发布公钥")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("发布公钥必须为 Ed25519")
	}
	return pub, nil
}

func (m Manifest) Validate() error {
	if !versionPattern.MatchString(m.Version) || !semver.IsValid(m.Version) || !digestPattern.MatchString(m.ImageSHA256) || m.ImageSize <= 0 || m.ImageSize > MaxImage || len(m.Notes) > 16000 || len(m.FromVersions) == 0 || len(m.FromVersions) > 100 {
		return errors.New("发布清单字段无效")
	}
	switch m.Format {
	case 1:
		if m.Product != "visionnexus-docker" || m.OS != "linux" || m.Architecture != "amd64" || m.Migration || m.ArtifactType != "" {
			return errors.New("旧版发布包仅支持不含迁移的 Linux amd64 独立应用镜像")
		}
	case 2:
		_, err := time.Parse(time.RFC3339, m.PublishedAt)
		if err != nil || m.Product != "visionnexus" || !slices.Contains([]string{"amd64", "arm64"}, m.Architecture) ||
			!slices.Contains([]string{"native", "service", "quick"}, m.ArtifactType) || !slices.Contains([]string{"normal", "data", "major"}, m.Grade) ||
			m.Build == "" || len(m.Build) > 128 || m.KeyID == "" || m.Size != m.ImageSize || m.SHA256 != m.ImageSHA256 ||
			!semver.IsValid(m.MinAgentVersion) || len(m.SchemaFrom) == 0 || len(m.SchemaFrom) > 100 ||
			m.Impact == "" || len(m.Impact) > 4096 {
			return errors.New("格式 2 发布元数据不完整或无效")
		}
		for _, v := range append(slices.Clone(m.SchemaFrom), m.SchemaTo) {
			if !versionPattern.MatchString("v"+v) || !semver.IsValid("v"+v) {
				return errors.New("结构版本无效")
			}
		}
		if m.Grade == "normal" && (m.Migration || !m.NoAutoMigrate || !m.RollbackCompatible || len(m.SchemaFrom) != 1 || m.SchemaFrom[0] != m.SchemaTo) {
			return errors.New("普通更新不允许结构或不可逆变更")
		}
	default:
		return errors.New("未知发布格式，请先检查升级代理版本")
	}
	if m.ArtifactType == "native" {
		if !slices.Contains([]string{"linux", "windows", "darwin"}, m.OS) || m.Image != "" || m.ImageID != "" || !digestPattern.MatchString(m.FilesSHA256) {
			return errors.New("原生发布清单无效")
		}
	} else {
		repo := "visionnexus-v1-service"
		if m.ArtifactType == "quick" {
			repo = "visionnexus"
		}
		if m.OS != "linux" || m.Image != repo+":"+m.Version || !strings.HasPrefix(m.ImageID, "sha256:") || !digestPattern.MatchString(strings.TrimPrefix(m.ImageID, "sha256:")) {
			return errors.New("发布镜像或平台无效")
		}
	}
	for _, v := range m.FromVersions {
		if !versionPattern.MatchString(v) || !semver.IsValid(v) {
			return errors.New("兼容版本无效")
		}
	}
	if m.ReplacesVersion != "" && (!versionPattern.MatchString(m.ReplacesVersion) || len(m.FromVersions) != 1 || m.FromVersions[0] != m.ReplacesVersion || m.Version == m.ReplacesVersion) {
		return errors.New("版本编号调整必须显式绑定唯一来源版本，且目标编号必须不同")
	}
	return nil
}

// CanInstall 普通升级禁止降级与同版本覆盖；编号调整须有显式签名声明。
func (m Manifest) CanInstall(current string) bool {
	if !versionPattern.MatchString(current) || !versionPattern.MatchString(m.Version) {
		return false
	}
	allowed := false
	for _, v := range m.FromVersions {
		allowed = allowed || current == v
	}
	if !allowed {
		return false
	}
	// 编号体系调整由签名清单显式授权，仅匹配指定的唯一来源，不放宽后续普通升级。
	if m.ReplacesVersion == current && len(m.FromVersions) == 1 && m.Version != current {
		return true
	}
	return semver.IsValid(m.Version) && semver.IsValid(current) && semver.Compare(m.Version, current) > 0
}

// Extract 仅允许三个普通文件，限制解压量；不信任文件名、符号链接或包内脚本。
func Extract(reader io.Reader, dir string, pub ed25519.PublicKey) (Manifest, error) {
	var m Manifest
	z, err := gzip.NewReader(reader)
	if err != nil {
		return m, errors.New("无法读取升级包，请上传 .visionnexus-release.tar.gz")
	}
	defer z.Close()
	tr := tar.NewReader(z)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return m, err
		}
		limit := int64(64 << 10)
		if h.Name == "image.tar" {
			limit = MaxImage
		}
		if (h.Name != "manifest.json" && h.Name != "manifest.sig" && h.Name != "image.tar") || seen[h.Name] || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > limit {
			return m, errors.New("发布包包含非法、重复或超限文件")
		}
		seen[h.Name] = true
		f, err := os.OpenFile(filepath.Join(dir, h.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return m, err
		}
		_, copyErr := io.CopyN(f, tr, h.Size)
		syncErr := f.Sync()
		closeErr := f.Close()
		if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
			return m, err
		}
	}
	// 读取gzip校验尾部，拒绝被截断的压缩流。
	if n, err := io.Copy(io.Discard, io.LimitReader(z, (1<<20)+1)); err != nil || n > 1<<20 {
		return m, errors.New("压缩流损坏或尾部超限")
	}
	if len(seen) != 3 {
		return m, errors.New("发布包缺少清单、签名或镜像")
	}
	return Verify(dir, pub)
}

func Verify(dir string, pub ed25519.PublicKey) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, err
	}
	sig, err := os.ReadFile(filepath.Join(dir, "manifest.sig"))
	if err != nil {
		return m, err
	}
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, b, sig) {
		return m, errors.New("发布签名无效，请使用本平台签发的升级包")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, err
	}
	if dec.Decode(new(any)) != io.EOF || m.Format == 2 && m.KeyID != KeyID(pub) {
		return m, errors.New("发布清单或签名标识无效")
	}
	if err := m.Validate(); err != nil {
		return m, err
	}
	f, err := os.Open(filepath.Join(dir, "image.tar"))
	if err != nil {
		return m, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxImage+1))
	if err != nil {
		return m, err
	}
	if n != m.ImageSize || hex.EncodeToString(h.Sum(nil)) != m.ImageSHA256 {
		return m, errors.New("镜像大小或 SHA256 不匹配")
	}
	if m.ArtifactType == "native" {
		return m, checkNative(dir, m, "")
	}
	if err := verifyImageArchive(dir, m); err != nil {
		return m, err
	}
	return m, nil
}

// 禁止签名包借docker load覆盖额外镜像标签；要求只有目标应用镜像。
func verifyImageArchive(dir string, m Manifest) error {
	f, err := os.Open(filepath.Join(dir, "image.tar"))
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	var manifests []struct {
		Config   string
		RepoTags []string
	}
	seenManifest := false
	configHashes := map[string]string{}
	platformOK := map[string]bool{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("镜像归档无效")
		}
		if path.IsAbs(h.Name) || path.Clean(h.Name) == ".." || strings.HasPrefix(path.Clean(h.Name), "../") || (h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir) {
			return errors.New("镜像归档包含不支持的文件")
		}
		if h.Name == "manifest.json" {
			if seenManifest || h.Size > 1<<20 {
				return errors.New("镜像归档清单无效")
			}
			seenManifest = true
			if json.NewDecoder(io.LimitReader(tr, 1<<20)).Decode(&manifests) != nil {
				return errors.New("无法解析镜像清单")
			}
		}
		// Docker 29 的镜像ID可能是OCI清单摘要，与配置文件摘要不同。
		// 校验配置文件自身摘要；镜像ID在docker load后、切换应用前另行严格复核。
		nameDigest := strings.TrimSuffix(path.Base(h.Name), ".json")
		if h.Typeflag == tar.TypeReg && h.Size <= 1<<20 && digestPattern.MatchString(nameDigest) && (h.Name == nameDigest+".json" || h.Name == "blobs/sha256/"+nameDigest) {
			if len(configHashes) >= 512 {
				return errors.New("镜像归档小文件数量超限")
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				return errors.New("镜像配置无法读取")
			}
			digest := sha256.Sum256(data)
			if _, exists := configHashes[h.Name]; exists {
				return errors.New("镜像归档包含重复配置")
			}
			configHashes[h.Name] = hex.EncodeToString(digest[:])
			var cfg struct {
				Architecture, OS string
				Config           struct{ Labels map[string]string }
			}
			platformOK[h.Name] = json.Unmarshal(data, &cfg) == nil && cfg.Architecture == m.Architecture && cfg.OS == m.OS && cfg.Config.Labels["org.opencontainers.image.version"] == m.Version
		}
	}
	if len(manifests) != 1 || len(manifests[0].RepoTags) != 1 || manifests[0].RepoTags[0] != m.Image {
		return errors.New("镜像归档必须只包含目标应用标签")
	}
	config := manifests[0].Config
	digest := strings.TrimSuffix(path.Base(config), ".json")
	if !digestPattern.MatchString(digest) || (config != digest+".json" && config != "blobs/sha256/"+digest) || configHashes[config] != digest || !platformOK[config] {
		return errors.New("镜像配置、平台、版本或配置摘要不匹配")
	}
	return nil
}

func atomicJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(b, '\n'))
}

func atomicWrite(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func packageDir(root, id string) (string, error) {
	if !idPattern.MatchString(id) {
		return "", fmt.Errorf("发布包ID无效")
	}
	return filepath.Join(root, "catalog", id), nil
}
