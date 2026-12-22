package upgrader

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestScheduleTriggers(t *testing.T) {
	monday := time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC) // 上海周一 01:00
	p := DefaultPolicy()
	p.Source, p.AutoCheck = "official", true
	s := centerState{Policy: p}
	if s.reserveCheck(monday.Add(-time.Minute), "timer") || !s.reserveCheck(monday, "timer") || s.reserveCheck(monday.Add(time.Hour), "timer") {
		t.Fatal("旧策略应在当地时间每天一次")
	}
	p.CheckSchedule, p.CheckWeekday = "weekly", 1
	s = centerState{Policy: p}
	if p.Validate() != nil || !s.reserveCheck(monday, "timer") || s.reserveCheck(monday.AddDate(0, 0, 1), "timer") || !s.reserveCheck(monday.AddDate(0, 0, 7), "timer") {
		t.Fatal("每周检查日期不正确")
	}
	p.CheckSchedule, p.IntervalMinutes, p.UpdatedAt = "interval", 15, monday
	s = centerState{Policy: p}
	if p.Validate() != nil || s.reserveCheck(monday.Add(14*time.Minute), "timer") || !s.reserveCheck(monday.Add(15*time.Minute), "timer") {
		t.Fatal("间隔计划提前或未执行")
	}
	b, _ := json.Marshal(s)
	var restored centerState
	if json.Unmarshal(b, &restored) != nil || restored.reserveCheck(monday.Add(29*time.Minute), "startup") || !restored.reserveCheck(monday.Add(30*time.Minute), "timer") {
		t.Fatal("重启后丢失间隔")
	}
	p.CheckSchedule, p.CheckOnLogin, p.CheckOnStartup = "none", true, true
	s = centerState{Policy: p}
	if p.Validate() != nil || s.reserveCheck(monday, "timer") || !s.reserveCheck(monday, "login") || s.reserveCheck(monday.Add(time.Minute), "startup") || !s.reserveCheck(monday.Add(5*time.Minute), "startup") {
		t.Fatal("事件检查或重复触发合并失败")
	}
	if p.installPolicy().Validate() != nil || p.installPolicy().CheckOnLogin {
		t.Fatal("代理安装策略不兼容")
	}
	c := NewCenter(t.TempDir(), "", func(context.Context) Target { return Target{} })
	c.OnLogin()
	if len(c.login) != 0 {
		t.Fatal("离线登录不应投递检查")
	}
	c.state.Policy = p
	c.OnLogin()
	c.OnLogin()
	if len(c.login) != 1 {
		t.Fatal("登录信号未合并")
	}
	p.CheckOnLogin, p.CheckOnStartup, p.AutoCheck = false, false, false
	s = centerState{Policy: p}
	if p.Validate() != nil || s.reserveCheck(monday, "login") || s.reserveCheck(monday, "startup") || s.reserveCheck(monday, "timer") {
		t.Fatal("手动模式触发检查")
	}
}
func TestScheduleInvalidPolicy(t *testing.T) {
	p := DefaultPolicy()
	p.Source, p.AutoCheck = "official", true
	for _, tc := range []struct {
		mode string
		n    int
	}{{"weekly", 0}, {"weekly", 8}, {"interval", 14}, {"interval", 10081}, {"unknown", 0}, {"none", 0}} {
		p.CheckSchedule, p.IntervalMinutes, p.CheckWeekday = tc.mode, tc.n, tc.n
		if p.Validate() == nil {
			t.Errorf("接受了非法计划 %+v", tc)
		}
	}
	p = DefaultPolicy()
	p.CheckOnLogin = true
	if p.Validate() == nil {
		t.Fatal("纯离线不允许登录检查")
	}
}
