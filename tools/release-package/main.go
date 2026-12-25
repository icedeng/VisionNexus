//go:build unix

// 发布工具仅由运维离线执行；签名私钥不挂载至应用或升级API。
package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func main() {
	syscall.Umask(0077)
	keyPath := flag.String("key", "", "Ed25519 PKCS8私钥PEM路径")
	initKey := flag.Bool("init-key", false, "初始化私钥和相邻.public.pem，已有文件则拒绝")
	image := flag.String("image", "", "已构建镜像 visionnexus-v1-service:vX.Y.Z")
	from := flag.String("from", "", "支持的来源版本，逗号分隔，必须显式指定")
	replaces := flag.String("replaces-version", "", "仅版本编号调整时填写唯一来源版本，必须与-from一致")
	notes := flag.String("notes", "", "更新说明")
	out := flag.String("out", "", "输出 .visionnexus-release.tar.gz")
	native := flag.String("native", "", "构建后的原生版本目录，含程序、www 和许可文件")
	format := flag.Int("format", 2, "清单格式，旧代理使用 1")
	grade := flag.String("grade", "normal", "升级等级 normal、data 或 major")
	schemaFrom := flag.String("schema-from", "", "人工维护时指定来源结构版本，逗号分隔")
	impact := flag.String("impact", "", "服务影响和风险")
	catalog := flag.String("catalog", "", "复验目录下已签名包，生成手动包和通道索引")
	renew := flag.String("renew-index", "", "从原签名发行目录续签通道索引，-out 指定全新发行目录")
	channel := flag.String("channel", "stable", "stable 或 beta")
	sequence := flag.Int64("sequence", 0, "签名索引递增序号")
	expires := flag.Duration("ttl", 30*24*time.Hour, "签名索引有效期")
	offline := flag.String("verify-package", "", "使用公钥离线复验发布包，输出已签名的清单")
	verify := flag.String("verify-index", "", "使用公钥检查指定目录下的 index.json 和 index.sig")
	build := flag.String("build", "", "核对构建号")
	components := componentFlags()
	flag.Parse()
	if *keyPath == "" {
		log.Fatal("必须指定-key")
	}
	if components.verify != "" {
		components.check(*keyPath, *channel)
		return
	}
	if *initKey {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		must(err)
		b, err := x509.MarshalPKCS8PrivateKey(priv)
		must(err)
		writeNew(*keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: b}))
		b, err = x509.MarshalPKIXPublicKey(pub)
		must(err)
		writeNew(*keyPath+".public.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: b}))
		fmt.Println("发布签名密钥已创建；请单独保存私钥，只向升级服务安装公钥")
		return
	}
	if *offline != "" {
		pub, err := upgrader.ReadPublicKey(*keyPath)
		must(err)
		f, err := os.Open(*offline)
		must(err)
		defer f.Close()
		info, err := f.Stat()
		must(err)
		if !info.Mode().IsRegular() || info.Size() > upgrader.MaxUpload {
			log.Fatal("需要不超过 2 GiB 的常规文件")
		}
		dir, err := os.MkdirTemp("", "visionnexus-verify-*")
		must(err)
		defer os.RemoveAll(dir)
		manifest, err := upgrader.Extract(f, dir, pub)
		must(err)
		must(json.NewEncoder(os.Stdout).Encode(manifest))
		return
	}
	if *verify != "" {
		verifyIndex(*verify, *keyPath, *channel)
		return
	}
	b, err := os.ReadFile(*keyPath)
	must(err)
	block, _ := pem.Decode(b)
	if block == nil {
		log.Fatal("私钥格式无效")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	must(err)
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		log.Fatal("私钥必须为Ed25519")
	}
	if components.action != "" {
		components.sign(priv, *channel, *sequence, *expires, *build, *from, *notes, *impact)
		return
	}
	if *renew != "" {
		renewIndex(priv, *renew, *out, *channel, *sequence, *expires)
		return
	}
	if *catalog != "" {
		signIndex(priv, *catalog, *channel, *sequence, *expires, *build)
		return
	}
	if (*image == "") == (*native == "") || *out == "" || *from == "" || (*format != 1 && *format != 2) || (*format == 1 && (*native != "" || *grade != "normal" || *schemaFrom != "")) {
		log.Fatal("请指定 -image 或 -native、-from 和 -out，并核对格式与等级")
	}
	dir, err := os.MkdirTemp("", "visionnexus-package-*")
	must(err)
	defer os.RemoveAll(dir)
	imagePath := filepath.Join(dir, "image.tar")
	m := upgrader.Manifest{Format: *format, Product: "visionnexus-docker", FromVersions: strings.Split(*from, ","), ReplacesVersion: *replaces, Notes: *notes}
	if *native != "" {
		packNative(*native, imagePath, &m)
	} else {
		packDocker(*image, dir, imagePath, &m)
	}
	m.ImageSHA256, m.ImageSize = fileHash(imagePath)
	if *format == 2 {
		if m.Version != version() || (*build != "" && m.Build != *build) {
			panic("产物版本或构建与发行任务不一致")
		}
		m.Product = "visionnexus"
		m.KeyID = upgrader.KeyID(priv.Public().(ed25519.PublicKey))
		m.Grade = *grade
		m.Size = m.ImageSize
		m.SHA256 = m.ImageSHA256
		m.MinAgentVersion = upgrader.AgentVersion
		m.PublishedAt = time.Now().UTC().Format(time.RFC3339)
		m.SchemaFrom = []string{m.SchemaTo}
		if *schemaFrom != "" {
			m.SchemaFrom = strings.Split(*schemaFrom, ",")
		}
		m.RollbackCompatible = *grade == "normal"
		m.Migration = *grade != "normal"
		m.Impact = *impact
		if m.Impact == "" {
			m.Impact = "应用连接短暂中断"
			if m.ArtifactType == "quick" {
				m.Impact = "应用与媒体服务同时中断"
			}
		}
	}
	must(m.Validate())
	if m.Format == 2 && m.Grade == "normal" {
		for _, from := range m.FromVersions {
			if !m.CanInstall(from) {
				panic("普通更新须高于每个来源版本，重编号需单独授权")
			}
		}
	}
	body, err := json.MarshalIndent(m, "", "  ")
	must(err)
	if len(body) > 64<<10 {
		panic("清单超过 64 KiB，请精简更新说明")
	}
	writeNew(filepath.Join(dir, "manifest.json"), body)
	writeNew(filepath.Join(dir, "manifest.sig"), ed25519.Sign(priv, body))
	_, err = upgrader.Verify(dir, priv.Public().(ed25519.PublicKey))
	must(err)
	output, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	must(err)
	success := false
	defer func() {
		if !success {
			os.Remove(*out)
		}
	}()
	z := gzip.NewWriter(output)
	tarWriter := tar.NewWriter(z)
	for _, name := range []string{"manifest.json", "manifest.sig", "image.tar"} {
		file, err := os.Open(filepath.Join(dir, name))
		must(err)
		info, err := file.Stat()
		must(err)
		must(tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: info.Size(), Typeflag: tar.TypeReg}))
		_, err = io.Copy(tarWriter, file)
		file.Close()
		must(err)
	}
	must(tarWriter.Close())
	must(z.Close())
	must(output.Sync())
	must(output.Close())
	info, err := os.Stat(*out)
	must(err)
	if info.Size() > upgrader.MaxUpload {
		panic("压缩包超过2GB")
	}
	success = true
	f, err := os.Open(*out)
	must(err)
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	must(err)
	fmt.Printf("%s  %s\n", hex.EncodeToString(h.Sum(nil)), *out)
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}
func writeNew(path string, b []byte) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(err)
	_, err = f.Write(b)
	must(err)
	must(f.Sync())
	must(f.Close())
}
