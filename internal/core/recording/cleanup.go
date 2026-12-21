package recording

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/icedeng/VisionNexus/internal/notify"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/system"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

// StartCleanupWorker 启动可取消的定时清理协程
// 常规每 10 分钟检查一次，磁盘超标时缩短到 2 分钟加速清理
func (c Core) StartCleanupWorker(ctx context.Context) {
	if !c.IsEnabled() {
		slog.Info("recording cleanup disabled")
		return
	}
	slog.Info("recording cleanup worker started", "retain_days", c.conf.RetainDays, "disk_threshold", c.conf.DiskUsageThreshold, "storage_dir", c.conf.StorageDir)
	if ctx.Err() != nil {
		return
	}
	// 启动检查只执行一轮，定时检查达到批次上限后才进入短周期。
	c.runCleanup()
	regular := time.NewTicker(10 * time.Minute)
	defer regular.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-regular.C:
		}
		for c.runCleanup() {
			threshold := c.conf.DiskUsageThreshold
			slog.Warn("磁盘仍超标，2 分钟后重试清理", "threshold", threshold)
			notify.Warn(fmt.Sprintf("磁盘使用率超标 (阈值: %.0f%%), 正在清理录像", threshold))
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Minute):
			}
		}
	}
}

// runCleanup 执行清理流程：先预标记即将过期的录像，再清理过期录像，最后处理磁盘空间
// 返回 true 表示磁盘仍超标且清理仍有进展，调用方应短间隔重试
func (c Core) runCleanup() bool {
	c.markExpiringRecordings()
	c.cleanupExpiredRecordings()
	return c.cleanupByDiskUsage()
}

// 使用日历日计算保留期，预标记提前一小时，不提前删除。
func (c Core) retentionCutoff(lead time.Duration) orm.Time {
	return orm.Time{Time: time.Now().Add(lead).AddDate(0, 0, -c.conf.RetainDays)}
}
func (c Core) markExpiringRecordings() {
	if c.conf.RetainDays <= 0 {
		return
	}
	cutoff := c.retentionCutoff(time.Hour)
	mark := func(tx *gorm.DB) error {
		pending := tx.Model(new(Recording)).Where("delete_flag = ?", false).Where("started_at < ?", cutoff)
		return pending.Update("delete_flag", true).Error
	}
	if err := c.store.Recording().Session(context.Background(), mark); err != nil {
		slog.Warn("failed to mark expiring recordings", "err", err)
	}
}
func (c Core) cleanupExpiredRecordings() {
	if c.conf.RetainDays <= 0 {
		return
	}
	cutoff := c.retentionCutoff(0)
	removed, files, failed, bytes := c.batchDeleteRecordings(context.Background(), "expired", orm.Where("started_at < ?", cutoff))
	if removed == 0 && failed == 0 {
		return
	}
	slog.Info("expired recording cleanup completed", "reason", "retention_policy", "retain_days", c.conf.RetainDays, "cutoff_time", cutoff.Format(time.DateTime),
		"recordings_deleted", removed, "files_deleted", files, "failed_files", failed, "freed_bytes", bytes)
}

// cleanupByDiskUsage 基于磁盘使用率清理录像
// 循环删除最旧的录像，每删一批重新检查磁盘使用率，直到降到阈值以下
// 返回 true 表示磁盘仍超标且批次上限前持续有进展，调用方应短间隔重试
func (c Core) cleanupByDiskUsage() bool {
	return c.cleanupByDiskUsageUsing(getDiskUsage)
}

func (c Core) cleanupByDiskUsageUsing(diskUsage func(string) (float64, error)) bool {
	if c.conf.DiskUsageThreshold <= 0 || c.conf.DiskUsageThreshold >= 100 {
		return false
	}
	ctx := context.Background()
	// 平台本地目录和每个已挂载节点独立检测；没有挂载或身份校验失败的节点不清理。
	again := false
	if local, err := c.StorageFor(ctx, LocalNode); err == nil {
		again = c.cleanupDiskStorage(diskUsage, local.Mount, orm.Where("(media_server_id = 'local' AND (storage_root = ? OR storage_root = '')) OR media_server_id = ''", local.Root))
	} else {
		slog.Warn("跳过本地录像磁盘清理", "err", err)
	}
	var nodes []struct {
		MediaServerID string
		StorageRoot   string
	}
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		return tx.Model(&Recording{}).Select("media_server_id, storage_root").Where("media_server_id NOT IN ?", []string{"", LocalNode}).Group("media_server_id, storage_root").Find(&nodes).Error
	})
	if err != nil {
		slog.Warn("获取录像存储节点失败", "err", err)
		return again
	}
	for _, node := range nodes {
		probe := Recording{MediaServerID: node.MediaServerID, StorageRoot: node.StorageRoot, Path: ".storage-probe.mp4"}
		if _, err := c.ResolveRecordingPath(ctx, &probe); err != nil {
			slog.Warn("跳过不可用节点的磁盘清理", "node", node.MediaServerID, "err", err)
			continue
		}
		storage, err := c.StorageFor(ctx, node.MediaServerID)
		if err != nil {
			continue
		}
		if c.cleanupDiskStorage(diskUsage, storage.Mount, orm.Where("media_server_id = ? AND storage_root = ?", node.MediaServerID, node.StorageRoot)) {
			again = true
		}
	}
	return again
}

const (
	diskBatchSize  = 50
	diskBatchLimit = 20
)

// 每轮只排除本轮文件处理失败的记录，下一次调度可以重试。
type diskSweep struct {
	skipped   []int64
	deleted   int
	freed     int64
	completed int
}

func (c Core) sweepOldest(ctx context.Context, sweep *diskSweep, filters []orm.QueryOption) bool {
	opts := append(slices.Clone(filters), orm.OrderBy("started_at ASC, id ASC"))
	if len(sweep.skipped) > 0 {
		opts = append(opts, orm.Where("id NOT IN ?", sweep.skipped))
	}
	var rows []*Recording
	page := web.PagerFilter{Page: 1, Size: diskBatchSize}
	if _, err := c.store.Recording().List(ctx, &rows, &page, opts...); err != nil || len(rows) == 0 {
		return false
	}
	result := c.removeBatchFiles(ctx, rows)
	sweep.skipped = append(sweep.skipped, result.failed...)
	sweep.freed += result.bytes
	slog.Info("磁盘清理批次", "batch", sweep.completed+1, "total", len(rows), "to_delete", len(result.ready), "failed", len(result.failed), "freed_bytes", result.bytes, "details", result.details)
	advanced := result.files > 0
	if len(result.ready) > 0 {
		if _, err := c.purgeIndexes(ctx, result.ready); err != nil {
			slog.Warn("数据库记录删除失败，文件已删除但记录残留", "count", len(result.ready), "err", err)
		} else {
			// 磁盘策略统计成功提交的候选数，保留期策略仍按数据库影响行数计数。
			sweep.deleted += len(result.ready)
			advanced = true
		}
	}
	// 满页失败后仍可能有更晚的可清理文件，利用排除条件继续下一页。
	return advanced || (len(result.failed) > 0 && len(rows) >= diskBatchSize)
}

func (c Core) cleanupDiskStorage(diskUsage func(string) (float64, error), absStorageDir string, conditions ...orm.QueryOption) bool {
	if absStorageDir == "" {
		return false
	}
	info, err := os.Stat(absStorageDir)
	if err != nil || !info.IsDir() {
		return false
	}
	usage, err := diskUsage(absStorageDir)
	if err != nil {
		slog.Warn("获取磁盘使用率失败", "err", err)
		return false
	}
	if usage < c.conf.DiskUsageThreshold {
		return false
	}
	slog.Info("磁盘使用率超标，开始清理录像", "current_usage", usage, "threshold", c.conf.DiskUsageThreshold)
	ctx := context.Background()
	var sweep diskSweep
	for sweep.completed < diskBatchLimit {
		usage, err = diskUsage(absStorageDir)
		if err != nil || usage < c.conf.DiskUsageThreshold || !c.sweepOldest(ctx, &sweep, conditions) {
			break
		}
		sweep.completed++
	}
	full := sweep.completed == diskBatchLimit
	if full {
		slog.Warn("磁盘清理达到批次上限，2 分钟后重试", "max_batches", diskBatchLimit, "deleted", sweep.deleted, "failed", len(sweep.skipped))
	}
	cleanupEmptyDirs(absStorageDir)
	c.markNextDeletionCandidates(ctx, 2*sweep.freed, conditions...)
	if sweep.deleted != 0 || len(sweep.skipped) != 0 {
		slog.Info("磁盘清理完成", "reason", "disk_threshold_exceeded", "current_usage", usage, "threshold", c.conf.DiskUsageThreshold, "recordings_deleted", sweep.deleted, "failed_files", len(sweep.skipped), "freed_bytes", sweep.freed)
	}
	final, err := diskUsage(absStorageDir)
	if err != nil || final < c.conf.DiskUsageThreshold {
		return false
	}
	if full {
		return true
	}
	slog.Warn("磁盘仍超标但清理无法继续推进，恢复常规检查", "current_usage", final, "threshold", c.conf.DiskUsageThreshold)
	notify.Warn(fmt.Sprintf("磁盘使用率超标 (阈值: %.0f%%)，暂无可继续清理的录像或删除失败，10 分钟后再次检查", c.conf.DiskUsageThreshold))
	return false
}

// markNextDeletionCandidates 预标记即将被删除的录像
// 标记最旧的、总大小约等于 targetSize 的录像为待删除状态
func (c Core) markNextDeletionCandidates(ctx context.Context, targetSize int64, conditions ...orm.QueryOption) {
	if targetSize <= 0 {
		return
	}

	var candidates []*Recording
	filters := append(slices.Clone(conditions), orm.Where("delete_flag = ?", false), orm.OrderBy("started_at ASC"))
	_, err := c.store.Recording().List(ctx, &candidates, &web.PagerFilter{Page: 1, Size: 200}, filters...)
	if err != nil || len(candidates) == 0 {
		return
	}
	var ids []int64
	var accumulated int64
	for _, entry := range candidates {
		ids = append(ids, entry.ID)
		accumulated += entry.Size
		if accumulated >= targetSize {
			break
		}
	}
	_ = c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		return tx.Model(new(Recording)).Where("id IN ?", ids).Update("delete_flag", true).Error
	})
}

type removalDetail struct {
	ID        int64  `json:"id"`
	CID       string `json:"cid"`
	Path      string `json:"path"`
	StartedAt string `json:"started_at"`
	Size      int64  `json:"size"`
	Status    string `json:"status"`
}
type removalBatch struct {
	ready, failed []int64
	files         int
	bytes         int64
	details       []removalDetail
}

// 只有文件已删除或确认不存在才允许清理索引。挂载和路径错误必须保留索引。
func (c Core) removeBatchFiles(ctx context.Context, rows []*Recording) removalBatch {
	var batch removalBatch
	for _, row := range rows {
		detail := removalDetail{ID: row.ID, CID: row.CID, StartedAt: row.StartedAt.Format(time.DateTime), Size: row.Size, Path: row.Path}
		path, err := c.ResolveRecordingPath(ctx, row)
		if err != nil {
			detail.Status = "invalid_path"
			slog.Warn("无法解析所属节点录像文件，保留记录", "path", row.Path, "err", err)
		} else {
			detail.Path = path
			removed, removeErr := c.removeRecordingFile(ctx, row)
			switch {
			case removeErr != nil:
				detail.Status = "failed"
				slog.Warn("文件删除失败，跳过", "path", path, "err", removeErr)
			case removed:
				detail.Status = "deleted"
				batch.files++
				batch.bytes += row.Size
			default:
				detail.Status = "not_exist"
			}
		}
		if detail.Status == "deleted" || detail.Status == "not_exist" {
			batch.ready = append(batch.ready, row.ID)
		} else {
			batch.failed = append(batch.failed, row.ID)
		}
		batch.details = append(batch.details, detail)
	}
	return batch
}

func (c Core) purgeIndexes(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var removed int64
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		result := tx.Where("id IN ?", ids).Delete(new(Recording))
		removed = result.RowsAffected
		return result.Error
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

func (c Core) batchDeleteRecordings(ctx context.Context, reason string, conditions ...orm.QueryOption) (totalDeleted, filesDeleted, failedFiles int, freedBytes int64) {
	const size = 100
	var cursor int64
	for {
		var rows []*Recording
		filters := append(slices.Clone(conditions), orm.Where("id > ?", cursor), orm.OrderBy("id ASC"))
		_, err := c.store.Recording().List(ctx, &rows, &web.PagerFilter{Page: 1, Size: size}, filters...)
		if err != nil || len(rows) == 0 {
			break
		}
		cursor = rows[len(rows)-1].ID
		result := c.removeBatchFiles(ctx, rows)
		slog.Info("录像清理批次", "reason", reason, "total", len(rows), "to_delete", len(result.ready), "failed", len(result.failed), "freed_bytes", result.bytes, "details", result.details)
		affected, err := c.purgeIndexes(ctx, result.ready)
		if err != nil {
			slog.Warn("数据库记录删除失败", "count", len(result.ready), "err", err)
		}
		totalDeleted += int(affected)
		filesDeleted += result.files
		failedFiles += len(result.failed)
		freedBytes += result.bytes
		if ctx.Err() != nil || affected == 0 && len(rows) < size {
			break
		}
	}

	// 清理空目录
	if c.conf != nil && c.conf.StorageDir != "" {
		absStorageDir := c.conf.StorageDir
		if !filepath.IsAbs(absStorageDir) {
			absStorageDir = filepath.Join(system.Getwd(), absStorageDir)
		}
		cleanupEmptyDirs(absStorageDir)
	}

	return
}

// getDiskUsage 获取指定路径所在磁盘的使用率（百分比）
func getDiskUsage(path string) (float64, error) {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		return 0, err
	}
	block := uint64(fs.Bsize)
	capacity := fs.Blocks * block
	if capacity == 0 {
		return 0, nil
	}
	return float64(capacity-fs.Bavail*block) / float64(capacity) * 100, nil
}

// 后序遍历，只删除已确认为空的子目录，不跟随符号链接，不删除存储根。
func cleanupEmptyDirs(root string) {
	children, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, child := range children {
		if !child.IsDir() {
			continue
		}
		path := filepath.Join(root, child.Name())
		cleanupEmptyDirs(path)
		if left, err := os.ReadDir(path); err == nil && len(left) == 0 {
			_ = os.Remove(path)
		}
	}
}
