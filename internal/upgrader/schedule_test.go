package upgrader

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"
)

type scheduleTransport func(*http.Request) (*http.Response, error)

func (f scheduleTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAgentReadyCatchesUpMissedComponents(t *testing.T) {
	now := time.Now().UTC()
	last, full := now.Add(-time.Minute), now.Add(-time.Second)
	p := DefaultPolicy()
	p.Source, p.AutoCheck, p.CheckSchedule, p.CheckOnStartup = "official", true, "none", true
	p.Version, p.Notify = 5, false
	target := Target{Mode: "standalone", OS: "linux", Architecture: "arm64"}
	c := NewCenter(t.TempDir(), "test.sock", func(context.Context) Target { return target })
	c.state = centerState{Policy: p, LastAuto: last, FullCheck: &full}
	status := Status{AgentVersion: AgentVersion, Mode: target.Mode, OS: target.OS, Architecture: target.Architecture, Capabilities: []string{"components_v1"}}
	c.key = t.TempDir() + "/missing.pem" // 本地模拟验签配置缺失，禁止请求真实更新源。
	var lists, attempts, submissions int
	c.client.Transport = scheduleTransport(func(r *http.Request) (*http.Response, error) {
		code := 200
		var response any
		switch r.URL.Path {
		case "/status":
			response = status
		case "/components/due":
			response = []string{}
		case "/components":
			lists++
			response = Components{Items: []Component{
				{InstanceID: "upgrader", Component: "upgrader"},
				{InstanceID: "gw", Component: "gateway", CheckedAt: &full, PolicyVersion: p.Version},
				{InstanceID: "worker", Error: "更新源不可用"},
			}}
		case "/components/observe":
			var ids []string
			if err := json.NewDecoder(r.Body).Decode(&ids); err != nil || !slices.Equal(ids, []string{"upgrader"}) {
				t.Fatalf("补检范围错误 %v %v", ids, err)
			}
			attempts++
			if attempts == 1 {
				code = 409
			} else {
				response = Components{Items: []Component{{InstanceID: "upgrader", Component: "upgrader"}}}
			}
		case "/components/index":
			var v componentIndex
			if err := json.NewDecoder(r.Body).Decode(&v); err != nil || v.Kind != "upgrader" || v.PolicyVersion != p.Version || v.Error != errComponentConfig.Error() {
				t.Fatalf("补检未走现有的组件检查流程 %v %+v", err, v)
			}
			submissions++
			response = true
		default:
			t.Fatalf("意外调用 %s", r.URL.Path)
		}
		b, _ := json.Marshal(response)
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(b))}, nil
	})
	ctx := t.Context()
	c.tick(ctx, now)
	status.Available, status.Verified = true, true
	c.state.Policy.AutoCheck = false
	c.tick(ctx, now)
	c.state.Policy.AutoCheck, c.state.Policy.Source = true, "offline"
	c.tick(ctx, now)
	c.state.Policy = p
	if lists != 0 {
		t.Fatal("代理未就绪、仅手动或离线时不应补检")
	}
	c.tick(ctx, now)
	c.tick(ctx, now.Add(time.Minute))
	if attempts != 1 {
		t.Fatal("补检失败后未退避")
	}
	c.tick(ctx, now.Add(5*time.Minute))
	c.tick(ctx, now.Add(6*time.Minute))
	if attempts != 2 || lists != 2 || submissions != 1 || c.state.LastAuto != last || c.state.FullCheck != &full {
		t.Fatalf("补检次数或周期异常, lists=%d attempts=%d submissions=%d", lists, attempts, submissions)
	}
}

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
