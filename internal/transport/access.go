package transport

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"gorm.io/gorm"
)

// 每份档案只允许一个申请。审批绑定申请、终端标识和首次连接来源，不能转给另一次接入。
type Registration struct {
	SIM         string `gorm:"column:sim;primaryKey;size:20" json:"sim"`
	RequestID   string `gorm:"size:32" json:"request_id"`
	Serial      string `gorm:"size:30" json:"serial"`
	Peer        string `gorm:"size:45" json:"peer"`
	State       string `gorm:"size:16" json:"state"`
	RequestedAt int64  `json:"requested_at"`
	ExpiresAt   int64  `json:"expires_at"`
}

func (Registration) TableName() string { return "jt_registration_requests" }

const approvalWindow = 10 * time.Minute

func (r Registration) expired(now int64) bool { return r.ExpiresAt != 0 && now >= r.ExpiresAt }

// 仅记录接入元数据，不保存报文、鉴权码、摘要、车牌或位置。
type AccessEvent struct {
	ID      int64  `gorm:"primaryKey" json:"id"`
	At      int64  `json:"at"`
	SIM     string `gorm:"column:sim;size:20;index" json:"sim"`
	Serial  string `gorm:"size:30" json:"serial"`
	Peer    string `gorm:"size:45" json:"peer"`
	Stage   string `gorm:"size:16" json:"stage"`
	Result  string `gorm:"size:16" json:"result"`
	Reason  string `gorm:"size:160" json:"reason"`
	Unknown bool   `gorm:"column:unlisted;index" json:"unknown"`
	Actor   string `json:"actor"`
}

func (AccessEvent) TableName() string { return "jt_access_events" }

func (e AccessEvent) save(db *gorm.DB) error {
	e.At = time.Now().Unix()
	if err := db.Create(&e).Error; err != nil {
		return err
	}
	// 公开监听时限制数据库增长，按主键分批裁剪，不受日志保留影响的审批单单独存储。
	if e.ID%100 == 0 {
		var before []int64
		if err := db.Model(&AccessEvent{}).Order("id DESC").Offset(10000).Limit(1).Pluck("id", &before).Error; err != nil {
			return err
		}
		if len(before) > 0 {
			return db.Where("id <= ?", before[0]).Delete(&AccessEvent{}).Error
		}
	}
	return nil
}

func (s *Service) logAccess(e AccessEvent) {
	// 仅对同一来源重复的未建档、无法识别或等待审批的报文限频。审批和已建档鉴权结果逐次记录。
	noisy := e.Unknown || e.SIM == "" || e.Result == "pending"
	if noisy {
		s.logMu.Lock()
		defer s.logMu.Unlock()
		if last, ok := s.recent[e]; ok && time.Since(last) < 30*time.Second {
			return
		}
	}
	if err := e.save(s.db.WithContext(s.ctx)); err != nil {
		if s.ctx.Err() == nil {
			slog.Error("部标接入日志写入失败", "stage", e.Stage)
		}
		return
	}
	if noisy {
		if s.recent == nil || len(s.recent) >= 512 {
			s.recent = make(map[AccessEvent]time.Time)
		}
		s.recent[e] = time.Now()
	}
}

func (s *Service) AccessHistory(ctx context.Context, sim, filter string, page, size int) ([]AccessEvent, int64, error) {
	q := s.db.WithContext(ctx).Model(&AccessEvent{})
	if sim != "" {
		sim = normalize(sim)
		if !number.MatchString(sim) {
			return nil, 0, errors.New("请输入完整终端号码")
		}
		q = q.Where("sim = ?", sim)
	}
	switch filter {
	case "unknown":
		q = q.Where("unlisted = ?", true)
	case "failed":
		q = q.Where("result = ?", "failed")
	case "register", "auth", "review", "session":
		q = q.Where("stage = ?", filter)
	case "":
	default:
		return nil, 0, errors.New("无效的接入记录筛选条件")
	}
	if page < 1 || page > 100000 || size < 1 || size > 100 {
		return nil, 0, errors.New("无效的分页参数")
	}
	var total int64
	items := []AccessEvent{}
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, ErrDB
	}
	if err := q.Order("id DESC").Offset((page - 1) * size).Limit(size).Find(&items).Error; err != nil {
		return nil, 0, ErrDB
	}
	return items, total, nil
}

var ErrReviewChanged = errors.New("申请状态已变化或已过期，请刷新后重新核对")

func (s *Service) Review(ctx context.Context, sim, requestID, decision, actor string) error {
	if !number.MatchString(sim) || requestID == "" || actor == "" || (decision != "approve" && decision != "reject") {
		return errors.New("请指定有效的终端、申请和审批操作")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var req Registration
		hit := tx.Where("sim = ? AND request_id = ? AND state = ?", sim, requestID, "pending").Limit(1).Find(&req)
		if hit.Error != nil {
			return ErrDB
		}
		if hit.RowsAffected != 1 || req.expired(time.Now().Unix()) {
			return ErrReviewChanged
		}
		var row Terminal
		hit = tx.Where("sim = ?", sim).Limit(1).Find(&row)
		if hit.Error != nil {
			return ErrDB
		}
		if hit.RowsAffected != 1 || row.Serial != req.Serial || row.Digest != "" || s.sessions[sim] != nil {
			return ErrReviewChanged
		}
		event := AccessEvent{Stage: "review", SIM: sim, Serial: req.Serial, Peer: req.Peer, Actor: actor, Result: "failed", Reason: "管理员已拒绝申请"}
		req.State, req.ExpiresAt = "rejected", 0
		if decision == "approve" {
			req.State, req.ExpiresAt = "approved", time.Now().Add(approvalWindow).Unix()
			event.Result, event.Reason = "success", "审批通过，等待原来源在 10 分钟内重新注册"
		}
		res := tx.Model(&Registration{}).Where("sim = ? AND request_id = ? AND state = ?", sim, requestID, "pending").Updates(map[string]any{"state": req.State, "expires_at": req.ExpiresAt})
		if res.Error != nil {
			return ErrDB
		}
		if res.RowsAffected != 1 {
			return ErrReviewChanged
		}
		if event.save(tx) != nil {
			return ErrDB
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrReviewChanged) {
		return ErrDB
	}
	return err
}

// 终端无需保持 TCP 连接等待人工操作。首次报文不发码，审批后仅允许同一个来源重试一次。
func (s *Service) register(m message, peer string) []byte {
	reply := be.AppendUint16(nil, m.seq)
	serial, plate, err := m.registration()
	event := AccessEvent{Stage: "register", SIM: m.sim, Peer: peer, Result: "failed"}
	if serialNumber.MatchString(serial) {
		event.Serial = serial
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var row Terminal
	db := s.db.WithContext(s.ctx)
	hit := db.Where("sim = ?", m.sim).Limit(1).Find(&row)
	fail := func(reason string, code byte) []byte {
		event.Reason = reason
		s.logAccess(event)
		return append(reply, code)
	}
	if hit.Error != nil {
		return fail("读取终端档案失败", 4)
	}
	event.Unknown = hit.RowsAffected == 0
	switch {
	case err != nil || event.Serial == "":
		return fail("注册报文或终端 ID 格式错误", 4)
	case event.Unknown:
		return fail("终端未建档，未签发鉴权码", 4)
	case row.Serial != serial:
		return fail("终端 ID 与档案不一致", 4)
	case row.Digest != "" || s.sessions[m.sim] != nil:
		return fail("终端已注册，请使用原鉴权码", 3)
	}
	var req Registration
	hit = db.Where("sim = ?", m.sim).Limit(1).Find(&req)
	if hit.Error != nil {
		return fail("读取注册申请失败", 4)
	}
	now := time.Now()
	if hit.RowsAffected == 0 || req.expired(now.Unix()) {
		req = Registration{SIM: m.sim, RequestID: rand.Text(), Serial: serial, Peer: peer, State: "pending", RequestedAt: now.Unix(), ExpiresAt: now.Add(24 * time.Hour).Unix()}
		event.Result, event.Reason = "pending", "首次注册待审批，暂未签发鉴权码"
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Save(&req).Error; err != nil {
				return err
			}
			return event.save(tx)
		}); err != nil {
			slog.Error("部标注册申请保存失败")
		}
		return append(reply, 4)
	}
	switch {
	case req.State == "rejected":
		return fail("申请已拒绝，请联系管理员重置注册", 4)
	case req.Peer != peer || req.Serial != serial:
		return fail("来源 IP 或终端 ID 与申请不一致，请核实后重置注册", 4)
	case req.State != "approved":
		event.Result = "pending"
		return fail("等待管理员审批", 4)
	}
	var key [16]byte
	_, _ = rand.Read(key[:])
	auth := []byte(hex.EncodeToString(key[:]))
	event.Result, event.Reason = "success", "注册成功，已生成鉴权码，等待终端鉴权"
	err = db.Transaction(func(tx *gorm.DB) error {
		del := tx.Where("sim = ? AND request_id = ? AND state = ? AND expires_at > ?", m.sim, req.RequestID, "approved", time.Now().Unix()).Delete(&Registration{})
		if del.Error != nil || del.RowsAffected != 1 {
			return ErrReviewChanged
		}
		res := tx.Model(&Terminal{}).Where("sim = ? AND serial = ? AND digest = ?", m.sim, serial, "").Updates(map[string]any{"digest": digest(auth), "plate": plate, "last_seen": 0, "peer": ""})
		if res.Error != nil || res.RowsAffected != 1 {
			return ErrDB
		}
		return event.save(tx)
	})
	if err != nil {
		event.Result = "failed"
		return fail("注册授权失效或保存失败，请重新申请", 4)
	}
	return append(append(reply, 0), auth...)
}
