package upgrader

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// 原生版本目录不接收配置、服务定义、升级器、链接或安装脚本。
var nativePath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

func checkNative(dir string, m Manifest, dest string) error {
	f, err := os.Open(filepath.Join(dir, "image.tar"))
	if err != nil {
		return err
	}
	defer f.Close()
	dataHash := sha256.New()
	src := io.TeeReader(io.LimitReader(f, MaxImage+1), dataHash)
	filesHash := sha256.New()
	tr := tar.NewReader(src)
	exe := "visionnexus"
	if m.OS == "windows" {
		exe += ".exe"
	}
	seen := map[string]bool{}
	licenses, entry := false, false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		n := h.Name
		key := strings.ToLower(n)
		if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > MaxImage || len(seen) >= 50000 || len(n) > 1024 || seen[key] || !nativePath.MatchString(n) || !fs.ValidPath(n) || !filepath.IsLocal(n) || strings.HasSuffix(n, ".") || strings.Contains(n, "./") {
			return errors.New("原生包路径非法、重复或内容超限")
		}
		mode := fs.FileMode(0644)
		switch {
		case n == exe:
			mode = 0755
		case n == "www/index.html":
			entry = true
		case n == "LICENSE", n == "NOTICE.md", n == "THIRD_PARTY_NOTICES.md", strings.HasPrefix(n, "www/"):
		case strings.HasPrefix(n, "third_party/licenses/") && strings.HasSuffix(n, ".txt"):
			licenses = true
		default:
			return errors.New("原生包包含非发布文件")
		}
		seen[key] = true
		sum := sha256.New()
		if dest == "" {
			_, err = io.CopyN(sum, tr, h.Size)
		} else {
			name := filepath.Join(dest, filepath.FromSlash(n))
			if err = os.MkdirAll(filepath.Dir(name), 0755); err != nil {
				return err
			}
			out, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if e != nil {
				return e
			}
			_, e = io.CopyN(io.MultiWriter(out, sum), tr, h.Size)
			err = errors.Join(e, out.Chmod(mode), out.Sync(), out.Close())
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(filesHash, "%x  %s\n", sum.Sum(nil), n)
	}
	for _, n := range []string{exe, "www/index.html", "license", "notice.md", "third_party_notices.md"} {
		if !seen[n] {
			return fmt.Errorf("原生包缺少 %s", n)
		}
	}
	if _, err := io.Copy(io.Discard, src); err != nil {
		return err
	}
	if !entry || !licenses || hex.EncodeToString(filesHash.Sum(nil)) != m.FilesSHA256 || hex.EncodeToString(dataHash.Sum(nil)) != m.SHA256 {
		return errors.New("原生包内容或签名文件清单不匹配")
	}
	return nil
}

// ExtractNative 只释放到新版本目录，失败时保留原服务目录。
func ExtractNative(dir string, m Manifest, dest string) error {
	if m.Format != 2 || m.ArtifactType != "native" || m.Validate() != nil {
		return errors.New("原生发布清单无效")
	}
	if err := os.Mkdir(dest, 0755); err != nil {
		return err
	}
	if err := checkNative(dir, m, dest); err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	return os.Chmod(dest, 0755)
}
