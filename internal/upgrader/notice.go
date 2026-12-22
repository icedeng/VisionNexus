package upgrader

import (
	"context"
	"errors"
	"maps"
	"time"
)

type Notice struct {
	Version  string `json:"version,omitempty"`
	Channel  string `json:"channel,omitempty"`
	Checking bool   `json:"checking"`
	Show     bool   `json:"show"`
}

type NoticeAction struct {
	Action  string `json:"action" enums:"claim,ignore"`
	Version string `json:"version,omitempty"`
}

type reminder struct {
	Day     string
	Ignored bool
}

// Match 已按可用性和版本降序排列。允许需要人工维护的匹配手动包。
func (idx Index) availableVersion(t Target) string {
	for _, u := range idx.Match(t) {
		if u.BlockedReason == "" {
			return u.Version
		}
	}
	return ""
}

// Notice 仅读取本地签名缓存。登录提醒按管理员和版本原子领取，多端并发只显示一次。
func (c *Center) Notice(ctx context.Context, actor string, action *NoticeAction) (Notice, error) {
	if action != nil && action.Action != "claim" && action.Action != "ignore" {
		return Notice{}, errors.New("不支持的提醒操作")
	}
	c.mu.Lock()
	s := c.state
	checking := c.autoRunning || c.loginPending
	c.mu.Unlock()
	if s.Policy.Source == "offline" || !s.Policy.Notify || c.fault != nil {
		return Notice{}, nil
	}
	n := Notice{Checking: checking}
	if s.Checked == nil {
		return n, nil
	}
	src, err := sourceFor(s.Policy, c.key)
	if err != nil {
		return n, nil
	}
	idx, _, err := src.verify(s.Cache, s.Marks[src.domain()])
	if err != nil {
		return n, nil
	}
	version := idx.availableVersion(c.target(ctx))
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.state
	if next.Policy.Version != s.Policy.Version || next.Checked != s.Checked || next.Marks[src.domain()] != s.Marks[src.domain()] {
		return Notice{Checking: true}, nil
	}
	if version == "" {
		return n, nil
	}
	n.Version, n.Channel = version, s.Policy.Channel
	if action == nil {
		return n, nil
	}
	key := Digest([]byte(actor)) + "/" + version
	r := next.Reminders[key]
	if action.Action == "ignore" {
		if action.Version != version {
			return n, errors.New("可用版本已变化，请刷新状态")
		}
		r.Ignored = true
	} else {
		loc, err := time.LoadLocation(s.Policy.Zone)
		if err != nil || checking || r.Ignored {
			return n, nil
		}
		day := time.Now().In(loc).Format(time.DateOnly)
		if r.Day == day {
			return n, nil
		}
		r.Day, n.Show = day, true
	}
	next.Reminders = maps.Clone(next.Reminders)
	if next.Reminders == nil {
		next.Reminders = make(map[string]reminder)
	}
	next.Reminders[key] = r
	if err := c.save(next); err != nil {
		return Notice{}, err
	}
	return n, nil
}
