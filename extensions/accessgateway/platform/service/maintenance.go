package service

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/core"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/store"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"gorm.io/gorm"
)

type MaintenanceDecision struct {
	PlanID string `json:"plan_id"`
	SHA256 string `json:"sha256"`
	Action string `json:"action"`
}

type maintenanceOperation struct {
	Plan                                protocol.MaintenancePlan
	Action, Generation, Epoch, Previous string
	DeviceOnline, ChannelOnline         int64
}

func (s *Service) maintenanceKey() (ed25519.PrivateKey, error) {
	path := filepath.Join(s.config.CredentialDir, "maintenance-ed25519.pem")
	unavailable := core.Fail(409, "MAINTENANCE_KEY_REQUIRED", "请由运维配置独立的网关维护签名密钥")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 8192 {
		return nil, unavailable
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, unavailable
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, unavailable
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, unavailable
	}
	k, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, unavailable
	}
	return k, nil
}
func (s *Service) maintenanceCall(ctx context.Context, row store.Gateway, g *protocol.MaintenanceGrant) (*protocol.MaintenanceStatus, error) {
	invalid := core.Fail(409, "MAINTENANCE_UNAVAILABLE", "网关未协商维护能力、身份不匹配或控制连接已变化")
	snapshot := s.runtime.Snapshot(row.ID)
	if snapshot.ConnectionState != "connected" || !slices.Contains(snapshot.Capabilities, protocol.MaintenanceCapability) {
		return nil, invalid
	}
	out, e := s.runtime.Call(ctx, row.ID, "gateway.maintenance", protocol.MaintenanceQuery{OwnerVersion: s.config.BuildVersion, Grant: g})
	if e != nil {
		return nil, e
	}
	r, ok := out.(*protocol.MaintenanceStatus)
	if !ok || r == nil || !r.Connected || r.Generation != snapshot.Generation || r.Epoch != string(snapshot.Epoch) || r.GatewayID != row.StableID || r.OwnerID != s.config.PlatformID || r.OwnerVersion != s.config.BuildVersion || r.Revision != string(protocol.Number(row.ConfigRevision)) {
		return nil, invalid
	}
	p := r.State.Plan
	if p != nil && (!p.Valid() || p.GatewayID != r.GatewayID || p.OwnerID != r.OwnerID || p.Revision != r.Revision) {
		return nil, invalid
	}
	return r, nil
}
func (s *Service) MaintenanceRequests(ctx context.Context) ([]map[string]string, error) {
	rows, e := s.repo.All(ctx)
	if e != nil {
		return nil, e
	}
	items := []map[string]string{}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, row := range rows {
		r, err := s.maintenanceCall(ctx, row, nil)
		if err != nil || r.State.Plan == nil || r.State.Phase == "cancelled" || r.State.Phase == "restored" {
			continue
		}
		expires := ""
		if r.State.Grant != nil {
			expires = time.Unix(r.State.Grant.Expires, 0).UTC().Format(time.RFC3339)
		}
		p := r.State.Plan
		entry := map[string]string{"gateway_id": row.StableID, "revision": string(protocol.Number(row.Revision)), "plan_id": p.PlanID, "instance_id": p.InstanceID, "sha256": p.SHA256, "target_version": p.TargetVersion, "status": r.State.Phase, "expires_at": expires}
		if p.WindowEnd != 0 {
			entry["not_before"] = time.Unix(p.NotBefore, 0).UTC().Format(time.RFC3339)
			entry["window_end"] = time.Unix(p.WindowEnd, 0).UTC().Format(time.RFC3339)
		}
		items = append(items, entry)
	}
	return items, nil
}
func (s *Service) DecideMaintenance(ctx context.Context, m core.Mutation, id string, in MaintenanceDecision) (core.Result, error) {
	if result, e := s.replay(ctx, m, id, in); e != nil {
		return core.Result{}, e
	} else if result != nil {
		return *result, nil
	}
	if m.ExpectedRevision == nil || !slices.Contains([]string{"approve", "reject", "revoke"}, in.Action) || !protocol.ValidHash(in.SHA256) {
		return core.Result{}, core.Fail(400, "INVALID_ARGUMENT", "维护决策或版本无效")
	}
	if _, e := s.maintenanceKey(); e != nil {
		return core.Result{}, e
	}
	row, e := s.repo.Get(ctx, id)
	if e != nil {
		return core.Result{}, normalizeError(e)
	}
	r, e := s.maintenanceCall(ctx, row, nil)
	if e != nil {
		return core.Result{}, e
	}
	p := r.State.Plan
	if p == nil || p.PlanID != in.PlanID || p.SHA256 != in.SHA256 || r.Draining || r.State.Phase != "pending" && in.Action != "revoke" || in.Action == "revoke" && r.State.Phase != "approved" {
		return core.Result{}, core.Conflict("维护申请已变化，请刷新")
	}
	request := maintenanceOperation{Plan: *p, Action: in.Action, Generation: r.Generation, Epoch: r.Epoch, Previous: r.Version}
	return s.mutate(ctx, m, id, "maintenance", in, func(tx *gorm.DB, g *store.Gateway, op *store.Operation) (core.Result, error) {
		if g.AdminState != "enabled" || g.ConfigRevision != g.AppliedRevision || g.ConfigRevision != row.ConfigRevision {
			return core.Result{}, core.Conflict("网关必须已启用且配置完全生效")
		}
		if in.Action == "revoke" && g.PendingOperationID != nil {
			var prev store.Operation
			if err := tx.Where("id = ? AND gateway_id = ? AND type = ?", *g.PendingOperationID, g.ID, "maintenance").First(&prev).Error; err != nil {
				return core.Result{}, core.Conflict("已有其他维护任务")
			}
			var old maintenanceOperation
			if json.Unmarshal([]byte(prev.RequestSnapshot), &old) != nil || old.Plan != *p || old.Action != "approve" {
				return core.Result{}, core.Conflict("原审批记录不匹配")
			}
			prev.Status = "cancelled"
			prev.Step = "revoked"
			prev.Revision++
			if e := tx.Save(&prev).Error; e != nil {
				return core.Result{}, e
			}
			g.PendingOperationID = nil
		}
		if e := reserve(tx, g, op, pending{}, 900000); e != nil {
			return core.Result{}, e
		}
		if in.Action == "approve" && p.WindowEnd != 0 {
			end := time.Unix(p.WindowEnd, 0).UTC()
			if time.Until(end) < 3*time.Minute {
				return core.Result{}, core.Conflict("维护窗口已结束或剩余时间不足")
			}
			op.DeadlineAt = &end
		}
		op.RequestSnapshot = encode(request)
		op.Step = in.Action
		return core.Result{}, nil
	})
}

// idleGateway 逐页复核 B。只忽略信令 flow，所有媒体、传输和未清理资源均阻止切换。
func (s *Service) idleGateway(ctx context.Context, row store.Gateway) bool {
	active, e := s.repo.ActiveSessions(ctx, row.ID)
	if e != nil || len(active) > 0 {
		return false
	}
	var cursor *string
	for page := 0; page < 256; page++ {
		v, e := s.runtime.Call(ctx, row.ID, "resources.list", protocol.ResourcesList{ResourceType: "all", Cursor: cursor, Size: 200})
		if e != nil {
			return false
		}
		result, ok := v.(*protocol.ResourcesResult)
		if !ok || result == nil {
			return false
		}
		for _, item := range result.Items {
			if item.Ref.ResourceType != "flow" {
				return false
			}
		}
		if result.NextCursor == nil {
			return true
		}
		if *result.NextCursor == "" || cursor != nil && *result.NextCursor <= *cursor {
			return false
		}
		cursor = result.NextCursor
	}
	return false
}

func (s *Service) advanceMaintenance(ctx context.Context, row store.Gateway, op store.Operation) {
	var req maintenanceOperation
	if json.Unmarshal([]byte(op.RequestSnapshot), &req) != nil || !req.Plan.Valid() || op.DeadlineAt == nil || row.PendingOperationID == nil || *row.PendingOperationID != op.ID {
		return
	}
	r, e := s.maintenanceCall(ctx, row, nil)
	if e != nil {
		return
	}
	if r.State.Plan == nil || *r.State.Plan != req.Plan || r.State.Phase == "cancelled" || r.State.Phase == "rejected" || r.State.Phase == "restored" {
		if row.AdminState == "enabled" || r.State.Phase == "restored" && !r.Draining && r.State.Plan != nil && *r.State.Plan == req.Plan {
			_ = s.finish(ctx, row, op, pending{State: "enabled"}, true)
		}
		return
	}
	snapshot := s.runtime.Snapshot(row.ID)
	expired := time.Now().After(*op.DeadlineAt)
	original := r.Generation == req.Generation && r.Epoch == req.Epoch
	if snapshot.HealthState != "ready" || row.ConfigRevision != row.AppliedRevision {
		return
	}
	if req.Action != "approve" || expired || !original {
		if r.State.Phase == "pending" || r.State.Phase == "approved" {
			s.issueMaintenance(ctx, row, op, *r, "rejected")
			return
		}
	}
	// 连接刚恢复时 hello 可能已成功，仍要等本代次的新采样确认监听和排空结果。
	status := snapshot.Status
	fresh := status != nil && snapshot.StatusReceivedAt != nil && time.Since(*snapshot.StatusReceivedAt) < 15*time.Second &&
		snapshot.Generation == r.Generation && string(snapshot.Epoch) == r.Epoch && status.SIPUDPBound && status.SIPTCPBound &&
		status.MediaReady && string(status.ConfigRevision) == r.Revision
	drained := fresh && status.DrainState == "draining" && status.PortUsed == 0 && status.CleanupPending == 0 && snapshot.AlarmError == nil
	switch r.State.Phase {
	case "pending":
		if fresh && status.DrainState == "enabled" && snapshot.AlarmError == nil && row.AdminState == "enabled" && !r.Draining {
			s.issueMaintenance(ctx, row, op, *r, "approved")
		}
	case "draining":
		if !original || expired || !req.Plan.InWindow(time.Now()) || req.Action != "approve" || !r.Draining || s.host == nil {
			return
		}
		if row.AdminState == "enabled" {
			counts, err := s.host.GatewayCounts(ctx, row.ID, snapshot)
			if err != nil {
				return
			}
			req.DeviceOnline = counts.DeviceOnline
			req.ChannelOnline = counts.ChannelOnline
			_ = s.withOperation(ctx, row, op, true, func(tx *gorm.DB, current *store.Gateway, latest *store.Operation) error {
				if current.PendingOperationID == nil || *current.PendingOperationID != op.ID {
					return core.Conflict("维护任务已变化")
				}
				current.AdminState = "draining"
				current.Revision++
				if err := tx.Save(current).Error; err != nil {
					return err
				}
				latest.RequestSnapshot = encode(req)
				latest.Status = "running"
				latest.Step = "draining"
				latest.Revision++
				return tx.Save(latest).Error
			})
			return
		}
		if _, err := s.runtime.Call(ctx, row.ID, "gateway.drain", protocol.Drain{OperationID: actionID(op.ID, "drain"), DeadlineMS: 300000, Reason: "gateway_maintenance"}); err != nil {
			return
		}
		if drained && r.Idle && s.idleGateway(ctx, row) {
			s.issueMaintenance(ctx, row, op, *r, "ready")
		}
	case "switching":
		if drained && r.Generation != req.Generation && r.Draining && r.Idle && row.AdminState == "draining" && r.Version == req.Plan.TargetVersion && s.idleGateway(ctx, row) {
			s.issueMaintenance(ctx, row, op, *r, "verifying")
		}
	case "resume", "abort":
		if r.State.Phase == "resume" && (r.Generation == req.Generation || r.Version != req.Plan.TargetVersion) {
			return
		}
		if r.State.Phase == "abort" && r.Version != req.Previous {
			return
		}
		s.issueMaintenance(ctx, row, op, *r, "recovering")
	case "recovering":
		if r.Draining || s.host == nil || snapshot.AlarmError != nil || !fresh || status.DrainState != "enabled" {
			return
		}
		if row.AdminState != "enabled" {
			_ = s.withOperation(ctx, row, op, true, func(tx *gorm.DB, current *store.Gateway, latest *store.Operation) error {
				if current.PendingOperationID == nil || *current.PendingOperationID != op.ID {
					return core.Conflict("维护任务已变化")
				}
				current.AdminState = "enabled"
				current.Revision++
				return tx.Save(current).Error
			})
			return
		}
		counts, err := s.host.GatewayCounts(ctx, row.ID, snapshot)
		if err != nil || counts.DeviceOnline < req.DeviceOnline || counts.ChannelOnline < req.ChannelOnline {
			return
		}
		s.issueMaintenance(ctx, row, op, *r, "restored")
	}
}
func (s *Service) issueMaintenance(ctx context.Context, row store.Gateway, op store.Operation, r protocol.MaintenanceStatus, phase string) {
	key, err := s.maintenanceKey()
	if err != nil {
		return
	}
	expires := time.Now().Add(30 * time.Second).Unix()
	if phase == "approved" {
		expires = op.DeadlineAt.Unix()
	}
	if phase == "ready" {
		expires = min(expires, op.DeadlineAt.Unix())
	}
	g := protocol.MaintenanceGrant{Plan: *r.State.Plan, Generation: r.Generation, Epoch: r.Epoch, OwnerVersion: s.config.BuildVersion, Phase: phase, Expires: expires}
	g.Sign(key)
	if err = s.withOperation(ctx, row, op, true, func(tx *gorm.DB, current *store.Gateway, latest *store.Operation) error {
		if current.PendingOperationID == nil || *current.PendingOperationID != op.ID {
			return core.Conflict("维护任务已变化")
		}
		return nil
	}); err != nil {
		return
	}
	out, e := s.maintenanceCall(ctx, row, &g)
	if e != nil || out.State.Phase != phase {
		return
	}
	if phase == "restored" || phase == "rejected" {
		_ = s.finish(ctx, row, op, pending{State: "enabled"}, true)
		return
	}
	_ = s.progress(ctx, row, op, "running", phase, nil, nil, true)
}
