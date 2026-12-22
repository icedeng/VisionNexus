package upgrader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NativeExecutable 仅打开当前登记的版本目录，不接受网页或环境传入可执行文件。
func NativeExecutable(root string) (string, error) {
	dir, err := currentNative(root)
	if err != nil {
		return "", err
	}
	return releaseExecutable(root, dir)
}
func releaseExecutable(root, dir string) (string, error) {
	if filepath.Dir(dir) != filepath.Join(root, "releases") || !serviceName.MatchString(filepath.Base(dir)) || realDirectory(dir) != nil {
		return "", errors.New("原生程序目录不在登记的 releases 下")
	}
	name := "visionnexus"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, path := range []string{name, "www/index.html", "LICENSE", "NOTICE.md", "THIRD_PARTY_NOTICES.md"} {
		st, e := os.Lstat(filepath.Join(dir, path))
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return "", errors.New("原生发布内容缺失或包含链接")
		}
	}
	return filepath.Join(dir, name), nil
}
func (a *Agent) nativeDigest(ctx context.Context, dir string) (string, error) {
	exe, err := releaseExecutable(a.Root, dir)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		if _, err := a.run(ctx, nil, nil, "/usr/bin/codesign", "--verify", "--strict", "-R=anchor apple generic", exe); err != nil {
			return "", errors.New("macOS 应用平台签名未通过验证")
		}
	}
	hash := sha256.New()
	for _, part := range []string{filepath.Base(exe), "www", "LICENSE", "NOTICE.md", "THIRD_PARTY_NOTICES.md", "third_party/licenses", "schema.guard"} {
		err := filepath.WalkDir(filepath.Join(dir, part), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			st, err := d.Info()
			if err != nil || !st.Mode().IsRegular() {
				return errors.New("程序目录有异常文件")
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			fmt.Fprintf(hash, "%s\x00%d\x00", strings.TrimPrefix(path, dir), st.Size())
			n, err := io.Copy(hash, f)
			if err != nil || n != st.Size() {
				return errors.New("程序文件不可读或正在变更")
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
func (a *Agent) verifyNative(ctx context.Context, dir, digest string) error {
	actual, err := a.nativeDigest(ctx, dir)
	if err != nil || actual != digest {
		return errors.New("原生版本内容变化，禁止切换")
	}
	return nil
}
func (a *Agent) nativeSite(ctx context.Context, healthy bool) (s Site, err error) {
	if healthy {
		if err := a.nativeService(ctx, "check"); err != nil {
			return s, err
		}
	}
	s.Image, err = currentNative(a.Root)
	if err != nil {
		return s, errors.New("未找到原生应用当前版本指针")
	}
	s.Reference, err = a.nativeDigest(ctx, s.Image)
	s.Env = s.Reference
	return s, err
}
func (a *Agent) prepareNative(ctx context.Context, t *Task, m Manifest, dir string) error {
	releases := filepath.Join(a.Root, "releases")
	if realDirectory(releases) != nil || !space(releases, m.Size) {
		return errors.New("版本目录不可用或存储空间不足")
	}
	if !idPattern.MatchString(t.ID) || !versionPattern.MatchString(m.Version) || !validSchema.MatchString(m.SchemaTo) {
		return errors.New("原生版本标识无效")
	}
	dest := filepath.Join(releases, m.Version+"-"+t.ID[:12])
	if err := ExtractNative(dir, m, dest); err != nil {
		return err
	}
	if err := atomicWrite(filepath.Join(dest, "schema.guard"), []byte(m.SchemaTo+"\n")); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Join(dest, "schema.guard"), 0644); err != nil {
		return err
	}
	if err := filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return errors.Join(os.Chmod(path, 0755), syncDirectory(path))
		}
		return nil
	}); err != nil {
		return err
	}
	digest, err := a.nativeDigest(ctx, dest)
	if err != nil {
		return err
	}
	t.TargetImage = dest
	t.TargetEnv = digest
	return syncDirectory(releases)
}
func (a *Agent) switchNative(ctx context.Context, old, next, digest string) error {
	if err := a.verifyNative(ctx, next, digest); err != nil {
		return err
	}
	current, err := currentNative(a.Root)
	if err != nil || current != old {
		return errors.New("原生版本指针发生变化")
	}
	if err := a.nativeService(ctx, "stop"); err != nil {
		return err
	}
	current, err = currentNative(a.Root)
	if err != nil || current != old {
		return errors.New("停服期间版本指针发生变化")
	}
	if err := pointNative(a.Root, next); err != nil {
		return err
	}
	return a.nativeService(ctx, "start")
}
