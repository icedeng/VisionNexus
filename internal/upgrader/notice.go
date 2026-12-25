package upgrader

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

type ComponentNotice struct {
	PolicyVersion    int64  `json:"policy_version"`
	Show             bool   `json:"show"`
	NeedsMaintenance bool   `json:"needs_maintenance"`
	InstanceID       string `json:"instance_id"`
	Name             string `json:"name"`
	Version          string `json:"version"`
}
type Notice struct {
	Components   []ComponentNotice `json:"components,omitempty"`
	Zone         string            `json:"zone,omitempty"`
	Version      string            `json:"version,omitempty"`
	Channel      string            `json:"channel,omitempty"`
	DisableBadge bool              `json:"disable_badge,omitempty"`
	Checking     bool              `json:"checking"`
	Show         bool              `json:"show"`
}

type NoticeAction struct {
	InstanceID string `json:"instance_id,omitempty"`
	Action     string `json:"action" enums:"claim,ignore"`
	Version    string `json:"version,omitempty"`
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
	n := Notice{DisableBadge: s.Policy.DisableBadge, Checking: checking, Channel: s.Policy.Channel, Zone: s.Policy.Zone}
	if c.socket != "" {
		var items []ComponentNotice
		wait, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		if c.componentRPC(wait, "/components/notices", actor, "", nil, &items) == nil {
			n.Components = items
		}
	}
	if s.Checked != nil {
		if src, e := sourceFor(s.Policy, c.key); e == nil {
			if idx, _, e := src.verify(s.Cache, s.Marks[src.domain()]); e == nil {
				n.Version = idx.availableVersion(c.target(ctx))
			}
		}
	}
	valid := n.Components[:0]
	for _, item := range n.Components {
		if item.PolicyVersion == s.Policy.Version {
			valid = append(valid, item)
		}
	}
	n.Components = valid
	if action == nil || action.Action == "claim" && s.Policy.DisableLoginNotice {
		return n, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.state
	if next.Policy.Version != s.Policy.Version || next.Checked != s.Checked {
		return Notice{Checking: true}, nil
	}
	loc, e := time.LoadLocation(s.Policy.Zone)
	if e != nil || checking && action.Action == "claim" {
		return n, nil
	}
	day := time.Now().In(loc).Format(time.DateOnly)
	next.Reminders = maps.Clone(next.Reminders)
	if next.Reminders == nil {
		next.Reminders = map[string]reminder{}
	}
	changed := false
	apply := func(id, version string) bool {
		if version == "" {
			return false
		}
		key := hashValue([]string{actor, id, s.Policy.Channel, version})
		r := next.Reminders[key]
		if action.Action == "ignore" {
			target := action.InstanceID
			if target == "" {
				target = "platform"
			}
			if id != target || action.Version != version {
				return false
			}
			r.Ignored = true
		} else {
			if r.Ignored || r.Day == day {
				return false
			}
			r.Day = day
		}
		next.Reminders[key] = r
		changed = true
		return !r.Ignored
	}
	n.Show = apply("platform", n.Version)
	for i, item := range n.Components {
		n.Components[i].Show = apply(item.InstanceID, item.Version)
	}
	if !changed && action.Action == "ignore" {
		return n, errors.New("可用版本已变化，请刷新状态")
	}
	if changed {
		if err := c.save(next); err != nil {
			return Notice{}, err
		}
	}
	return n, nil
}

// 只记录已结束的整组计划，平台子任务不再单独通知。重复刷新不重复写入。
func (c *Center) rememberPlans(plans []ComponentPlan) {
	if len(plans) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.state
	cursor := next.LastPlanNotice
	if next.Policy.UpdatedAt.After(cursor) {
		cursor = next.Policy.UpdatedAt
	}
	var completed []ComponentPlan
	for _, plan := range plans {
		if !plan.UpdatedAt.After(cursor) || !slices.Contains([]string{"succeeded", "failed", "rolled_back", "partial", "skipped", "recovery_required", "cancelled", "resolved"}, plan.Phase) {
			continue
		}
		completed = append(completed, plan)
	}
	if len(completed) == 0 {
		return
	}
	slices.SortFunc(completed, func(a, b ComponentPlan) int { return a.UpdatedAt.Compare(b.UpdatedAt) })
	for _, plan := range completed {
		next.LastPlanNotice = plan.UpdatedAt
		if next.Policy.DisableResultNotice {
			continue
		}
		var names []string
		for _, s := range plan.Steps {
			names = append(names, s.Name)
		}
		next.notify(strings.Join(names, "、") + " · " + plan.Message)
	}
	_ = c.save(next)
}
