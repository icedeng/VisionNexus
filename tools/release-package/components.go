//go:build unix

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"debug/buildinfo"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

type componentOptions struct {
	action, verify, root, name, binary, version, combinations, metadata string
}

func componentFlags() *componentOptions {
	c := new(componentOptions)
	flag.StringVar(&c.action, "components", "", "签发组件包 package、组件索引 index 或兼容清单 compatibility")
	flag.StringVar(&c.verify, "verify-components", "", "使用公钥复验发行目录 release、签名索引 index 或离线包 package")
	flag.StringVar(&c.root, "component-root", "", "发行目录，复验单个索引或离线包时填对应目录或文件")
	flag.StringVar(&c.name, "component", "", "gateway、upgrader、sightcore 或 sightcore-worker，兼容清单为 compatibility")
	flag.StringVar(&c.binary, "program", "", "组件可执行文件或 SightCore 单架构 Docker 镜像归档")
	flag.StringVar(&c.metadata, "image-metadata", "", "SightCore 发布元数据 JSON")
	flag.StringVar(&c.version, "component-version", "", "独立组件版本")
	flag.StringVar(&c.combinations, "combinations", "", "已验证兼容组合 JSON 文件")
	return c
}
func (c *componentOptions) sign(priv ed25519.PrivateKey, channel string, seq int64, ttl time.Duration, build, from, notes, impact string) {
	if c.root == "" || channel != "stable" && channel != "beta" || c.action != "package" && (seq <= 0 || ttl <= 0) {
		panic("请指定组件发行目录、通道、序号及有效期")
	}
	pub := priv.Public().(ed25519.PublicKey)
	now := time.Now().UTC()
	if c.action == "compatibility" {
		raw, e := os.ReadFile(c.combinations)
		must(e)
		doc := cp.Compatibility{Product: "visionnexus", Channel: channel, Sequence: seq, PublishedAt: now, ExpiresAt: now.Add(ttl), Indexes: map[string]cp.Reference{}}
		must(json.Unmarshal(raw, &doc.Combinations))
		refs(c.root, channel, pub, func(name string, ref cp.Reference, expires time.Time, artifacts []cp.Artifact) {
			doc.Indexes[name] = ref
			if expires.Before(doc.ExpiresAt) {
				doc.ExpiresAt = expires
			}
			for _, a := range artifacts {
				for _, from := range a.FromVersions {
					if !slices.ContainsFunc(doc.Combinations, func(row map[string]string) bool {
						if row[name] != from || row["platform"] == "" || row["upgrader"] == "" || name == "gateway" && row["gateway_owner"] == "" {
							return false
						}
						next := maps.Clone(row)
						next[name] = a.Version
						return slices.ContainsFunc(doc.Combinations, func(candidate map[string]string) bool { return maps.Equal(next, candidate) })
					}) {
						panic(fmt.Sprintf("兼容清单缺少 %s 从 %s 到 %s 的单步升级与回退组合", name, from, a.Version))
					}
				}
			}
		})
		dir := filepath.Join(c.root, "compatibility", channel)
		signDocument(dir, priv, doc, func(raw, sig []byte) error { _, e := cp.VerifyCompatibility(raw, sig, pub, channel, now); return e })
		return
	}
	if c.name != "gateway" && c.name != "upgrader" && !cp.IsSightCore(c.name) {
		panic("组件类型不受支持")
	}
	switch c.action {
	case "package":
		c.pack(priv, channel, build, from, notes, impact)
	case "index":
		idx := cp.Index{Product: "visionnexus", Component: c.name, Channel: channel, Sequence: seq, PublishedAt: now, ExpiresAt: now.Add(ttl)}
		root := filepath.Join(c.root, "components", c.name)
		names, e := filepath.Glob(filepath.Join(root, "releases", "*", "*", "*.visionnexus-component.tar.gz"))
		must(e)
		if len(names) == 0 {
			panic("缺少组件包")
		}
		for _, name := range names {
			a, e := cp.ReadOffline(name, pub)
			must(e)
			if a.Component != c.name || a.Channel != channel || filepath.Join(c.root, a.Path) != name {
				panic("组件包身份或归档路径不匹配")
			}
			idx.Releases = append(idx.Releases, a)
		}
		signDocument(filepath.Join(root, channel), priv, idx, func(raw, sig []byte) error { _, e := cp.VerifyIndex(raw, sig, pub, c.name, channel, now); return e })
	default:
		panic("未知组件签发操作")
	}
}
func signDocument(dir string, priv ed25519.PrivateKey, doc any, verify func([]byte, []byte) error) {
	raw, e := json.MarshalIndent(doc, "", "  ")
	must(e)
	sig := ed25519.Sign(priv, raw)
	must(verify(raw, sig))
	must(os.MkdirAll(filepath.Dir(dir), 0700))
	must(os.Mkdir(dir, 0700))
	writeNew(filepath.Join(dir, "index.json"), raw)
	writeNew(filepath.Join(dir, "index.sig"), sig)
	fmt.Printf("已签发 %s\n", dir)
}
func (c *componentOptions) pack(priv ed25519.PrivateKey, channel, build, from, notes, impact string) {
	pub := priv.Public().(ed25519.PublicKey)
	m := cp.Manifest{Product: "visionnexus", Component: c.name, Channel: channel, Version: c.version, Build: build, FromVersions: strings.Split(from, ","), KeyID: cp.KeyID(pub), Notes: notes, Impact: impact, MinExecutor: "v1.0.0", StateFormat: "v1", Deployments: []string{"systemd"}}
	m.BinarySHA256, m.BinarySize = fileHash(c.binary)
	if cp.IsSightCore(c.name) {
		c.images(&m)
	} else {
		c.program(&m)
	}
	must(m.Validate(pub))
	raw, e := json.Marshal(m)
	must(e)
	output := filepath.Join(c.root, m.RelativePath())
	must(os.MkdirAll(filepath.Dir(output), 0700))
	input, e := os.Open(c.binary)
	must(e)
	defer input.Close()
	f, e := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	must(e)
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(output)
		}
	}()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	add := func(name string, size int64, r io.Reader) {
		must(tw.WriteHeader(&tar.Header{Name: name, Format: tar.FormatUSTAR, Typeflag: tar.TypeReg, Mode: 0600, Size: size}))
		_, e := io.CopyN(tw, r, size)
		must(e)
	}
	add("manifest.json", int64(len(raw)), bytes.NewReader(raw))
	add("manifest.sig", ed25519.SignatureSize, bytes.NewReader(ed25519.Sign(priv, raw)))
	add("program", m.BinarySize, input)
	must(tw.Close())
	must(gz.Close())
	must(f.Sync())
	must(f.Close())
	a, e := cp.ReadOffline(output, pub)
	must(e)
	ok = true
	fmt.Printf("%s  %s\n", a.SHA256, output)
}

func (c *componentOptions) images(m *cp.Manifest) {
	var meta struct {
		Architecture       string            `json:"architecture"`
		Images             map[string]string `json:"images"`
		SchemaRevision     string            `json:"schema_revision"`
		ControllerProtocol string            `json:"controller_protocol"`
		Runtime            string            `json:"runtime"`
	}
	input, e := os.Open(c.metadata)
	must(e)
	defer input.Close()
	b, e := io.ReadAll(io.LimitReader(input, cp.MaxManifest+1))
	must(e)
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if len(b) > cp.MaxManifest || decoder.Decode(&meta) != nil || decoder.Decode(new(any)) != io.EOF {
		panic("SightCore 发布元数据无效")
	}
	m.OS, m.Architecture = "linux", meta.Architecture
	m.Images, m.SchemaRevision = meta.Images, meta.SchemaRevision
	m.ControllerProtocol, m.Runtime = meta.ControllerProtocol, meta.Runtime
	m.Deployments = []string{"compose"}
	m.Protocol = "v1"
	m.RequiredCapabilities = []string{"sightcore_maintenance_v1"}
	if m.Impact == "" {
		m.Impact = "维护期间暂停调度并等待分析任务和事件录像收尾，切换后重新验证任务和模型状态"
	}
}

func (c *componentOptions) program(m *cp.Manifest) {
	if c.metadata != "" || m.BinarySize > cp.MaxBinary {
		panic("独立程序包超限或携带了镜像元数据")
	}
	mainPkg := "github.com/icedeng/VisionNexus/"
	if c.name == "gateway" {
		mainPkg += "extensions/accessgateway/gateway/cmd/visionnexus-gateway"
		m.Protocol = "v1"
		m.RequiredCapabilities = []string{"gateway_maintenance_v1"}
		if m.Impact == "" {
			m.Impact = "网关排空并重启，设备可能需要重新注册"
		}
	} else {
		mainPkg += "tools/upgrade-agent"
		m.Protocol = upgrader.AgentVersion
		m.RequiredCapabilities = []string{"self_update_v1"}
		m.Deployments = append(m.Deployments, "compose")
		if m.Impact == "" {
			m.Impact = "仅重启升级代理，期间暂停升级、备份和清理"
		}
	}
	info, e := buildinfo.ReadFile(c.binary)
	must(e)
	if info.Path != mainPkg {
		panic("组件程序入口与签发目标不符")
	}
	var revision, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "GOOS":
			m.OS = s.Value
		case "GOARCH":
			m.Architecture = s.Value
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if revision != m.Build || modified != "false" {
		panic("组件构建来源不一致或缺少干净的 Git 提交信息")
	}
	data, e := os.ReadFile(c.binary)
	must(e)
	if !bytes.Contains(data, []byte(m.Version+"\x00")) || !bytes.Contains(data, []byte(m.Build+"\x00")) {
		panic("组件程序缺少指定版本或构建标识")
	}
}

func readDoc(dir string) ([]byte, []byte) {
	read := func(name string, limit int64) []byte {
		f, e := os.Open(filepath.Join(dir, name))
		must(e)
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, limit+1))
		must(e)
		return b
	}
	return read("index.json", cp.MaxIndex), read("index.sig", ed25519.SignatureSize)
}

// refs 在接纳前核对所有组件归档，从原始 JSON 计算引用，避免序号一致但内容发生改变。
func refs(root, channel string, pub ed25519.PublicKey, accept func(string, cp.Reference, time.Time, []cp.Artifact)) {
	now := time.Now()
	dirs, e := filepath.Glob(filepath.Join(root, "components", "*", channel))
	must(e)
	if len(dirs) == 0 {
		panic("缺少组件索引")
	}
	for _, dir := range dirs {
		name := filepath.Base(filepath.Dir(dir))
		raw, sig := readDoc(dir)
		idx, e := cp.VerifyIndex(raw, sig, pub, name, channel, now)
		must(e)
		for _, a := range idx.Releases {
			must(cp.VerifyPackage(filepath.Join(root, a.Path), a, pub, ""))
		}
		accept(name, cp.Reference{Sequence: idx.Sequence, SHA256: upgrader.Digest(raw)}, idx.ExpiresAt, idx.Releases)
	}
	dir := filepath.Join(root, channel)
	if _, e = os.Stat(dir); !os.IsNotExist(e) {
		must(e)
		raw, sig := readDoc(dir)
		idx, e := upgrader.VerifyIndex(raw, sig, pub, channel, now)
		must(e)
		accept("platform", cp.Reference{Sequence: idx.Sequence, SHA256: upgrader.Digest(raw)}, idx.ExpiresAt, nil)
	}
}
func (c *componentOptions) check(key, channel string) {
	pub, e := upgrader.ReadPublicKey(key)
	must(e)
	if c.root == "" || channel != "beta" && channel != "stable" {
		panic("需要指定组件目录与通道")
	}
	switch c.verify {
	case "package":
		a, e := cp.ReadOffline(c.root, pub)
		must(e)
		if a.Channel != channel {
			panic("组件包与选定通道不符")
		}
		must(json.NewEncoder(os.Stdout).Encode(a))
	case "index":
		raw, sig := readDoc(c.root)
		if c.name == "compatibility" {
			_, e = cp.VerifyCompatibility(raw, sig, pub, channel, time.Now())
		} else {
			_, e = cp.VerifyIndex(raw, sig, pub, c.name, channel, time.Now())
		}
		must(e)
	case "release":
		raw, sig := readDoc(filepath.Join(c.root, "compatibility", channel))
		doc, e := cp.VerifyCompatibility(raw, sig, pub, channel, time.Now())
		must(e)
		refs(c.root, channel, pub, func(name string, ref cp.Reference, expires time.Time, _ []cp.Artifact) {
			if doc.Indexes[name] != ref || expires.Before(doc.ExpiresAt) {
				panic("组件索引与兼容清单引用或有效期不匹配")
			}
			delete(doc.Indexes, name)
		})
		if len(doc.Indexes) > 0 {
			panic("兼容清单引用的索引不完整")
		}
	default:
		panic("未知组件复验操作")
	}
}
