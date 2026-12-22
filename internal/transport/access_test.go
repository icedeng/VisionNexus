package transport

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/gorm"
)

func TestRegistrationApproval(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	open := func() *Service {
		svc, e := New(db, conf.Transport{})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(svc.Close)
		return svc
	}
	s := open()
	ctx := t.Context()
	sim := "013000000012"
	peer := "192.0.2.8"
	m := message{0x100, 1, sim, make([]byte, 37)}
	copy(m.body[29:], "JT001")
	blocked := func(ip string) {
		t.Helper()
		if b := s.register(m, ip); len(b) != 3 || b[2] == 0 {
			t.Fatal("不应签发鉴权码")
		}
	}
	current := func() Terminal {
		t.Helper()
		rows, e := s.List(ctx)
		if e != nil || len(rows) != 1 {
			t.Fatal("读取档案失败", e)
		}
		return rows[0]
	}
	request := func(state string) string {
		t.Helper()
		r := current().Registration
		if r == nil || r.State != state {
			t.Fatalf("期望 %s，得到 %+v", state, r)
		}
		return r.RequestID
	}
	blocked(peer)
	rows, n, err := s.AccessHistory(ctx, "", "unknown", 1, 20)
	if err != nil || n != 1 || len(rows) != 1 || !rows[0].Unknown || rows[0].Serial != "JT001" || rows[0].Peer != peer {
		t.Fatal(rows, n, err)
	}
	if err = s.Save(ctx, sim, "测试", "JT001", 1, true, "admin"); err != nil {
		t.Fatal(err)
	}
	blocked(peer)
	key := request("pending")
	blocked(peer)
	blocked("192.0.2.9")
	if request("pending") != key {
		t.Fatal("重试覆盖了待审批申请")
	}
	if err = s.Review(ctx, sim, key, "reject", "operator"); err != nil {
		t.Fatal(err)
	}
	blocked(peer)
	request("rejected")
	if err = s.Remove(ctx, sim, true, "admin"); err != nil {
		t.Fatal(err)
	}
	blocked(peer)
	next := request("pending")
	if !errors.Is(s.Review(ctx, sim, key, "approve", "operator"), ErrReviewChanged) {
		t.Fatal("过期页面批准了其他申请")
	}
	if err = s.Review(ctx, sim, next, "approve", "operator"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Review(ctx, sim, next, "reject", "operator"), ErrReviewChanged) {
		t.Fatal("重复审批")
	}
	blocked("192.0.2.9")
	request("approved")
	if db.Model(&Registration{}).Where("sim = ?", sim).Update("expires_at", time.Now().Unix()-1).Error != nil {
		t.Fatal("无法模拟过期")
	}
	request("expired")
	blocked(peer)
	key = request("pending")
	if err = s.Save(ctx, sim, "新车", "JT002", 1, false, "admin"); err != nil {
		t.Fatal(err)
	}
	if current().Registration != nil || !errors.Is(s.Review(ctx, sim, key, "approve", "operator"), ErrReviewChanged) {
		t.Fatal("换机后保留旧审批")
	}
	copy(m.body[29:], "JT002")
	blocked(peer)
	key = request("pending")
	if err = s.Review(ctx, sim, key, "approve", "operator"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	request("approved")
	code := s.register(m, peer)
	if len(code) != 35 || code[2] != 0 || !current().Registered || current().Registration != nil {
		t.Fatal("审核后的重试未签发")
	}
	blocked(peer)
	v := &session{sim: sim, ip: peer}
	bad := "wrong-credential-no-log"
	if s.authenticate(v, message{0x102, 2, sim, []byte(bad)}) {
		t.Fatal("错误凭据通过")
	}
	s.Close()
	s = open()
	if !s.authenticate(v, message{0x102, 3, sim, code[3:]}) {
		t.Fatal("已注册设备重启后无法重连")
	}
	events, n, err := s.AccessHistory(ctx, sim, "", 1, 100)
	if err != nil || n != int64(len(events)) || n < 10 {
		t.Fatal(n, err)
	}
	data, _ := json.Marshal([]any{events, current()})
	for _, raw := range []string{bad, string(code[3:]), digest(code[3:])} {
		if strings.Contains(string(data), raw) {
			t.Fatal("泄漏凭据")
		}
	}
	if !strings.Contains(string(data), "鉴权码不匹配") || !strings.Contains(string(data), "operator") {
		t.Fatal("缺少失败原因或审批人")
	}
	if rows, total, e := s.AccessHistory(ctx, sim, "failed", 2, 1); e != nil || len(rows) != 1 || total < 2 || rows[0].Result != "failed" {
		t.Fatal(rows, total, e)
	}
}

func TestAccessEventRetention(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	s, err := New(db, conf.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e := AccessEvent{SIM: "013000000012", Peer: "192.0.2.1", Stage: "auth", Result: "failed", Unknown: true}
	s.logAccess(e)
	s.logAccess(e)
	e.Peer = "192.0.2.2"
	s.logAccess(e)
	if _, n, err := s.AccessHistory(t.Context(), "", "unknown", 1, 1); err != nil || n != 2 {
		t.Fatalf("未建档记录合并有误 %d %v", n, err)
	}
	// 使下一条记录恰好触发裁剪，保留最近一万条，包含新写入的事件。
	if err := db.CreateInBatches(make([]AccessEvent, 10097), 100).Error; err != nil {
		t.Fatal(err)
	}
	if err := (AccessEvent{Stage: "review", Reason: "latest"}).save(db); err != nil {
		t.Fatal(err)
	}
	rows, n, err := s.AccessHistory(t.Context(), "", "", 1, 1)
	if err != nil || n != 10000 || len(rows) != 1 || rows[0].Reason != "latest" {
		t.Fatalf("接入日志裁剪有误 %d %v", n, err)
	}
}

func TestExistingTerminalUpgrade(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	if err = db.AutoMigrate(&Terminal{}); err != nil {
		t.Fatal(err)
	}
	const sim = "013000000012"
	auth := []byte("existing-terminal")
	if err = db.Create(&Terminal{SIM: sim, Serial: "JT001", Digest: digest(auth)}).Error; err != nil {
		t.Fatal(err)
	}
	s, err := New(db, conf.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v := &session{sim: sim, ip: "192.0.2.1"}
	if !s.authenticate(v, message{0x102, 1, sim, auth}) {
		t.Fatal("升级后已有鉴权码失效")
	}
	rows, err := s.List(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Registration != nil || !rows[0].Online || !rows[0].Registered {
		t.Fatal("升级后的终端状态错误", err)
	}
	s.mu.Lock()
	s.endLocked(v)
	s.mu.Unlock()
	if err := s.Remove(t.Context(), sim, true, "admin"); err != nil || s.authenticate(v, message{0x102, 2, sim, auth}) {
		t.Fatal("重置后旧鉴权码仍然有效", err)
	}
}
