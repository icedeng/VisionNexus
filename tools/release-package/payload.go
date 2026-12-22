//go:build unix

package main

import (
	"archive/tar"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func version() string { b, e := os.ReadFile("VERSION"); must(e); return strings.TrimSpace(string(b)) }
func fileHash(name string) (string, int64) {
	f, e := os.Open(name)
	must(e)
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	must(e)
	return hex.EncodeToString(h.Sum(nil)), n
}

// 跨平台读取目标构建的版本和只读结构保护标记。签名机不启动目标二进制。
func readBuild(name string, m *upgrader.Manifest) {
	info, e := buildinfo.ReadFile(name)
	must(e)
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			m.OS = setting.Value
		case "GOARCH":
			m.Architecture = setting.Value
		}
	}
	data, e := os.ReadFile(name)
	must(e)
	stamp := regexp.MustCompile(`VISIONNEXUS_BUILD_V1\[(v[0-9a-zA-Z.-]+)@([0-9a-zA-Z.-]+)\]`).FindAllSubmatch(data, 2)
	guard := regexp.MustCompile(`VISIONNEXUS_SCHEMA_GUARD_V1\[([0-9.]+)\]`).FindAllSubmatch(data, 2)
	if len(stamp) != 1 || len(guard) != 1 || m.OS == "" || m.Architecture == "" {
		panic("未找到唯一构建和结构标记，需用 make build/package 构建且禁用 UPX")
	}
	m.Version = string(stamp[0][1])
	m.Build = string(stamp[0][2])
	m.SchemaTo = string(guard[0][1])
	m.NoAutoMigrate = true
}
func docker(args ...string) string {
	b, e := exec.Command("docker", args...).Output()
	must(e)
	return strings.TrimSpace(string(b))
}
func packDocker(image, dir, output string, m *upgrader.Manifest) {
	inspect := func() string {
		return docker("image", "inspect", image, "--format", `{{.Id}}|{{.Architecture}}|{{.Os}}|{{index .Config.Labels "org.opencontainers.image.version"}}`)
	}
	snapshot := inspect()
	parts := strings.Split(snapshot, "|")
	if len(parts) != 4 {
		panic("镜像元数据不完整")
	}
	m.Image, m.ImageID = image, parts[0]
	if m.Format == 1 {
		m.Architecture, m.OS, m.Version = parts[1], parts[2], parts[3]
	} else {
		m.ArtifactType = "service"
		bin := "/app/visionnexus"
		if strings.HasPrefix(image, "visionnexus:") {
			m.ArtifactType = "quick"
			bin = "/opt/media/bin/visionnexus"
		}
		id := docker("create", "--pull=never", "--network=none", m.ImageID)
		defer exec.Command("docker", "rm", "-v", id).Run()
		name := filepath.Join(dir, "visionnexus")
		docker("cp", id+":"+bin, name)
		readBuild(name, m)
		if m.Architecture != parts[1] || m.OS != parts[2] || m.Version != parts[3] {
			panic("镜像版本、平台与内部应用不一致")
		}
	}
	docker("save", "--output", output, image)
	if inspect() != snapshot {
		panic("制包期间镜像已变化")
	}
}

func packNative(root, output string, m *upgrader.Manifest) {
	m.ArtifactType = "native"
	exe := "visionnexus"
	if _, e := os.Stat(filepath.Join(root, "visionnexus.exe")); e == nil {
		exe += ".exe"
	}
	readBuild(filepath.Join(root, exe), m)
	file, e := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(e)
	defer file.Close()
	tw := tar.NewWriter(file)
	files := sha256.New()
	for _, name := range []string{exe, "www", "LICENSE", "NOTICE.md", "THIRD_PARTY_NOTICES.md", "third_party/licenses"} {
		must(filepath.WalkDir(filepath.Join(root, name), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if !d.Type().IsRegular() {
				return fmt.Errorf("不允许链接或特殊文件: %s", path)
			}
			rel, e := filepath.Rel(root, path)
			if e != nil {
				return e
			}
			rel = filepath.ToSlash(rel)
			src, e := os.Open(path)
			if e != nil {
				return e
			}
			defer src.Close()
			info, e := src.Stat()
			if e != nil {
				return e
			}
			mode := int64(0644)
			if rel == exe {
				mode = 0755
			}
			if e = tw.WriteHeader(&tar.Header{Name: rel, Size: info.Size(), Mode: mode}); e != nil {
				return e
			}
			h := sha256.New()
			if _, e = io.Copy(io.MultiWriter(tw, h), src); e != nil {
				return e
			}
			fmt.Fprintf(files, "%x  %s\n", h.Sum(nil), rel)
			return nil
		}))
	}
	must(tw.Close())
	m.FilesSHA256 = hex.EncodeToString(files.Sum(nil))
}
