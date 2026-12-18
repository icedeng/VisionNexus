package api

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 相互独立的有界循环，慢图片下载或事件接收不能拖住媒体租约和停止命令。
func (b *sightCoreBridge) runLoops(ctx context.Context) {
	var workers sync.WaitGroup
	for _, job := range []struct {
		interval time.Duration
		run      func(context.Context, sc.Connection)
	}{
		{2 * time.Second, func(c context.Context, _ sc.Connection) { b.advance(c) }},
		{2 * time.Second, b.renew},
		{3 * time.Second, func(c context.Context, _ sc.Connection) { b.pullEvents(c) }},
		{3 * time.Second, func(c context.Context, _ sc.Connection) { b.copyEvidence(c) }},
		{15 * time.Second, func(c context.Context, _ sc.Connection) { b.removeOrphans(c) }},
	} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			tick := time.NewTicker(job.interval)
			defer tick.Stop()
			for {
				cfg, err := b.store.Connection(ctx)
				if err == nil && cfg.Enabled {
					job.run(ctx, cfg)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}()
	}
	workers.Wait()
}

// 宿主物理删除通道后先停止续租并持久隔离，再用相同操作 ID 清理远端源。
// 查询只认数据库确实不存在，不把通道离线或网络异常误当删除。
func (b *sightCoreBridge) removeOrphans(ctx context.Context) {
	var rows []sc.Binding
	if err := b.store.DB.WithContext(ctx).Where("deleted_at IS NULL AND NOT EXISTS (SELECT 1 FROM channels WHERE channels.id = sightcore_bindings.channel_id)").Order("channel_id").Limit(64).Find(&rows).Error; err != nil {
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if err := b.removeOneOrphan(ctx, row); err != nil {
			b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", row.ChannelID).Update("last_error", "CHANNEL_DELETE_CLEANUP_PENDING")
		}
	}
}
func (b *sightCoreBridge) removeOneOrphan(ctx context.Context, binding sc.Binding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	err := b.store.DB.WithContext(ctx).Model(&sc.Binding{}).Where("channel_id = ? AND deleted_at IS NULL", binding.ChannelID).Updates(map[string]any{"fence": true, "mode": "orphaned"}).Error
	if err != nil {
		return err
	}
	key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("sightcore:channel-deleted:"+binding.SourceID)).String()
	var existing sc.Release
	err = b.store.DB.First(&existing, "id = ?", key).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var source struct {
		Generation int64      `json:"run_generation"`
		DeletedAt  *time.Time `json:"deleted_at"`
	}
	if err = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID, nil, &source, "", "system:channel-deleted"); err != nil {
		var remote *sc.RemoteError
		if !errors.As(err, &remote) || remote.Status != 404 {
			return err
		}
		var tombstone struct {
			DeletedAt *time.Time `json:"deleted_at"`
		}
		if err = b.store.JSON(ctx, "GET", "/v1/sources/"+binding.SourceID+"/tombstone", nil, &tombstone, "", "system:channel-deleted"); err != nil {
			return err
		}
		if tombstone.DeletedAt == nil {
			return errors.New("远端视频源消失但没有删除墓碑")
		}
		return b.store.DB.Model(&sc.Binding{}).Where("channel_id = ?", binding.ChannelID).Updates(map[string]any{"deleted_at": time.Now(), "mode": "deleted", "last_error": ""}).Error
	}
	request, _ := json.Marshal(map[string]any{"base_generation": source.Generation})
	return b.store.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "channel_id = ?", binding.ChannelID).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Table("channels").Where("id = ?", binding.ChannelID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("通道已恢复，拒绝删除远端源，请人工检查映射")
		}
		if err := tx.Model(&sc.Release{}).Where("channel_id = ? AND status IN ?", binding.ChannelID, []string{"pending", "waiting", "retrying"}).Update("status", "superseded").Error; err != nil {
			return err
		}
		release := sc.Release{ID: key, ChannelID: binding.ChannelID, SourceID: binding.SourceID, Action: "delete", Request: string(request), Policy: "{}", Actor: "system:channel-deleted", Status: "pending"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&release).Error; err != nil {
			return err
		}
		return tx.Create(&sc.Audit{Actor: release.Actor, Action: "channel.delete_cleanup", Resource: binding.ChannelID}).Error
	})
}
