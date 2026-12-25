package componentpkg

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

var imageObject = regexp.MustCompile(`^(blobs/sha256/[a-f0-9]{64}|[a-f0-9]{64}(\.json|/json|/layer\.tar|/VERSION))$`)

func (m Manifest) validateImages() error {
	services := []string{"api", "controller", "admin-ui"}
	if m.Component == "sightcore-worker" {
		services = []string{"worker"}
	}
	if !slices.Equal(m.Deployments, []string{"compose"}) || !slices.Contains(m.RequiredCapabilities, "sightcore_maintenance_v1") || !token.MatchString(m.Runtime) || !token.MatchString(m.ControllerProtocol) || !token.MatchString(m.SchemaRevision) || len(m.Images) != len(services) {
		return errors.New("SightCore 部署、服务范围、结构修订或运行时无效")
	}
	for _, name := range services {
		id := m.Images[name]
		if !strings.HasPrefix(id, "sha256:") || !digest.MatchString(id[7:]) {
			return errors.New("SightCore 缺少受信服务镜像摘要")
		}
	}
	return nil
}

// 只接受按完整镜像 ID 导出的单架构 docker save。镜像载入前核实所有配置摘要和平台，不执行或解包文件。
func verifyImages(body io.Reader, m Manifest) error {
	wanted := map[string]bool{}
	for _, id := range m.Images {
		wanted[id[7:]] = true
	}
	var manifest []struct {
		Config           string
		RepoTags, Layers []string
	}
	files := map[string]bool{}
	configs := map[string]string{}
	var oci []string
	linked := map[string]string{}
	tr := tar.NewReader(body)
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir && fs.ValidPath(strings.TrimSuffix(name, "/")) {
			continue
		}
		if h.Typeflag != tar.TypeReg || files[name] || len(files) > 20000 {
			return errors.New("镜像归档含特殊文件或重复条目")
		}
		files[name] = true
		decode := func(v any) error {
			if h.Size > MaxIndex {
				return errors.New("镜像元数据超限")
			}
			b, e := io.ReadAll(tr)
			if e != nil {
				return e
			}
			return json.Unmarshal(b, v)
		}
		switch name {
		case "manifest.json":
			if e := decode(&manifest); e != nil {
				return e
			}
		case "repositories":
			var repos map[string]any
			if e := decode(&repos); e != nil || len(repos) > 0 {
				return errors.New("请按不可变镜像 ID 导出，禁止携带镜像标签")
			}
		case "index.json":
			var idx struct {
				Manifests []struct {
					Digest      string
					Annotations map[string]string
				}
			}
			if e := decode(&idx); e != nil {
				return e
			}
			for _, img := range idx.Manifests {
				if img.Annotations["io.containerd.image.name"] != "" || img.Annotations["org.opencontainers.image.ref.name"] != "" {
					return errors.New("OCI 归档含镜像标签")
				}
				oci = append(oci, img.Digest)
			}
		case "oci-layout":
		default:
			if !imageObject.MatchString(name) {
				return errors.New("镜像归档存在未允许的条目")
			}
			sha := strings.TrimSuffix(strings.TrimPrefix(name, "blobs/sha256/"), ".json")
			if !wanted[sha] {
				if strings.HasPrefix(name, "blobs/sha256/") {
					if h.Size <= MaxIndex {
						b, e := io.ReadAll(tr)
						if e != nil || hashHex(b) != sha {
							return errors.New("镜像对象摘要不符")
						}
						var descriptor struct{ Config struct{ Digest string } }
						if json.Unmarshal(b, &descriptor) == nil && descriptor.Config.Digest != "" {
							linked["sha256:"+sha] = descriptor.Config.Digest
						}
					} else {
						sum := sha256.New()
						if _, e := io.Copy(sum, tr); e != nil || hex.EncodeToString(sum.Sum(nil)) != sha {
							return errors.New("镜像层摘要不符")
						}
					}
				}
				continue
			}
			if h.Size > MaxIndex {
				return errors.New("镜像配置超限")
			}
			b, e := io.ReadAll(tr)
			if e != nil {
				return e
			}
			var cfg struct {
				OS           string
				Architecture string
			}
			if hashHex(b) != sha || json.Unmarshal(b, &cfg) != nil || cfg.OS != m.OS || cfg.Architecture != m.Architecture {
				return errors.New("镜像程序架构、配置或摘要不符")
			}
			configs[name] = sha
		}
	}
	tail, e := io.ReadAll(io.LimitReader(body, 1<<16))
	if e != nil || len(tail) == 1<<16 || len(bytes.Trim(tail, "\x00")) != 0 {
		return errors.New("镜像归档尾部包含额外内容")
	}
	seen := map[string]bool{}
	for _, id := range oci {
		cfg := linked[id]
		if !strings.HasPrefix(cfg, "sha256:") || !wanted[cfg[7:]] || seen[cfg] {
			return errors.New("OCI 镜像引用与组件目标不一致")
		}
		seen[cfg] = true
	}
	if len(oci) > 0 && len(seen) != len(wanted) {
		return errors.New("OCI 镜像引用缺失")
	}
	for _, entry := range manifest {
		sha := configs[entry.Config]
		if !wanted[sha] || len(entry.RepoTags) != 0 || len(entry.Layers) == 0 {
			return errors.New("镜像清单身份、标签或内容不符")
		}
		for _, layer := range entry.Layers {
			if !files[layer] || !imageObject.MatchString(layer) {
				return errors.New("镜像缺少层文件")
			}
		}
		delete(wanted, sha)
	}
	if len(wanted) > 0 {
		return errors.New("缺少已签名的目标镜像")
	}
	return nil
}
