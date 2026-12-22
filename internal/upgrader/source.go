package upgrader

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

const officialRoot = "https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus"
const githubRoot = "https://github.com/icedeng/VisionNexus/releases/download"

type source struct {
	root, token, channel string
	public               ed25519.PublicKey
	client               *http.Client
	github               bool
}
type signedIndex struct {
	Raw       []byte
	Signature []byte
	Root      string
}
type watermark struct {
	Sequence int64
	Digest   string
}

func (s source) domain() string { return Digest(s.public) + "/" + s.channel }
func (s source) verify(i signedIndex, mark watermark) (Index, watermark, error) {
	if s.root != i.Root {
		return Index{}, mark, errors.New("更新来源已变化，请重新检查")
	}
	idx, err := VerifyIndex(i.Raw, i.Signature, s.public, s.channel, time.Now())
	if err != nil {
		return idx, mark, err
	}
	h := Digest(i.Raw)
	if idx.Sequence < mark.Sequence || idx.Sequence == mark.Sequence && h != mark.Digest {
		return idx, mark, errors.New("索引序号回退或同序号内容发生变化")
	}
	return idx, watermark{idx.Sequence, h}, nil
}
func sourceFor(p Policy, key string) (source, error) {
	var s source
	s.channel = p.Channel
	if p.Channel != "stable" && p.Channel != "beta" {
		return s, errors.New("通道无效")
	}
	private := false
	switch p.Source {
	case "official":
		s.root = strings.TrimRight(os.Getenv("VISIONNEXUS_UPDATE_OFFICIAL"), "/")
		if s.root == "" {
			s.root = officialRoot
		}
	case "github":
		s.root = githubRoot
		s.github = true
	case "private":
		s.root = strings.TrimRight(p.Root, "/")
		if s.root != "" && s.root == strings.TrimRight(os.Getenv("VISIONNEXUS_UPDATE_PRIVATE"), "/") {
			private = true
			s.token = os.Getenv("VISIONNEXUS_UPDATE_TOKEN")
		}
	case "offline":
		return s, errors.New("纯离线模式，未配置更新源")
	default:
		return s, errors.New("未配置更新源")
	}
	u, err := url.Parse(s.root)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(s.root, "%#\\") || u.Path != "" && path.Clean(u.Path) != u.Path {
		return s, errors.New("请使用不含凭据、查询参数和相对路径的 HTTPS 根地址")
	}
	s.public, err = ReadPublicKey(key)
	if err != nil {
		return s, errors.New("未配置有效的索引验签公钥")
	}
	// 在实际拨号时检查解析结果，只有运维登记的私有根地址可以访问内网和携带独立凭据。
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || !private && ip.IsPrivate() {
				continue
			}
			conn, err := (&net.Dialer{Timeout: 6 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
		}
		return nil, errors.New("无法访问受信目标")
	}}
	s.client = &http.Client{Transport: tr, Timeout: 20 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Authorization")
		if !s.github || len(via) > 2 || r.URL.Scheme != "https" || r.URL.User != nil || r.URL.Host != "release-assets.githubusercontent.com" && r.URL.Host != "objects.githubusercontent.com" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	return s, nil
}
func (s source) get(ctx context.Context, rel string, max int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", s.root+"/"+rel, nil)
	if err != nil {
		return nil, errors.New("更新源路径无效")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接更新源，请核对地址、证书及内网授权")
	}
	if res.StatusCode != 200 || res.ContentLength > max {
		res.Body.Close()
		return nil, errors.New("更新源返回异常状态或内容超限")
	}
	return res.Body, nil
}
func (s source) check(ctx context.Context) (signedIndex, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	prefix := s.channel
	if s.github {
		prefix = "channel-" + prefix
	}
	i := signedIndex{Root: s.root}
	for _, file := range []struct {
		name   string
		limit  int64
		target *[]byte
	}{{"index.json", 2 << 20, &i.Raw}, {"index.sig", ed25519.SignatureSize, &i.Signature}} {
		body, err := s.get(ctx, prefix+"/"+file.name, file.limit)
		if err != nil {
			return i, err
		}
		data, err := io.ReadAll(io.LimitReader(body, file.limit+1))
		body.Close()
		if err != nil || int64(len(data)) > file.limit {
			return i, errors.New("索引或签名读取失败")
		}
		*file.target = data
	}
	return i, nil
}
func (s source) fetch(ctx context.Context, a Artifact, dir string, progress func(int64)) (*os.File, error) {
	reserve := a.Size + (1 << 30)
	if a.Purpose == "agent" {
		reserve += MaxImage
	}
	if n, e := freeBytes(dir); e != nil || n < reserve {
		return nil, errors.New("下载、解包及备份预留空间不足")
	}
	rel := a.Path
	if s.github {
		rel = a.Version + "/" + a.ID
	}
	body, err := s.get(ctx, rel, a.Size)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	f, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return nil, errors.New("无法创建下载暂存文件")
	}
	ok := false
	defer func() {
		if !ok {
			discardFile(f)
		}
	}()
	h := sha256.New()
	out := io.MultiWriter(f, h)
	buf := make([]byte, 256<<10)
	var received int64
	for {
		n, e := body.Read(buf)
		if n > 0 {
			received += int64(n)
			if received > a.Size {
				return nil, errors.New("下载超过签名长度")
			}
			if _, err = out.Write(buf[:n]); err != nil {
				return nil, errors.New("写入下载文件失败")
			}
			progress(received)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, errors.New("下载中断")
		}
	}
	if received != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return nil, errors.New("发布文件摘要或大小与签名索引不匹配")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	ok = true
	return f, nil
}
func discardFile(f *os.File) { _ = f.Close(); _ = os.Remove(f.Name()) }
