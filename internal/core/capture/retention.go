package capture

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/icedeng/VisionNexus/internal/notify"
	"github.com/icedeng/VisionNexus/pkg/thumbnail"
	"github.com/shirou/gopsutil/v4/disk"
	"gorm.io/gorm"
)

// 两项清理规则均默认关闭。磁盘告警只发送通知，不能触发删除。
type Retention struct {
	Days        int
	MaxMiB      int
	WarnPercent int
}

func (s *Service) SetRetention(policy Retention) {
	s.retentionMu.Lock()
	s.retention = policy
	s.retentionMu.Unlock()
	select {
	case s.retentionWake <- struct{}{}:
	default:
	}
}

func (s *Service) retentionLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	warned := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.retentionWake:
		}
		s.retentionMu.RLock()
		policy := s.retention
		s.retentionMu.RUnlock()
		if policy.WarnPercent > 0 {
			path := s.root
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				path = filepath.Dir(path)
			}
			if usage, err := disk.Usage(path); err == nil {
				high := usage.UsedPercent >= float64(policy.WarnPercent)
				if high && !warned {
					message := fmt.Sprintf("抓拍目录所在磁盘已使用 %.1f%%，达到告警阈值 %d%%，请检查剩余空间", usage.UsedPercent, policy.WarnPercent)
					slog.WarnContext(ctx, message)
					notify.Warn(message)
				}
				warned = high
			} else if !errors.Is(err, os.ErrNotExist) {
				slog.WarnContext(ctx, "读取抓拍磁盘用量失败", "err", err)
			}
		} else {
			warned = false
		}
		if policy.Days <= 0 && policy.MaxMiB <= 0 {
			continue
		}
		if err := s.prune(ctx, policy, time.Now()); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "抓拍自动清理已暂停，下轮重试", "err", err)
		}
	}
}

func (s *Service) fileSize(row *Record) (int64, error) {
	path, err := s.Path(row)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, errors.New("抓拍目录无效")
	}
	var size int64
	for _, name := range []string{path, thumbnail.Path(path)} {
		file, err := os.Lstat(name)
		if name != path && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if !file.Mode().IsRegular() {
			return 0, errors.New("抓拍文件无效")
		}
		size += file.Size()
	}
	return size, nil
}

// 只核算数据库已完成任务的原图和缩略图。按主键分批，避免大库一次加载全部记录。
func (s *Service) prune(ctx context.Context, policy Retention, now time.Time) error {
	if policy.Days <= 0 && policy.MaxMiB <= 0 {
		return nil
	}
	if policy.Days < 0 || policy.Days > 3650 || policy.MaxMiB < 0 || policy.MaxMiB > 104857600 {
		return errors.New("抓拍保留参数无效")
	}
	root, err := os.Stat(s.root)
	if err != nil {
		return err
	}
	if !root.IsDir() {
		return errors.New("抓拍存储目录不可用")
	}
	rows := func() *gorm.DB {
		return s.db.WithContext(ctx).Where("state = ? AND captured_at IS NOT NULL", "succeeded")
	}
	s.mu.Lock()
	deletion := s.manualDeletion
	s.mu.Unlock()
	var batch []Record
	var used int64
	limit := int64(policy.MaxMiB) << 20
	if limit > 0 {
		err := rows().FindInBatches(&batch, 256, func(_ *gorm.DB, _ int) error {
			for i := range batch {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				size, err := s.fileSize(&batch[i])
				if err != nil {
					return err
				}
				used += size
			}
			return nil
		}).Error
		if err != nil {
			return err
		}
	}
	cutoff := now.AddDate(0, 0, -policy.Days)
	for {
		query := rows().Order("captured_at, id").Limit(128)
		if limit == 0 || used <= limit {
			if policy.Days <= 0 {
				return nil
			}
			query = query.Where("captured_at < ?", cutoff)
		}
		if err := query.Find(&batch).Error; err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		for i := range batch {
			row := &batch[i]
			if (policy.Days <= 0 || !row.CapturedAt.Before(cutoff)) && (limit == 0 || used <= limit) {
				return nil
			}
			size, err := s.fileSize(row)
			if err != nil {
				return err
			}
			// 配置改变后不要沿用上一轮的删除条件。文件删除沿用已有的可恢复流程。
			s.retentionMu.RLock()
			if s.retention != policy {
				s.retentionMu.RUnlock()
				return nil
			}
			s.mu.Lock()
			// 手工删除可能已释放足够空间。本轮统计失效时等待重新核算。
			if deletion != s.manualDeletion {
				s.mu.Unlock()
				s.retentionMu.RUnlock()
				return nil
			}
			err = s.deleteLocked(ctx, row.ID)
			s.mu.Unlock()
			s.retentionMu.RUnlock()
			if err != nil {
				return err
			}
			used -= size
		}
	}
}
