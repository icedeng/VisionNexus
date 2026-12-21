package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type scReleaseInput struct {
	Action         string        `json:"action"`
	BaseRevision   int           `json:"base_revision"`
	DraftRevision  int           `json:"draft_revision"`
	TargetRevision int           `json:"target_revision"`
	BaseGeneration int           `json:"base_generation"`
	Policy         sc.HostPolicy `json:"policy"`
}

func supportedRelease(action string) bool {
	switch action {
	case "publish", "disable", "rollback", "delete":
		return true
	default:
		return false
	}
}

func (b *sightCoreBridge) release(c *gin.Context) {
	var in scReleaseInput
	if e := c.ShouldBindJSON(&in); e != nil {
		scError(c, 400, "发布参数格式无效")
		return
	}
	if !supportedRelease(in.Action) {
		scError(c, 400, "不支持的发布动作")
		return
	}
	key := c.GetHeader("Idempotency-Key")
	if _, e := uuid.Parse(key); e != nil {
		scError(c, 400, "发布须提供 UUID Idempotency-Key")
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var old sc.Release
	e := b.store.DB.First(&old, "id = ?", key).Error
	raw, _ := json.Marshal(in)
	if e == nil {
		// 按当前有效字段比较，允许重试升级前已受理的同一请求。
		var prev scReleaseInput
		if old.ChannelID != c.Param("id") || json.Unmarshal([]byte(old.Request), &prev) != nil || prev != in {
			scError(c, 409, "幂等键已用于其他发布内容")
			return
		}
		c.JSON(202, old)
		return
	}
	if !errors.Is(e, gorm.ErrRecordNotFound) {
		scError(c, 503, "发布记录读取失败")
		return
	}
	var binding sc.Binding
	if e := b.store.DB.First(&binding, "channel_id = ? AND deleted_at IS NULL", c.Param("id")).Error; e != nil {
		scError(c, 404, "通道尚未绑定")
		return
	}
	_, e = b.uc.GB28181API.ipc.GetChannel(c.Request.Context(), binding.ChannelID)
	if e != nil {
		scError(c, 404, "通道不存在")
		return
	}
	policy, _ := json.Marshal(in.Policy)
	row := sc.Release{ID: key, ChannelID: binding.ChannelID, SourceID: binding.SourceID, Action: in.Action, Request: string(raw), Policy: string(policy), Actor: scActor(c), Status: "pending"}
	e = b.store.DB.Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", binding.ChannelID).Error; e != nil {
			return e
		}
		var active int64
		if e := tx.Model(&sc.Release{}).Where("channel_id = ? AND status IN ?", binding.ChannelID, []string{"pending", "waiting", "retrying"}).Count(&active).Error; e != nil {
			return e
		}
		if active > 0 {
			return errors.New("此通道已有未完成操作，请先处理原操作")
		}
		binding.Fence = true
		binding.Mode = "switching"
		binding.Revision++
		if e := tx.Save(&binding).Error; e != nil {
			return e
		}
		if e := tx.Create(&row).Error; e != nil {
			return e
		}
		return tx.Create(&sc.Audit{Actor: row.Actor, Action: "release." + in.Action, Resource: row.ID}).Error
	})
	if e != nil {
		scError(c, 409, e.Error())
		return
	}
	c.JSON(202, row)
}

func (b *sightCoreBridge) advance(ctx context.Context) {
	var rows []sc.Release
	if e := b.store.DB.Where("status IN ?", []string{"pending", "waiting", "retrying"}).Order("created_at").Limit(16).Find(&rows).Error; e != nil {
		return
	}
	for _, row := range rows {
		err := b.advanceOne(ctx, &row)
		if err != nil {
			row.LastError = "RECONCILE_PENDING"
			var remote *sc.RemoteError
			if errors.As(err, &remote) && remote.Status >= 400 && remote.Status < 500 && remote.Status != 429 {
				row.Status = "failed"
				row.LastError = "REMOTE_REQUEST_REJECTED"
			} else if row.Status != "waiting" {
				row.Status = "retrying"
			}
		}
		b.store.DB.Model(&sc.Release{}).Where("id = ? AND status IN ?", row.ID, []string{"pending", "waiting", "retrying"}).Updates(map[string]any{"status": row.Status, "operation_id": row.OperationID, "last_error": row.LastError, "updated_at": time.Now()})
	}
}

func (b *sightCoreBridge) advanceOne(ctx context.Context, row *sc.Release) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	// advance 的列表可能早于孤儿清理读取；外部动作前先重读持久发布，不能提交已被取代的旧请求。
	var current sc.Release
	if e := b.store.DB.First(&current, "id = ?", row.ID).Error; e != nil {
		return e
	}
	if current.Status != "pending" && current.Status != "waiting" && current.Status != "retrying" {
		row.Status = current.Status
		return nil
	}
	*row = current
	row.LastError = ""
	// 先检查持久动作。即使已有远端操作 ID，也不能恢复执行已下线的任务。
	if !supportedRelease(row.Action) {
		row.Status, row.LastError = "failed", "UNSUPPORTED_ACTION"
		return b.store.DB.WithContext(ctx).Model(&sc.Binding{}).Where("channel_id = ? AND mode = ? AND deleted_at IS NULL", row.ChannelID, "switching").Updates(map[string]any{"mode": "review_required", "last_error": row.LastError}).Error
	}
	var binding sc.Binding
	if e := b.store.DB.First(&binding, "channel_id = ?", row.ChannelID).Error; e != nil {
		return e
	}
	if binding.DeletedAt != nil || (binding.Mode == "orphaned" && row.Actor != "system:channel-deleted") {
		row.Status = "superseded"
		return nil
	}
	if row.OperationID != "" {
		var op struct {
			Status string `json:"status"`
		}
		if e := b.store.JSON(ctx, "GET", "/v1/operations/"+row.OperationID, nil, &op, "", row.Actor); e != nil {
			return e
		}
		if op.Status == "failed" || op.Status == "cancelled" || op.Status == "superseded" {
			row.Status = "failed"
			row.LastError = "REMOTE_OPERATION_FAILED"
			return nil
		}
		if op.Status != "succeeded" {
			row.Status = "waiting"
			return nil
		}
		if row.Action == "delete" {
			now := time.Now()
			binding.DeletedAt = &now
			binding.Mode = "deleted"
		} else if row.Action == "disable" {
			binding.Mode = "stopped"
		} else {
			binding.Mode = "sightcore"
		}
		// 只写本次对账拥有的字段，保留并发续租时间和删除隔离状态。
		changes := map[string]any{"mode": binding.Mode, "revision": gorm.Expr("revision + 1")}
		if row.Action == "delete" {
			changes["deleted_at"] = binding.DeletedAt
		}
		if e := b.updateReleaseBinding(ctx, row, changes); e != nil {
			return e
		}
		row.Status = "succeeded"
		return nil
	}
	var in scReleaseInput
	if e := json.Unmarshal([]byte(row.Request), &in); e != nil {
		return e
	}
	var payload any
	action := row.Action
	if action == "publish" || action == "rollback" {
		cfg, e := b.store.Connection(ctx)
		if e != nil {
			return e
		}
		if e = b.renewOne(ctx, binding, cfg); e != nil {
			return e
		}
		payload = gin.H{"base_revision": in.BaseRevision, "client_release_ref": row.ID}
		if action == "publish" {
			payload.(gin.H)["draft_revision"] = in.DraftRevision
		} else {
			payload.(gin.H)["target_revision"] = in.TargetRevision
		}
	} else {
		payload = gin.H{"base_generation": in.BaseGeneration}
	}
	var op struct {
		ID     string `json:"operation_id"`
		Status string `json:"status"`
	}
	if e := b.store.JSON(ctx, "POST", "/v1/sources/"+row.SourceID+"/"+action, payload, &op, row.ID, row.Actor); e != nil {
		return e
	}
	if op.ID == "" {
		return errors.New("远端没有返回持久操作 ID")
	}
	row.OperationID = op.ID
	row.Status = "waiting"
	return nil
}

// 完成旧发布前重新核对持久状态；已被通道删除流程接管的发布不能复活映射。
func (b *sightCoreBridge) updateReleaseBinding(ctx context.Context, release *sc.Release, changes map[string]any) error {
	return b.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var binding sc.Binding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", release.ChannelID).Error; err != nil {
			return err
		}
		var current sc.Release
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ?", release.ID).Error; err != nil {
			return err
		}
		if current.Status != "pending" && current.Status != "waiting" && current.Status != "retrying" {
			return errors.New("发布已被后续操作取代")
		}
		if binding.DeletedAt != nil || (binding.Mode == "orphaned" && release.Actor != "system:channel-deleted") {
			return errors.New("通道已删除，拒绝旧发布覆盖隔离状态")
		}
		return tx.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Updates(changes).Error
	})
}
