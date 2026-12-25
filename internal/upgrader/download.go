package upgrader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

type DownloadInput struct {
	ID      string `json:"id"`
	Purpose string `json:"purpose"`
}
type transfer struct {
	artifact   Artifact
	policy     Policy
	generation context.Context
	src        source
	expiry     time.Time
	cached     *CatalogItem
}

func (c *Center) selectArtifact(ctx context.Context, in DownloadInput) (transfer, error) {
	t := c.target(ctx)
	var status Status
	if in.Purpose == "agent" {
		var state string
		status, state = c.Status(ctx, t)
		if state != "ready" {
			return transfer{}, errors.New("代理未就绪，请先更新或配置升级服务")
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	src, err := sourceFor(s.Policy, c.key)
	if err != nil {
		return transfer{}, err
	}
	idx, _, err := src.verify(s.Cache, s.Marks[src.domain()])
	if err != nil {
		return transfer{}, err
	}
	for _, u := range idx.Match(t) {
		if u.ID == in.ID && u.Purpose == in.Purpose && u.BlockedReason == "" {
			j := transfer{artifact: u.Artifact, policy: s.Policy, generation: c.generation, src: src, expiry: idx.ExpiresAt}
			for _, item := range status.Releases {
				if item.ArchiveSHA256 == u.SHA256 && item.Block(t, false) == "" {
					j.cached = &item
					break
				}
			}
			return j, nil
		}
	}
	return transfer{}, errors.New("没有匹配的受信发布文件，请重新检查")
}
func (c *Center) Local(ctx context.Context, in DownloadInput, w http.ResponseWriter) error {
	if in.Purpose != "manual" {
		return errors.New("仅允许手动发布文件")
	}
	job, err := c.selectArtifact(ctx, in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(job.generation, cancel)
	defer stop()
	f, err := job.src.fetch(ctx, job.artifact, c.dir, func(int64) {})
	if err != nil {
		return err
	}
	defer discardFile(f)
	if fresh, e := c.selectArtifact(ctx, in); e != nil || fresh.artifact.SHA256 != job.artifact.SHA256 || job.generation.Err() != nil || ctx.Err() != nil || !job.expiry.After(time.Now()) {
		return errors.New("授权或索引已失效")
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+job.artifact.ID+`"`)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(job.artifact.Size, 10))
	w.Header().Set("X-Content-SHA256", job.artifact.SHA256)
	_, _ = io.Copy(w, f)
	return nil
}
func (c *Center) Download(id string) (Download, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range c.downloads {
		if d.ID == id {
			return d, true
		}
	}
	return Download{}, false
}
func (c *Center) Start(ctx context.Context, in DownloadInput) (Download, error) {
	return c.start(ctx, in, nil)
}
func (c *Center) start(ctx context.Context, in DownloadInput, expected *Policy) (Download, error) {
	// 向导准备发布包时不得附带提交无人值守安装计划。
	prepare := in.Purpose == "prepare"
	if prepare {
		in.Purpose = "agent"
	}
	if in.Purpose != "agent" {
		return Download{}, errors.New("服务端只接受代理安装包")
	}
	job, err := c.selectArtifact(ctx, in)
	if err != nil {
		return Download{}, err
	}
	if prepare {
		job.policy.AutoInstall = false
	}
	a := job.artifact
	c.mu.Lock()
	defer c.mu.Unlock()
	if job.generation.Err() != nil || expected != nil && job.policy.Version != expected.Version {
		return Download{}, errors.New("策略已变更")
	}
	for _, d := range c.downloads {
		if d.Phase == "downloading" || d.Phase == "verifying" {
			if d.Digest == a.SHA256 && !prepare {
				return d, nil
			}
			return Download{}, errors.New("已有下载任务，请稍后再试")
		}
	}
	d := Download{ID: "d-" + newID(), Version: a.Version, Phase: "downloading", Size: a.Size, Digest: a.SHA256}
	c.downloads = append([]Download{d}, c.downloads[:min(19, len(c.downloads))]...)
	go c.receive(d, job)
	return d, nil
}
func (c *Center) receive(d Download, j transfer) {
	ctx, cancel := context.WithTimeout(j.generation, 40*time.Minute)
	defer cancel()
	update := func(phase, msg string) {
		c.mu.Lock()
		defer c.mu.Unlock()
		d.Phase = phase
		d.Message = msg
		c.downloads[0] = d
		if phase == "failed" || phase == "succeeded" {
			next := c.state
			next.notify(d.Version + " · " + msg)
			_ = c.save(next)
		}
	}
	var item CatalogItem
	if j.cached != nil {
		d.Bytes = d.Size
		update("verifying", "正在复核已缓存的签名与摘要")
		body, _ := json.Marshal(Installation{PackageID: j.cached.ID})
		if err := c.agent(ctx, "/reuse", bytes.NewReader(body), int64(len(body)), &j, &item); err != nil {
			update("failed", err.Error())
			return
		}
	} else {
		f, err := j.src.fetch(ctx, j.artifact, c.dir, func(n int64) { d.Bytes = n; update("downloading", "下载中") })
		if err != nil {
			update("failed", err.Error())
			return
		}
		defer discardFile(f)
		update("verifying", "正在校验签名与摘要")
		if fresh, e := c.selectArtifact(ctx, DownloadInput{j.artifact.ID, "agent"}); e != nil || fresh.artifact.SHA256 != d.Digest || ctx.Err() != nil {
			update("failed", "索引过期或策略已变化")
			return
		}
		if err = c.agent(ctx, "/packages", io.LimitReader(f, d.Size), d.Size, &j, &item); err != nil {
			update("failed", err.Error())
			return
		}
	}
	if item.ArchiveSHA256 != d.Digest || item.Version != d.Version || item.Architecture != j.artifact.Architecture || item.ArtifactType != j.artifact.ArtifactType || item.SchemaTo != j.artifact.SchemaTo || item.OS != j.artifact.OS || item.Grade != j.artifact.Grade {
		update("failed", "签名清单与索引不一致，禁止调度")
		return
	}
	if j.policy.AutoInstall && item.Block(c.target(ctx), true) == "" {
		p := Probe{Target: c.target(ctx)}
		c.Authorize(&p)
		if !p.AutoInstall || p.PolicyHash != hashValue(j.policy.installPolicy()) || p.AuthorizedArchive != d.Digest {
			update("succeeded", "已验签入库，当前目标未获自动安装授权")
			return
		}
		plan := Plan{Policy: j.policy.installPolicy(), PackageID: item.ID, ExpiresAt: j.expiry, Digest: item.SHA256, ArchiveSHA256: d.Digest}
		body, _ := json.Marshal(plan)
		if err := c.agent(ctx, "/plan", bytes.NewReader(body), int64(len(body)), nil, nil); err != nil {
			update("failed", "已验签入库，维护计划提交失败")
			return
		}
	}
	update("succeeded", "已下载并验证签名与摘要")
}
