package componentpkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func digestOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func sign(t *testing.T, k ed25519.PrivateKey, v any) ([]byte, []byte) {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b, ed25519.Sign(k, b)
}
func fixture(t *testing.T) (Manifest, ed25519.PrivateKey, []byte) {
	t.Helper()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	binary := make([]byte, 512)
	copy(binary, "\x7fELF\x02\x01\x01")
	binary[16] = 2
	binary[18] = 62
	m := Manifest{Product: "visionnexus", Component: "upgrader", Version: "v1.1.0-beta.1", Build: strings.Repeat("f", 40), Channel: "beta", OS: "linux", Architecture: "amd64", Deployments: []string{"systemd"}, FromVersions: []string{"v1.0.0"}, RequiredCapabilities: []string{"self_update_v1"}, Protocol: "v2.0.0", StateFormat: "v1", MinExecutor: "v1.0.0", Impact: "重启代理", KeyID: KeyID(pub), BinarySHA256: digestOf(binary), BinarySize: int64(len(binary))}
	return m, key, binary
}
func makeArchive(t *testing.T, m Manifest, k ed25519.PrivateKey, binary []byte, extra string) []byte {
	t.Helper()
	raw, sig := sign(t, k, m)
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	add := func(name string, b []byte) {
		if e := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR, Size: int64(len(b))}); e != nil {
			t.Fatal(e)
		}
		if _, e := tw.Write(b); e != nil {
			t.Fatal(e)
		}
	}
	add("manifest.json", raw)
	add("manifest.sig", sig)
	add("program", binary)
	if extra != "" {
		add(extra, binary)
	}
	if e := tw.Close(); e != nil {
		t.Fatal(e)
	}
	if e := gz.Close(); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestPackage(t *testing.T) {
	m, key, binary := fixture(t)
	pub := key.Public().(ed25519.PublicKey)
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.tar.gz")
	dest := filepath.Join(dir, "verified")
	write := func(data []byte) {
		if e := os.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	data := makeArchive(t, m, key, binary, "")
	write(data)
	a, err := ReadOffline(path, pub)
	if err != nil || !reflect.DeepEqual(a.Manifest, m) || a.SHA256 != digestOf(data) {
		t.Fatal(a, err)
	}
	if err = VerifyPackage(path, a, pub, dest); err != nil {
		t.Fatal(err)
	}
	if err = VerifyPackage(path, a, pub, dest); err == nil {
		t.Fatal("允许覆盖目标文件")
	}
	b, e := os.ReadFile(dest)
	if e != nil || !bytes.Equal(b, binary) {
		t.Fatal("提取内容不一致", e)
	}
	a.SHA256 = strings.Repeat("0", 64)
	if VerifyPackage(path, a, pub, dest+".bad") == nil {
		t.Fatal("归档摘要被忽略")
	}
	if _, err = os.Stat(dest + ".bad"); !os.IsNotExist(err) {
		t.Fatal("未移除验证失败的文件")
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err = ReadOffline(path, other); err == nil {
		t.Fatal("错误公钥")
	}
	incorrect := m
	incorrect.Architecture = "arm64"
	for name, bad := range map[string][]byte{"额外文件": makeArchive(t, m, key, binary, "../bad"), "错误架构": makeArchive(t, incorrect, key, binary, ""), "尾部数据": append(bytes.Clone(data), 1), "连接 gzip": append(bytes.Clone(data), data...), "截断": data[:len(data)-6], "篡改程序": makeArchive(t, m, key, append(bytes.Clone(binary[:511]), 1), "")} {
		write(bad)
		if _, e := ReadOffline(path, pub); e == nil {
			t.Error(name)
		}
	}
}
func TestCatalog(t *testing.T) {
	m, key, binary := fixture(t)
	pub := key.Public().(ed25519.PublicKey)
	data := makeArchive(t, m, key, binary, "")
	a := Artifact{Manifest: m, ID: m.Filename(), Path: m.RelativePath(), Size: int64(len(data)), SHA256: digestOf(data)}
	now := time.Now().UTC()
	idx := Index{Product: m.Product, Component: m.Component, Channel: m.Channel, Sequence: 42, PublishedAt: now, ExpiresAt: now.Add(time.Hour), Releases: []Artifact{a}}
	raw, sig := sign(t, key, idx)
	check := func(name, channel string, at time.Time) error {
		_, err := VerifyIndex(raw, sig, pub, name, channel, at)
		return err
	}
	if e := check(m.Component, m.Channel, now); e != nil {
		t.Fatal(e)
	}
	if check("gateway", "beta", now) == nil || check("upgrader", "stable", now) == nil || check("upgrader", "beta", idx.ExpiresAt) == nil {
		t.Fatal("组件、通道、过期校验失效")
	}
	combo := Compatibility{Product: m.Product, Channel: m.Channel, PublishedAt: now, ExpiresAt: idx.ExpiresAt, Sequence: 43, Indexes: map[string]Reference{"upgrader": {Sequence: 42, SHA256: digestOf(raw)}}, Combinations: []map[string]string{{"platform": "v1.0.0", "upgrader": m.Version}}}
	doc, dsig := sign(t, key, combo)
	verified, e := VerifyCompatibility(doc, dsig, pub, "beta", now)
	if e != nil {
		t.Fatal(e)
	}
	ref := verified.Indexes["upgrader"]
	if ref.Check(raw, 42) != nil || ref.Check(raw, 43) == nil || ref.Check(doc, 42) == nil {
		t.Fatal("签名清单混用")
	}
	sig[0] ^= 1
	if check(m.Component, m.Channel, now) == nil {
		t.Fatal("伪签名")
	}
	idx.Releases[0].Path = "components/upgrader/releases/../other"
	raw, sig = sign(t, key, idx)
	if check(m.Component, m.Channel, now) == nil {
		t.Fatal("路径穿越")
	}
}

func TestSightCore(t *testing.T) {
	m, key, _ := fixture(t)
	pub := key.Public().(ed25519.PublicKey)
	m.Component, m.Protocol, m.ControllerProtocol, m.SchemaRevision, m.Runtime = "sightcore-worker", "v1", "v1", "0005_example", "cpu"
	m.Deployments = []string{"compose"}
	m.RequiredCapabilities = []string{"sightcore_maintenance_v1"}
	cfg := []byte(`{"os":"linux","architecture":"amd64"}`)
	m.Images = map[string]string{"worker": "sha256:" + digestOf(cfg)}
	blob := "blobs/sha256/"
	layer := []byte("layer")
	archive := func(tags, path string) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		add := func(name string, body []byte) {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Size: int64(len(body))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
		add(blob+digestOf(cfg), cfg)
		add(path, layer)
		add("manifest.json", []byte(`[{"Config":"`+blob+digestOf(cfg)+`","RepoTags":`+tags+`,"Layers":["`+path+`"]}]`))
		manifest := []byte(`{"config":{"digest":"` + m.Images["worker"] + `"}}`)
		add(blob+digestOf(manifest), manifest)
		add("index.json", []byte(`{"manifests":[{"digest":"sha256:`+digestOf(manifest)+`"}]}`))
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	layerPath := blob + digestOf(layer)
	data := archive("null", layerPath)
	m.BinarySize, m.BinarySHA256 = int64(len(data)), digestOf(data)
	path := filepath.Join(t.TempDir(), "worker.tar.gz")
	if e := os.WriteFile(path, makeArchive(t, m, key, data, ""), 0600); e != nil {
		t.Fatal(e)
	}
	if _, err := ReadOffline(path, pub); err != nil {
		t.Fatal(err)
	}
	for name, corrupted := range map[string][]byte{"tag": archive(`["a:latest"]`, layerPath), "path": archive("null", "../layer"), "layer": archive("null", blob+strings.Repeat("a", 64)), "tail": append(bytes.Clone(data), 1)} {
		if verifyImages(bytes.NewReader(corrupted), m) == nil {
			t.Error(name)
		}
	}
	m.Architecture = "arm64"
	if verifyImages(bytes.NewReader(data), m) == nil {
		t.Fatal("错误架构")
	}
	m.Images["postgres"] = m.Images["worker"]
	if m.Validate(pub) == nil {
		t.Fatal("禁止随 Worker 更新数据库")
	}
}
