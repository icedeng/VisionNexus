//go:build unix

package main

import (
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func verifyIndex(dir, key, channel string) {
	pub, e := upgrader.ReadPublicKey(key)
	must(e)
	b, e := os.ReadFile(filepath.Join(dir, "index.json"))
	must(e)
	sig, e := os.ReadFile(filepath.Join(dir, "index.sig"))
	must(e)
	idx, e := upgrader.VerifyIndex(b, sig, pub, channel, time.Now())
	must(e)
	fmt.Println(idx.Sequence)
}

const suffix = ".visionnexus-release.tar.gz"

// 手动包来自同一次导出的原始负载，不包含代理信封。目录索引仅从验签通过的包生成。
func catalogPair(root, name string, pub ed25519.PublicKey, build string) []upgrader.Artifact {
	tmp, e := os.MkdirTemp("", "visionnexus-catalog-*")
	must(e)
	defer os.RemoveAll(tmp)
	in, e := os.Open(name)
	must(e)
	defer in.Close()
	m, e := upgrader.Extract(in, tmp, pub)
	must(e)
	if m.Format != 2 || m.Version != version() || m.Build != build {
		panic("目录中的发布包格式、版本或构建不一致")
	}
	manual := strings.TrimSuffix(name, suffix) + "-manual.tar.gz"
	src, e := os.Open(filepath.Join(tmp, "image.tar"))
	must(e)
	defer src.Close()
	out, e := os.OpenFile(manual, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(e)
	defer out.Close()
	z := gzip.NewWriter(out)
	_, e = io.Copy(z, src)
	must(e)
	must(z.Close())
	must(out.Sync())
	published, e := time.Parse(time.RFC3339, m.PublishedAt)
	must(e)
	pair := make([]upgrader.Artifact, 0, 2)
	for i, n := range []string{name, manual} {
		rel, e := filepath.Rel(root, n)
		must(e)
		digest, size := fileHash(n)
		pair = append(pair, upgrader.Artifact{
			ID: filepath.Base(n), Path: filepath.ToSlash(rel), Purpose: []string{"agent", "manual"}[i],
			Version: m.Version, ArtifactType: m.ArtifactType, OS: m.OS, Architecture: m.Architecture,
			Size: size, SHA256: digest, FromVersions: m.FromVersions, SchemaTo: m.SchemaTo,
			Grade: m.Grade, Notes: m.Notes, Impact: m.Impact, PublishedAt: published,
		})
	}
	return pair
}

func signIndex(priv ed25519.PrivateKey, root, channel string, sequence int64, ttl time.Duration, build string) {
	if (channel != "stable" && channel != "beta") || build == "" || sequence < 1 || ttl <= 0 {
		panic("必须指定有效通道、构建号、序号和有效期")
	}
	pub := priv.Public().(ed25519.PublicKey)
	now := time.Now().UTC()
	idx := upgrader.Index{Product: "visionnexus", Channel: channel, Sequence: sequence, PublishedAt: now, ExpiresAt: now.Add(ttl)}
	names, e := filepath.Glob(filepath.Join(root, "releases", version(), "*", "*"+suffix))
	must(e)
	if len(names) == 0 {
		panic("缺少签名发布包")
	}
	seen := map[string]bool{}
	for _, name := range names {
		pair := catalogPair(root, name, pub, build)
		a := pair[0]
		target := a.ArtifactType + "/" + a.OS + "/" + a.Architecture
		if seen[target] {
			panic("同一平台存在重复产物")
		}
		seen[target] = true
		idx.Releases = append(idx.Releases, pair...)
	}
	writeIndex(root, idx, priv)
}

// 续签只改变序号与时间。旧索引可过期，但必须在签发时有效且由同一密钥签名。
func renewIndex(priv ed25519.PrivateKey, root, dest, channel string, sequence int64, ttl time.Duration) {
	if (channel != "stable" && channel != "beta") || ttl <= 0 || dest == "" {
		panic("必须指定有效通道、有效期与全新输出目录")
	}
	b, err := os.ReadFile(filepath.Join(root, channel, "index.json"))
	must(err)
	sig, err := os.ReadFile(filepath.Join(root, channel, "index.sig"))
	must(err)
	var original struct {
		PublishedAt time.Time `json:"published_at"`
	}
	must(json.Unmarshal(b, &original))
	idx, err := upgrader.VerifyIndex(b, sig, priv.Public().(ed25519.PublicKey), channel, original.PublishedAt)
	must(err)
	now := time.Now().UTC()
	if idx.PublishedAt.After(now) || sequence <= idx.Sequence || len(idx.Releases) == 0 {
		panic("请核对原索引时间、产物和递增序号")
	}
	must(os.Mkdir(dest, 0700))
	for _, entry := range idx.Releases {
		func() {
			src, err := os.Open(filepath.Join(root, entry.Path))
			must(err)
			defer src.Close()
			name := filepath.Join(dest, entry.Path)
			must(os.MkdirAll(filepath.Dir(name), 0700))
			out, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			must(err)
			defer out.Close()
			_, err = io.Copy(out, io.LimitReader(src, entry.Size+1))
			must(err)
			must(out.Sync())
			if digest, size := fileHash(name); digest != entry.SHA256 || size != entry.Size {
				panic("归档文件与原签名索引不一致")
			}
		}()
	}
	idx.Sequence, idx.PublishedAt, idx.ExpiresAt = sequence, now, now.Add(ttl)
	writeIndex(dest, idx, priv)
}

func writeIndex(root string, idx upgrader.Index, priv ed25519.PrivateKey) {
	b, e := json.MarshalIndent(idx, "", "  ")
	must(e)
	sig := ed25519.Sign(priv, b)
	_, e = upgrader.VerifyIndex(b, sig, priv.Public().(ed25519.PublicKey), idx.Channel, time.Now())
	must(e)
	dir := filepath.Join(root, idx.Channel)
	must(os.Mkdir(dir, 0700))
	writeNew(filepath.Join(dir, "index.json"), b)
	writeNew(filepath.Join(dir, "index.sig"), sig)
	fmt.Printf("已签发 %s 索引 %d，共 %d 项产物\n", idx.Channel, idx.Sequence, len(idx.Releases))
}
