package upgrader

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCenterSignedIndexAndPolicy(t *testing.T) {
	dir := t.TempDir()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VISIONNEXUS_UPDATE_KEY", "")
	t.Setenv("VISIONNEXUS_UPDATE_OFFICIAL", "")
	if err := os.WriteFile(filepath.Join(dir, "release-public.pem"), pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	target := Target{Version: "v1.0.0", Mode: "standalone", OS: "linux", Architecture: "arm64", Schema: "0.0.41", RequiredSchema: "0.0.41"}
	c := NewCenter(dir, "", func(context.Context) Target { return target })
	ctx := t.Context()
	c.tick(ctx, time.Now())
	env := c.Environment(ctx)
	if env.Policy.Source != "offline" || env.AgentState != "unconfigured" || env.Capabilities["check"] || env.Capabilities["upload"] || c.Check(ctx, nil) == nil || c.state.Attempts != "" {
		t.Fatal("离线状态下允许检查或调度")
	}
	p := DefaultPolicy()
	p.Source = "official"
	p.Version = 1
	p.AutoInstall = true
	p.AutoDownload = true
	p.AutoCheck = true
	p.Actor = "admin"
	src, err := sourceFor(p, c.key)
	if err != nil || src.root != "https://ux-assets.oss-cn-chengdu.aliyuncs.com/VisionNexus" {
		t.Fatal(err, src.root)
	}
	now := time.Now().UTC()
	a := Artifact{ID: "arm.visionnexus-release.tar.gz", Path: "releases/v1.1.0/docker-arm64/arm.visionnexus-release.tar.gz", Purpose: "agent", OS: "linux", Architecture: "arm64", ArtifactType: "service", Version: "v1.1.0", Size: 301, SHA256: Digest([]byte("archive")), FromVersions: []string{target.Version}, SchemaTo: target.Schema, Grade: "normal", PublishedAt: now}
	idx := Index{Product: "visionnexus", Channel: "stable", Sequence: 7, PublishedAt: now, ExpiresAt: now.Add(time.Hour), Releases: []Artifact{a}}
	signed := func(s source, i Index) signedIndex {
		b, err := json.MarshalIndent(i, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return signedIndex{Raw: b, Signature: ed25519.Sign(key, b), Root: s.root}
	}
	cache := signed(src, idx)
	_, mark, err := src.verify(cache, watermark{})
	if err != nil {
		t.Fatal(err)
	}
	altered := cache
	altered.Raw = append(altered.Raw, ' ')
	if _, _, err := src.verify(altered, mark); err == nil {
		t.Fatal("未校验原文签名")
	}
	mirror := src
	mirror.root = githubRoot
	if src.domain() != mirror.domain() {
		t.Fatal("切源后未复用信任域")
	}
	for _, modify := range []func(*Index){
		func(i *Index) { i.Sequence-- }, func(i *Index) { i.ExpiresAt = now.Add(2 * time.Hour) },
		func(i *Index) { i.Sequence++; i.ExpiresAt = now.Add(-time.Minute) },
		func(i *Index) { i.Sequence++; i.Releases[0].Path = "releases/v1.1.0/../" + a.ID },
	} {
		bad := idx
		bad.Releases = []Artifact{a}
		modify(&bad)
		if _, _, e := mirror.verify(signed(mirror, bad), mark); e == nil {
			t.Fatal("接受了非法或回退的镜像索引")
		}
	}
	c.state.Policy = p
	c.state.Cache = cache
	c.state.Checked = &now
	c.state.Marks[src.domain()] = mark
	if err := c.save(c.state); err != nil {
		t.Fatal(err)
	}
	c = NewCenter(dir, "", func(context.Context) Target { return target })
	claim := &NoticeAction{Action: "claim"}
	notice := func(action *NoticeAction, version string, show bool) {
		t.Helper()
		n, err := c.Notice(ctx, "admin", action)
		if err != nil || n.Version != version || n.Show != show {
			t.Fatalf("提醒异常 %+v %v", n, err)
		}
	}
	notice(nil, a.Version, false)
	notice(claim, a.Version, true)
	c = NewCenter(dir, "", func(context.Context) Target { return target })
	notice(claim, a.Version, false)
	notice(&NoticeAction{Action: "ignore", Version: a.Version}, a.Version, false)
	for k, r := range c.state.Reminders {
		r.Day = "2000-01-01"
		c.state.Reminders[k] = r
	}
	notice(claim, a.Version, false)
	target.Architecture = "amd64"
	notice(claim, "", false)
	target.Architecture = "arm64"
	c.state.Policy.Notify = false
	notice(nil, "", false)
	c.state.Policy.Notify = true
	newer := idx
	newer.Sequence++
	newer.Releases = []Artifact{a}
	newer.Releases[0].Version = "v1.2.0"
	newer.Releases[0].Path = "releases/v1.2.0/docker-arm64/" + a.ID
	c.state.Cache = signed(src, newer)
	notice(claim, "v1.2.0", true)
	newer.ExpiresAt = now.Add(-time.Minute)
	c.state.Cache = signed(src, newer)
	notice(nil, "", false)
	c.state.Cache = cache
	probe := Probe{Target: target}
	c.Authorize(&probe)
	if !probe.AutoInstall || probe.AuthorizedArchive != a.SHA256 || probe.PolicyHash != hashValue(p) {
		t.Fatal("签名缓存授权丢失")
	}
	probe.Architecture = "amd64"
	c.Authorize(&probe)
	if probe.AutoInstall {
		t.Fatal("错误架构可被自动安装")
	}
	probe.Target = target
	previous := c.generation
	p.AutoInstall = false
	if err := c.SetPolicy(ctx, p, "admin"); err != nil {
		t.Fatal(err)
	}
	c.Authorize(&probe)
	if probe.AutoInstall || previous.Err() == nil || probe.PolicyHash == hashValue(p) {
		t.Fatal("暂停策略未撤销既有授权")
	}
}

func TestCenterPlanNoticeAndPolicyCompatibility(t *testing.T) {
	c := NewCenter(t.TempDir(), "", func(context.Context) Target { return Target{} })
	p := DefaultPolicy()
	p.DisableBadge, p.DisableLoginNotice, p.DisableResultNotice = true, true, true
	if hashValue(p.installPolicy()) != hashValue(DefaultPolicy()) {
		t.Fatal("提醒设置改变了旧代理使用的安装策略摘要")
	}
	c.state.Policy = p
	plan := ComponentPlan{ID: newID(), Phase: "succeeded", UpdatedAt: time.Now().UTC(), Steps: []ComponentStep{{Name: "宿主机升级代理"}}, Message: "已验证"}
	c.rememberPlans([]ComponentPlan{plan})
	c.state.Policy.DisableResultNotice = false
	c.rememberPlans([]ComponentPlan{plan})
	if len(c.state.Notifications) != 0 {
		t.Fatal("关闭结果通知期间的记录被重复推送")
	}
	plan.ID, plan.UpdatedAt = newID(), plan.UpdatedAt.Add(time.Second)
	c.rememberPlans([]ComponentPlan{plan})
	c.rememberPlans([]ComponentPlan{plan})
	if len(c.state.Notifications) != 1 {
		t.Fatal("同一计划只应通知一次")
	}
}
