package upgrader

import (
	"context"
	"time"
)

func (p Policy) schedule() string {
	if p.CheckSchedule != "" {
		return p.CheckSchedule
	}
	if p.AutoCheck {
		return "daily"
	}
	return "none"
}

// 检查触发器仅在应用中执行。向既有代理发送原有安装字段，策略版本仍绑定每次变更。
func (p Policy) installPolicy() Policy {
	p.CheckSchedule, p.CheckWeekday, p.IntervalMinutes = "", 0, 0
	p.CheckOnLogin, p.CheckOnStartup = false, false
	p.DisableBadge, p.DisableLoginNotice, p.DisableResultNotice = false, false, false
	p.Storage = nil
	p.BackupKeep = 0 // 保留数由升级成功后的应用探测提供，不改变旧代理的安装授权摘要。
	return p
}

// 登录只投递信号。刷新页面、恢复会话和登录失败都不会请求更新源。
func (c *Center) OnLogin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.state.Policy
	if c.loginPending || c.autoRunning || p.Source == "offline" || !p.AutoCheck || !p.CheckOnLogin {
		return
	}
	select {
	case c.login <- p.Version:
		c.loginPending = true
	default:
	}
}

func (c *Center) Run(ctx context.Context) {
	defer func() { c.mu.Lock(); c.cancel(); c.mu.Unlock() }()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	c.automatic(ctx, time.Now(), "startup", c.Policy().Version)
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			c.tick(ctx, now)
		case version := <-c.login:
			c.automatic(ctx, time.Now(), "login", version)
			c.mu.Lock()
			c.loginPending = false
			c.mu.Unlock()
		}
	}
}
func (c *Center) tick(ctx context.Context, now time.Time) {
	p := c.Policy()
	if p.Notify && c.socket != "" {
		s, _ := c.Status(ctx, c.target(ctx))
		c.remember(s.Task)
	}
	c.automatic(ctx, now, "timer", p.Version)
	if c.socket != "" && p.Source != "offline" {
		var due []string
		if c.componentRPC(ctx, "/components/due", "", "", nil, &due) == nil && len(due) > 0 {
			_ = c.CheckComponents(ctx, due)
		}
	}
}

// 发起前记录尝试时间，失败也按原周期等待。登录和启动可合并同一时刻到期的定时检查。
func (s *centerState) reserveCheck(now time.Time, trigger string) bool {
	p := s.Policy
	if !p.AutoCheck || p.Source == "offline" {
		return false
	}
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		return false
	}
	local := now.In(loc)
	day := local.Format(time.DateOnly)
	due := false
	switch p.schedule() {
	case "daily", "weekly":
		weekday := (int(local.Weekday())+6)%7 + 1
		due = (p.schedule() == "daily" || p.CheckWeekday == weekday) && local.Format("15:04") >= p.CheckTime && s.Attempts != day
	case "interval":
		base := s.LastAuto
		if base.IsZero() {
			base = p.UpdatedAt
		}
		due = !now.Before(base.Add(time.Duration(p.IntervalMinutes) * time.Minute))
	}
	event := trigger == "login" && p.CheckOnLogin || trigger == "startup" && p.CheckOnStartup
	if !due && !event {
		return false
	}
	if !s.LastAuto.IsZero() && !now.Before(s.LastAuto) && now.Sub(s.LastAuto) < 5*time.Minute {
		return false
	}
	if due {
		s.Attempts = day
	}
	s.LastAuto = now.UTC()
	return true
}

func (c *Center) automatic(ctx context.Context, now time.Time, trigger string, version int64) {
	if ctx.Err() != nil || !c.checking.TryLock() {
		return
	}
	defer c.checking.Unlock()
	c.mu.Lock()
	next := c.state
	p := next.Policy
	if version != p.Version || !next.reserveCheck(now, trigger) || c.save(next) != nil {
		c.mu.Unlock()
		return
	}
	c.autoRunning = true
	c.mu.Unlock()
	err := c.check(ctx, nil, &p, nil)
	if p.Version == c.Policy().Version {
		c.autoComponents(ctx, p)
	}
	c.mu.Lock()
	c.autoRunning = false
	c.mu.Unlock()
	if err != nil || !p.AutoDownload {
		return
	}
	env := c.Environment(ctx)
	if env.Policy.Version != version {
		return
	}
	for _, u := range env.Updates {
		if u.Purpose != "agent" || u.BlockedReason != "" {
			continue
		}
		if _, err := c.start(ctx, DownloadInput{u.ID, "agent"}, &p); err != nil {
			c.mu.Lock()
			next := c.state
			if next.Policy.Version == version {
				next.notify("自动下载跳过，" + err.Error())
				_ = c.save(next)
			}
			c.mu.Unlock()
		}
		return
	}
}
