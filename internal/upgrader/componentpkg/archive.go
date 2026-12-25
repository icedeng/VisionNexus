package componentpkg

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"reflect"
)

// ReadOffline 只接受带独立签名的组件包，返回派生的归档身份，调用方另行检查现场授权和允许的版本组合。
func ReadOffline(file string, pub ed25519.PublicKey) (Artifact, error) {
	return readPackage(file, pub, nil, nil)
}

// VerifyPackage 同一次读取复核归档、清单及程序。dest 必须是受控目录内尚不存在的暂存路径。
func VerifyPackage(file string, a Artifact, pub ed25519.PublicKey, dest string) error {
	if err := a.Validate(pub); err != nil {
		return err
	}
	if dest == "" {
		_, err := readPackage(file, pub, &a, nil)
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dest)
		}
	}()
	if _, err = readPackage(file, pub, &a, out); err != nil {
		return err
	}
	if !IsSightCore(a.Component) {
		if err = out.Chmod(0700); err != nil {
			return err
		}
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}
func readPackage(file string, pub ed25519.PublicKey, want *Artifact, dst io.Writer) (Artifact, error) {
	var empty Artifact
	f, err := os.Open(file)
	if err != nil {
		return empty, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxImagePackage || want != nil && want.Size != info.Size() {
		return empty, errors.New("组件归档类型或长度错误")
	}
	h := sha256.New()
	limited := &io.LimitedReader{R: f, N: info.Size() + 1}
	br := bufio.NewReader(io.TeeReader(limited, h))
	z, err := gzip.NewReader(br)
	if err != nil {
		return empty, errors.New("组件归档压缩格式错误")
	}
	defer z.Close()
	z.Multistream(false)
	// 限制解压总量，防止超长扩展头和大体积尾随数据。
	const maxPayload = MaxImage + MaxManifest + 4096 + 1
	payload := &io.LimitedReader{R: z, N: MaxManifest + 4096}
	tr := tar.NewReader(payload)
	header := func(name string, limit int64) (int64, error) {
		entry, err := tr.Next()
		if err != nil || entry.Typeflag != tar.TypeReg || entry.Format != tar.FormatUSTAR || entry.Name != name || entry.Linkname != "" || entry.Size < 1 || entry.Size > limit {
			return 0, errors.New("组件归档包含不允许的条目或长度")
		}
		return entry.Size, nil
	}
	if _, err = header("manifest.json", MaxManifest); err != nil {
		return empty, err
	}
	raw, err := io.ReadAll(tr)
	if err != nil {
		return empty, err
	}
	if _, err = header("manifest.sig", ed25519.SignatureSize); err != nil {
		return empty, err
	}
	sig, err := io.ReadAll(tr)
	if err != nil {
		return empty, err
	}
	var m Manifest
	if err = verifyJSON(raw, sig, pub, MaxManifest, &m); err != nil {
		return empty, err
	}
	if err = m.Validate(pub); err != nil {
		return empty, err
	}
	payload.N += MaxImage + 1
	if info.Size() > m.maxPayload()+(1<<20) {
		return empty, errors.New("组件包超限")
	}
	if want != nil && !reflect.DeepEqual(want.Manifest, m) {
		return empty, errors.New("组件清单与索引不一致")
	}
	n, err := header("program", m.maxPayload())
	if err != nil || n != m.BinarySize {
		return empty, errors.New("组件程序长度错误")
	}
	if dst == nil {
		dst = io.Discard
	}
	prog := sha256.New()
	body := io.TeeReader(tr, io.MultiWriter(prog, dst))
	head := make([]byte, 64)
	if IsSightCore(m.Component) {
		if err = verifyImages(body, m); err != nil {
			return empty, err
		}
	} else if _, err = io.ReadFull(body, head); err != nil || !linuxProgram(head, m.Architecture) {
		return empty, errors.New("组件程序系统或架构不符")
	}
	if _, err = io.Copy(io.Discard, body); err != nil || hex.EncodeToString(prog.Sum(nil)) != m.BinarySHA256 {
		return empty, errors.New("组件程序内容与签名不符")
	}
	// 严格要求三条普通记录和两个结束块，不允许 PAX 扩展、额外文件或拼接的 gzip 流。
	if _, err = tr.Next(); err != io.EOF {
		return empty, errors.New("组件归档尾部异常")
	}
	padded := func(n int64) int64 { return (n + 511) / 512 * 512 }
	size := 3*512 + padded(int64(len(raw))) + 512 + padded(n) + 1024
	if _, err = io.ReadFull(payload, head[:1]); err != io.EOF || payload.N != maxPayload-size {
		return empty, errors.New("组件归档校验失败或包含多余内容")
	}
	if _, err = br.ReadByte(); err != io.EOF || limited.N != 1 {
		return empty, errors.New("组件归档含额外数据")
	}
	a := Artifact{Manifest: m, ID: m.Filename(), Path: m.RelativePath(), SHA256: hex.EncodeToString(h.Sum(nil)), Size: info.Size()}
	if want != nil && a.SHA256 != want.SHA256 {
		return empty, errors.New("组件归档与索引摘要不一致")
	}
	return a, nil
}
func linuxProgram(header []byte, arch string) bool {
	// 已签名的 64 位小端 Linux ELF，允许静态或 PIE 构建。
	if !bytes.Equal(header[:7], []byte{'\x7f', 'E', 'L', 'F', 2, 1, 1}) || header[7] != 0 && header[7] != 3 {
		return false
	}
	typ := binary.LittleEndian.Uint16(header[16:])
	machine := binary.LittleEndian.Uint16(header[18:])
	return (typ == 2 || typ == 3) && (arch == "amd64" && machine == 62 || arch == "arm64" && machine == 183)
}
