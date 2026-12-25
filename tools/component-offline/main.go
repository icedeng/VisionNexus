//go:build unix

// component-offline 只搬运已签发的组件索引及包，无签名和安装能力。
package main

import (
	"archive/zip"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
	cp "github.com/icedeng/VisionNexus/internal/upgrader/componentpkg"
)

func main() {
	export := flag.String("export", "", "签名发行目录。与 -import 二选一")
	root := flag.String("import", "", "接收端已安装站点的绝对根目录，只写入签名索引")
	bundle := flag.String("bundle", "", "可携带的 ZIP 文件")
	channel := flag.String("channel", "stable", "stable 或 beta")
	components := flag.String("components", "", "导出 gateway、upgrader 或独立的 sightcore、sightcore-worker，多项用逗号分隔")
	sight := flag.Bool("sightcore", false, "只处理 SightCore 独立发行身份和清单")
	arch := flag.String("arch", "", "导出时选择 amd64 或 arm64")
	key := flag.String("key", "", "导出时指定受信公钥文件，导入端只读站点已配置的公钥")
	flag.Parse()
	if (*export == "") == (*root == "") || *bundle == "" || *channel != "stable" && *channel != "beta" {
		log.Fatal("请核对操作、通道与离线包路径")
	}
	var err error
	if *export != "" {
		if *arch != "amd64" && *arch != "arm64" {
			log.Fatal("请指定目标架构")
		}
		err = pack(*export, *bundle, *key, *channel, *arch, strings.Split(*components, ","), *sight)
	} else {
		if !filepath.IsAbs(*root) || filepath.Clean(*root) != *root || *key != "" || *components != "" || *arch != "" {
			log.Fatal("导入只接受站点绝对根目录、离线包路径和通道")
		}
		err = installCatalog(*root, *bundle, *channel, *sight)
	}
	if err != nil {
		log.Fatal(err)
	}
}

type document struct{ raw, sig []byte }

func load(fsys fs.FS, dir string) (document, error) {
	read := func(s string, max int64) ([]byte, error) {
		f, e := fsys.Open(dir + "/" + s)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, max+1))
		if int64(len(b)) > max {
			return nil, errors.New("索引或签名过大")
		}
		return b, e
	}
	b, e := read("index.json", cp.MaxIndex)
	if e != nil {
		return document{}, e
	}
	sig, e := read("index.sig", ed25519.SignatureSize)
	return document{b, sig}, e
}
func (d document) copy(write func(name string, r io.Reader) error, name string) error {
	for suffix, data := range map[string][]byte{"json": d.raw, "sig": d.sig} {
		if e := write(name+"/index."+suffix, strings.NewReader(string(data))); e != nil {
			return e
		}
	}
	return nil
}
func (d document) verify(name, channel string, pub ed25519.PublicKey, ref cp.Reference) ([]cp.Artifact, error) {
	if name == "platform" {
		idx, e := upgrader.VerifyIndex(d.raw, d.sig, pub, channel, time.Now())
		if e != nil {
			return nil, e
		}
		return nil, ref.Check(d.raw, idx.Sequence)
	}
	idx, e := cp.VerifyIndex(d.raw, d.sig, pub, name, channel, time.Now())
	if e != nil {
		return nil, e
	}
	return idx.Releases, ref.Check(d.raw, idx.Sequence)
}
func pack(root, bundle, key, channel, arch string, components []string, sight bool) error {
	pub, e := upgrader.ReadPublicKey(key)
	if e != nil {
		return e
	}
	source := os.DirFS(root)
	d, e := load(source, "compatibility/"+channel)
	if e != nil {
		return e
	}
	combo, e := cp.VerifyCompatibility(d.raw, d.sig, pub, channel, time.Now())
	if e != nil {
		return e
	}
	for name := range combo.Indexes {
		if cp.IsSightCore(name) != sight {
			return errors.New("请核对导出签名域及 -sightcore 选项")
		}
	}
	f, e := os.OpenFile(bundle, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(bundle)
		}
	}()
	z := zip.NewWriter(f)
	seen := map[string]bool{}
	write := func(name string, r io.Reader) error {
		if seen[name] {
			return errors.New("重复导出组件")
		}
		seen[name] = true
		w, e := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if e != nil {
			return e
		}
		_, e = io.Copy(w, r)
		return e
	}
	if e = d.copy(write, "compatibility"); e != nil {
		return e
	}
	if _, ok := combo.Indexes["platform"]; ok {
		components = append(components, "platform")
	}
	for _, name := range components {
		dir := "components/" + name + "/" + channel
		if name == "platform" {
			dir = channel
		} else if name != "upgrader" && name != "gateway" && !cp.IsSightCore(name) {
			return errors.New("不支持的组件")
		}
		if cp.IsSightCore(name) != sight {
			return errors.New("禁止跨签名域导出")
		}
		idx, e := load(source, dir)
		if e != nil {
			return e
		}
		arts, e := idx.verify(name, channel, pub, combo.Indexes[name])
		if e != nil {
			return e
		}
		if e = idx.copy(write, name); e != nil {
			return e
		}
		matched := false
		for _, a := range arts {
			if a.Architecture != arch {
				continue
			}
			if e = cp.VerifyPackage(filepath.Join(root, a.Path), a, pub, ""); e != nil {
				return e
			}
			input, e := source.Open(a.Path)
			if e != nil {
				return e
			}
			e = write("packages/"+a.ID, io.LimitReader(input, a.Size))
			_ = input.Close()
			if e != nil {
				return e
			}
			matched = true
		}
		if name != "platform" && !matched {
			return fmt.Errorf("无匹配架构的 %s 包", name)
		}
	}
	if e = z.Close(); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	ok = true
	fmt.Println("已导出签名索引与选定架构的组件包")
	return nil
}
func installCatalog(root, bundle, channel string, sight bool) error {
	state := filepath.Join(root, "upgrader")
	pub, e := upgrader.ReadPublicKey(filepath.Join(state, "release-public.pem"))
	if e != nil {
		return e
	}
	base := filepath.Join(state, "offline")
	names := []string{"platform", "gateway", "upgrader"}
	if sight {
		key, e := upgrader.ReadPublicKey(filepath.Join(state, "sightcore-public.pem"))
		if e != nil || key.Equal(pub) {
			return errors.New("请先登记独立的 SightCore 验签公钥")
		}
		pub, base = key, filepath.Join(state, "offline-sightcore")
		names = []string{"sightcore", "sightcore-worker"}
	}
	lock := filepath.Join(state, "release.lock")
	if root == "/srv/visionnexus" {
		lock = "/run/lock/visionnexus-v1-release.lock"
	}
	l, e := upgrader.ExclusiveLock(lock)
	if e != nil {
		return e
	}
	defer l.Close()
	z, e := zip.OpenReader(bundle)
	if e != nil {
		return e
	}
	defer z.Close()
	files := map[string]bool{}
	for _, f := range z.File {
		if !fs.ValidPath(f.Name) || !f.Mode().IsRegular() || f.Method != zip.Store || files[f.Name] {
			return errors.New("离线包存在不支持的文件或重复条目")
		}
		files[f.Name] = true
	}
	// 不解压外部路径，仅读取固定名称的签名元数据。程序仍由管理员经升级中心上传。
	d, e := load(z, "compatibility")
	if e != nil {
		return e
	}
	combo, e := cp.VerifyCompatibility(d.raw, d.sig, pub, channel, time.Now())
	if e != nil {
		return e
	}
	for name := range combo.Indexes {
		if cp.IsSightCore(name) != sight {
			return errors.New("禁止跨签名域导入")
		}
	}
	if e = os.MkdirAll(base, 0700); e != nil {
		return e
	}
	dest := filepath.Join(base, channel)
	old, e := load(os.DirFS(dest), "compatibility")
	if e == nil {
		var stamp struct {
			PublishedAt time.Time `json:"published_at"`
		}
		if e = json.Unmarshal(old.raw, &stamp); e != nil {
			return e
		}
		prior, e := cp.VerifyCompatibility(old.raw, old.sig, pub, channel, stamp.PublishedAt)
		if e != nil {
			return e
		}
		if combo.Sequence < prior.Sequence || combo.Sequence == prior.Sequence && upgrader.Digest(d.raw) != upgrader.Digest(old.raw) {
			return errors.New("拒绝兼容清单序号回退或同序号覆盖")
		}
		for k, ref := range combo.Indexes {
			prev := prior.Indexes[k]
			if ref.Sequence < prev.Sequence || ref.Sequence == prev.Sequence && ref.SHA256 != prev.SHA256 {
				return errors.New("拒绝组件索引回退或同序号覆盖")
			}
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	stage, e := os.MkdirTemp(base, ".import-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	write := func(name string, r io.Reader) error {
		path := filepath.Join(stage, name)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			return e
		}
		b, e := io.ReadAll(r)
		if e != nil {
			return e
		}
		return os.WriteFile(path, b, 0600)
	}
	if e = d.copy(write, "compatibility"); e != nil {
		return e
	}
	count := 0
	for _, name := range names {
		if !files[name+"/index.json"] && name != "platform" {
			continue
		}
		if _, ok := combo.Indexes[name]; !ok && name == "platform" {
			continue
		}
		idx, e := load(z, name)
		if e != nil {
			return e
		}
		if _, e = idx.verify(name, channel, pub, combo.Indexes[name]); e != nil {
			return e
		}
		if e = idx.copy(write, name); e != nil {
			return e
		}
		if name != "platform" {
			count++
		}
	}
	if count == 0 {
		return errors.New("未包含任何受信组件索引")
	}
	previous := stage + ".previous"
	if e = os.Rename(dest, previous); e != nil && !os.IsNotExist(e) {
		return e
	}
	if err := os.Rename(stage, dest); err != nil {
		if e == nil {
			if restore := os.Rename(previous, dest); restore != nil {
				return fmt.Errorf("无法恢复原索引，请核对 %s", previous)
			}
		}
		return err
	}
	fmt.Printf("已导入 %d 个组件索引，兼容清单序号 %d。请在升级中心上传 packages 下的签名包。\n", count, combo.Sequence)
	return nil
}
