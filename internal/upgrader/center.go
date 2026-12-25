package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

type Notification struct {
	Time    time.Time `json:"time"`
	Message string    `json:"message"`
}
type Download struct {
	ID      string `json:"id"`
	Phase   string `json:"phase"`
	Bytes   int64  `json:"bytes" format:"int64"`
	Size    int64  `json:"size" format:"int64"`
	Message string `json:"message"`
	Version string `json:"version"`
	Digest  string `json:"digest"`
}
type Environment struct {
	Target
	AgentState           string              `json:"agent_state"`
	AgentVersion         string              `json:"agent_version,omitempty"`
	Capabilities         map[string]bool     `json:"capabilities"`
	BlockedReasons       map[string][]string `json:"blocked_reasons"`
	Policy               Policy              `json:"policy"`
	CredentialConfigured bool                `json:"credential_configured"`
	NextWindow           *time.Time          `json:"next_window,omitempty"`
	LastFullCheck        *time.Time          `json:"last_full_check,omitempty"`
	NextPlanWindow       *time.Time          `json:"next_plan_window,omitempty"`
	LastCheckedAt        *time.Time          `json:"last_checked_at,omitempty"`
	CheckError           string              `json:"check_error,omitempty"`
	Updates              []Update            `json:"updates"`
	Notifications        []Notification      `json:"notifications"`
	History              []Task              `json:"history"`
	Downloads            []Download          `json:"downloads"`
}
type centerState struct {
	Policy         Policy
	Cache          signedIndex
	Marks          map[string]watermark
	FullCheck      *time.Time
	LastPlanNotice time.Time
	Checked        *time.Time
	Failure        string
	History        []Task
	Notifications  []Notification
	Attempts       string
	LastAuto       time.Time
	Discovered     string
	Reminders      map[string]reminder
	PolicyHistory  []Policy
}
type Center struct {
	mu       sync.Mutex
	checking sync.Mutex
	// 仅由调度循环持有 checking 时读写，重启后用持久化的检查时间重新核对。
	reconciledAuto   time.Time
	retryComponents  time.Time
	login            chan int64
	loginPending     bool
	autoRunning      bool
	dir, key, socket string
	state            centerState
	client           *http.Client
	target           func(context.Context) Target
	fault            error
	generation       context.Context
	cancel           context.CancelFunc
	downloads        []Download
}

func NewCenter(config, socket string, target func(context.Context) Target) *Center {
	c := &Center{login: make(chan int64, 1), dir: filepath.Join(config, "upgrade-center"), socket: socket, target: target, key: os.Getenv("VISIONNEXUS_UPDATE_KEY")}
	if c.key == "" {
		c.key = filepath.Join(config, "release-public.pem")
	}
	c.generation, c.cancel = context.WithCancel(context.Background())
	c.client = &http.Client{Timeout: 20 * time.Minute, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return DialAgent(ctx, socket) }, DisableKeepAlives: true}, CheckRedirect: localHTTP.CheckRedirect}
	c.state.Policy = DefaultPolicy()
	c.state.Marks = map[string]watermark{}
	if config == "" {
		c.dir = ""
		return c
	}
	if err := readJSON(c.file(), &c.state); err != nil && !errors.Is(err, os.ErrNotExist) || c.state.Policy.Validate() != nil || c.state.Marks == nil {
		c.fault = errors.New("升级策略或索引记录损坏，已停止联网，请运维核对")
		c.state = centerState{Policy: DefaultPolicy()}
	}
	if entries, e := os.ReadDir(c.dir); e == nil {
		for _, f := range entries {
			if strings.HasPrefix(f.Name(), ".download-") && f.Type().IsRegular() {
				_ = os.Remove(filepath.Join(c.dir, f.Name()))
			}
		}
	}
	return c
}
func (c *Center) file() string { return filepath.Join(c.dir, "state.json") }
func (c *Center) save(next centerState) error {
	if c.fault != nil {
		return c.fault
	}
	if c.dir == "" || os.MkdirAll(c.dir, 0700) != nil || atomicJSON(c.file(), next) != nil {
		return errors.New("升级状态写入失败")
	}
	c.state = next
	return nil
}
func (s *centerState) notify(message string) {
	if !s.Policy.Notify {
		return
	}
	s.Notifications = append([]Notification{{time.Now().UTC(), message}}, s.Notifications...)
	s.Notifications = s.Notifications[:min(len(s.Notifications), 30)]
}
func (c *Center) Policy() Policy { c.mu.Lock(); defer c.mu.Unlock(); return c.state.Policy }
func (c *Center) agent(ctx context.Context, path string, body io.Reader, size int64, job *transfer, out any) error {
	if c.socket == "" {
		return errors.New("未配置升级服务")
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, "http://upgrader"+path, body)
	if e != nil {
		return e
	}
	req.ContentLength = size
	if job != nil {
		req.Header.Set("X-Upgrade-Source", job.policy.Source)
		req.Header.Set("X-Upgrade-Expires", job.expiry.UTC().Format(time.RFC3339Nano))
	}
	res, e := c.client.Do(req)
	if e != nil {
		return errors.New("升级服务暂不可用")
	}
	defer res.Body.Close()
	dec := json.NewDecoder(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode >= 300 {
		var m struct{ Msg string }
		if dec.Decode(&m) == nil && m.Msg != "" {
			return errors.New(m.Msg)
		}
		return errors.New("代理不支持此操作")
	}
	if out != nil {
		return dec.Decode(out)
	}
	return nil
}

// 旧缓存仍供历史任务核对。显式签名授权的版本重编号仍须在页面单独确认。
func pendingReleases(items []CatalogItem, t Target) []CatalogItem {
	return slices.DeleteFunc(items, func(item CatalogItem) bool {
		return semver.IsValid(t.Version) && semver.IsValid(item.Version) &&
			semver.Compare(item.Version, t.Version) < 0 && !item.CanInstall(t.Version)
	})
}

func (c *Center) Status(ctx context.Context, t Target) (Status, string) {
	var s Status
	if c.socket == "" {
		return s, "unconfigured"
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if c.agent(ctx, "/status", nil, 0, nil, &s) != nil {
		return s, "unavailable"
	}
	if s.AgentVersion != AgentVersion {
		return s, "legacy"
	}
	s.Releases = pendingReleases(s.Releases, t)
	for i, r := range s.Releases {
		s.Releases[i].BlockedReason = r.Block(t, false)
	}
	if s.Verified && (t.Mode != s.Mode || t.OS != s.OS || t.Architecture != s.Architecture) {
		return s, "unsupported"
	}
	return s, "ready"
}
func (c *Center) remember(t *Task) {
	if t == nil || t.ID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.state
	if len(next.History) > 0 && next.History[0].ID == t.ID && next.History[0].UpdatedAt.Equal(t.UpdatedAt) {
		return
	}
	next.History = []Task{*t}
	for _, old := range c.state.History {
		if old.ID != t.ID && len(next.History) < 10 {
			next.History = append(next.History, old)
		}
	}
	if !active(t.Phase) && t.ComponentPlanID == "" && !next.Policy.DisableResultNotice {
		next.notify(t.Version + " · " + t.Message)
	}
	_ = c.save(next)
}
func (c *Center) Environment(ctx context.Context) Environment {
	t := c.target(ctx)
	status, state := c.Status(ctx, t)
	c.remember(status.Task)
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	p := s.Policy
	e := Environment{Target: t, AgentState: state, AgentVersion: status.AgentVersion, Policy: p, LastCheckedAt: s.Checked, LastFullCheck: s.FullCheck, CheckError: s.Failure, Notifications: s.Notifications, History: s.History, Downloads: slices.Clone(c.downloads), Capabilities: map[string]bool{}, BlockedReasons: map[string][]string{}, Updates: []Update{}}
	// 离线时管理端会回退到最近任务缓存，避免重新展示超出保留数的历史详情。
	if p.Storage != nil && p.Storage.HistoryKeep > 0 && len(e.History) > p.Storage.HistoryKeep {
		e.History = e.History[:p.Storage.HistoryKeep]
	}
	can := func(key string, ok bool, why string) {
		e.Capabilities[key] = ok
		if !ok {
			e.BlockedReasons[key] = []string{why}
		}
	}
	valid := t.Artifact() != "" && (t.Architecture == "amd64" || t.Architecture == "arm64") && (t.OS == "linux" || t.Mode == "native" && (t.OS == "windows" || t.OS == "darwin"))
	can("configure_agent", valid && (t.Mode == "native" || status.Verified || os.Getenv("VISIONNEXUS_UPGRADER_HOST") == "linux"), "该平台暂不支持代理")
	can("upload", valid && state == "ready", "请核对应用平台、升级服务版本及连接")
	reason := "请先完成部署登记和平台验收"
	install := valid && state == "ready" && status.Verified
	if status.Task != nil && (active(status.Task.Phase) || status.Task.Phase == "manual_recovery" || status.Task.Phase == "rollback_failed") {
		install = false
		reason = "存在未结束或需人工恢复的任务"
	}
	if t.Schema == "" || t.Schema != t.RequiredSchema {
		install = false
		reason = "当前数据库结构未确认"
	}
	can("storage", state == "ready" && status.Verified && status.Storage, "需连接支持存储清理的已登记代理")
	can("backup_retention", state == "ready" && status.Verified && status.BackupRetention, "需连接支持备份清理的宿主机升级代理")
	can("install", install, reason)
	can("schedule", install, reason)
	now := time.Now()
	start, end := p.Window(now)
	if p.AutoInstall {
		current := start
		e.NextWindow = &current
	}
	if !start.After(now) {
		start, _ = p.Window(end)
	}
	if start.After(now) {
		e.NextPlanWindow = &start
	}
	src, err := sourceFor(p, c.key)
	if c.fault != nil {
		err = c.fault
		e.CheckError = err.Error()
	}
	e.CredentialConfigured = os.Getenv("VISIONNEXUS_UPDATE_TOKEN") != "" && os.Getenv("VISIONNEXUS_UPDATE_PRIVATE") != ""
	if err != nil {
		can("check", false, err.Error())
		can("local_download", false, err.Error())
		return e
	}
	can("check", true, "")
	local := false
	if s.Checked != nil {
		idx, _, err := src.verify(s.Cache, s.Marks[src.domain()])
		if err != nil {
			e.CheckError = err.Error()
		} else {
			e.Updates = idx.Match(t)
			for _, u := range e.Updates {
				if u.Purpose == "manual" && u.BlockedReason == "" {
					local = true
				}
			}
		}
	}
	can("local_download", local, "没有匹配的手动产物")
	return e
}

// Authorize 仅依据当前保存的策略和已验签的本地缓存授权。探测不触发网络检查。
func (c *Center) Authorize(p *Probe) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.state
	p.PolicyVersion = s.Policy.Version
	policy := s.Policy
	policy.Root = ""
	policy.DisableBadge, policy.DisableLoginNotice, policy.DisableResultNotice = false, false, false
	p.ComponentPolicy = &policy
	if src, e := sourceFor(s.Policy, c.key); e == nil && s.Failure == "" && c.fault == nil {
		if idx, _, err := src.verify(s.Cache, s.Marks[src.domain()]); err == nil {
			p.PlatformIndexSHA = Digest(s.Cache.Raw)
			p.PlatformSequence = idx.Sequence
			for _, u := range idx.Match(p.Target) {
				if u.Purpose == "agent" && u.BlockedReason == "" {
					p.PlatformArchives = append(p.PlatformArchives, u.SHA256)
				}
			}
		}
	}
	p.BackupKeep = s.Policy.BackupKeep
	p.Storage = s.Policy.Storage
	p.PolicyHash = hashValue(s.Policy.installPolicy())
	p.AutoInstall, p.AuthorizedArchive = false, ""
	if !s.Policy.AutoInstall || s.Failure != "" || c.fault != nil {
		return
	}
	src, err := sourceFor(s.Policy, c.key)
	if err != nil {
		return
	}
	idx, _, err := src.verify(s.Cache, s.Marks[src.domain()])
	if err != nil {
		return
	}
	for _, u := range idx.Match(p.Target) {
		if u.Purpose == "agent" && u.BlockedReason == "" {
			p.AutoInstall, p.AuthorizedArchive = true, u.SHA256
			return
		}
	}
}

func (c *Center) SetPolicy(ctx context.Context, p Policy, actor string) error {
	if p.Source != "private" {
		p.Root = ""
	}
	if err := p.Validate(); err != nil {
		return err
	}
	previous := c.Policy()
	pausing := previous.AutoInstall && !p.AutoInstall && previous.Source == p.Source && previous.Root == p.Root && previous.Channel == p.Channel
	if p.Source != "offline" && !pausing {
		if _, err := sourceFor(p, c.key); err != nil {
			return err
		}
	}
	if p.AutoDownload && !pausing {
		e := c.Environment(ctx)
		if !e.Capabilities["upload"] || p.AutoInstall && !e.Capabilities["schedule"] {
			return errors.New("请先确认升级代理接收或调度能力")
		}
	}
	return c.persistPolicy(p, actor)
}

// 存储设置不依赖更新源或代理在线，和更新计划共用版本核对与审计。
func (c *Center) persistPolicy(p Policy, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.state.Policy
	if p.Version != old.Version {
		return errors.New("策略已变化，请刷新后重试")
	}
	// 兼容只认识 backup_keep 的旧管理端，避免编辑检查计划时丢失其余保留数。
	if p.Storage == nil && old.Storage != nil {
		storage := *old.Storage
		storage.BackupKeep = p.BackupKeep
		p.Storage = &storage
	}
	if p.Storage != nil {
		p.BackupKeep = p.Storage.BackupKeep
	}
	p.Version++
	p.UpdatedAt = time.Now().UTC()
	p.Actor = actor
	next := c.state
	next.Policy = p
	next.PolicyHistory = append(slices.Clone(next.PolicyHistory), p)
	sourceChanged := old.Source != p.Source || old.Channel != p.Channel || old.Root != p.Root
	if sourceChanged || p.schedule() != old.schedule() || p.CheckTime != old.CheckTime || p.Zone != old.Zone || p.CheckWeekday != old.CheckWeekday || p.IntervalMinutes != old.IntervalMinutes {
		next.Attempts = ""
		next.LastAuto = time.Time{}
	}
	if sourceChanged {
		next.Discovered = ""
		next.Cache = signedIndex{}
		next.Checked = nil
		next.FullCheck = nil
		next.Failure = ""
	}
	if err := c.save(next); err != nil {
		return err
	}
	c.cancel()
	c.generation, c.cancel = context.WithCancel(context.Background())
	return nil
}
func (c *Center) Check(ctx context.Context, test *Policy) error {
	if !c.checking.TryLock() {
		return errors.New("正在检查更新")
	}
	defer c.checking.Unlock()
	return c.check(ctx, test, nil, nil)
}

// 调用方持有 checking。自动触发时再次核对发起检查的策略。
func (c *Center) check(ctx context.Context, test, expected *Policy, ids []string) (result error) {
	c.mu.Lock()
	p := c.state.Policy
	gen := c.generation
	fault := c.fault
	c.mu.Unlock()
	if expected != nil && p.Version != expected.Version {
		return errors.New("更新策略已变化")
	}
	if fault != nil {
		return fault
	}
	if test != nil {
		p = *test
	}
	src, err := sourceFor(p, c.key)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(gen, cancel)
	defer stop()
	if test == nil && c.socket != "" && (len(ids) != 1 || ids[0] != "platform") {
		done := make(chan error, 1)
		go func() { done <- c.refreshComponents(ctx, p, ids) }()
		defer func() {
			if err := <-done; err != nil && result == nil && expected == nil {
				result = err
			}
		}()
	}
	cache, err := src.check(ctx)
	t := c.target(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if gen.Err() != nil {
		return errors.New("更新策略已变化")
	}
	next := c.state
	if test == nil && len(ids) == 0 {
		now := time.Now().UTC()
		next.FullCheck = &now
	}
	var idx Index
	var mark watermark
	if err == nil {
		idx, mark, err = src.verify(cache, next.Marks[src.domain()])
	}
	if err != nil {
		if test == nil {
			next.Failure = err.Error()
			next.notify("检查失败，" + err.Error())
			if e := c.save(next); e != nil {
				return e
			}
		}
		return err
	}
	next.Marks = maps.Clone(next.Marks)
	next.Marks[src.domain()] = mark
	if test == nil {
		now := time.Now().UTC()
		next.Checked = &now
		next.Cache = cache
		next.Failure = ""
		version := idx.availableVersion(t)
		if version != "" && version != next.Discovered && p.Notify {
			next.notify("发现新版本 " + version)
			next.Discovered = version
		}
	}
	return c.save(next)
}
