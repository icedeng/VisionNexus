package capture

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Run 有界执行后台抓拍。重启后保留排队任务、标记中断任务，不回补错过的定时拍照。
func (s *Service) Run(ctx context.Context, run func(context.Context, *Record) error) {
	for {
		if err := s.db.WithContext(ctx).Model(&Record{}).Where("state = ?", "running").Updates(map[string]any{"state": "failed", "error": "服务重启，抓拍中断，请重新抓拍", "request_url": ""}).Error; err == nil {
			break
		} else {
			slog.Error("recover capture tasks", "err", err)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { s.retentionLoop(ctx) })
	slots := make(chan struct{}, 64)
	scanInterval, _ := s.scheduling()
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	for {
		if interval, _ := s.scheduling(); interval != scanInterval {
			scanInterval = interval
			ticker.Reset(interval)
		}
		if ctx.Err() != nil {
			return
		}
		s.tickSchedules(ctx)
		var deleting []Record
		if err := s.db.WithContext(ctx).Where("state = ?", "deleting").Limit(20).Find(&deleting).Error; err == nil {
			for _, row := range deleting {
				if err := s.Delete(ctx, row.ID); err != nil {
					slog.Warn("delete capture file", "id", row.ID, "err", err)
				}
			}
		}
		var queue []Record
		if err := s.db.WithContext(ctx).Where("state = ?", "queued").Order("created_at").Limit(64).Find(&queue).Error; err != nil {
			slog.Warn("load capture queue", "err", err)
		}
		for _, row := range queue {
			select {
			case slots <- struct{}{}:
			default:
				continue
			}
			claim := s.db.WithContext(ctx).Model(&Record{}).Where("id = ? AND state = ?", row.ID, "queued").Update("state", "running")
			if claim.Error != nil || claim.RowsAffected != 1 {
				<-slots
				continue
			}
			wg.Add(1)
			go func(row Record) {
				defer wg.Done()
				defer func() { <-slots; s.notify() }()
				err := run(ctx, &row)
				resultCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				err = s.finish(resultCtx, row.ID, err)
				if err != nil {
					slog.Warn("capture task failed", "id", row.ID, "channel_id", row.ChannelID, "err", err)
				}
				if row.Source == "schedule" {
					message := ""
					if err != nil {
						message = err.Error()
					}
					if err := s.db.WithContext(resultCtx).Model(&Schedule{}).Where("channel_id = ?", row.ChannelID).Updates(map[string]any{"last_run_at": time.Now(), "last_error": message}).Error; err != nil {
						slog.Warn("update capture schedule result", "err", err)
					}
				}
			}(row)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
	}
}

func (s *Service) tickSchedules(ctx context.Context) {
	var rows []Schedule
	if err := s.db.WithContext(ctx).Where("enabled = ? AND next_run_at <= ?", true, time.Now()).
		Where("interval_seconds BETWEEN ? AND ?", minIntervalSeconds, maxIntervalSeconds).
		Order("next_run_at, channel_id").Limit(50).Find(&rows).Error; err != nil {
		slog.Warn("load capture schedules", "err", err)
		return
	}
	for _, row := range rows {
		if err := s.dispatchSchedule(ctx, row); err != nil {
			slog.Warn("dispatch capture schedule", "channel_id", row.ChannelID, "err", err)
		}
	}
}

func (s *Service) dispatchSchedule(ctx context.Context, row Schedule) error {
	// 与计划编辑和通道删除互斥，避免计划已停用后才插入排队任务。
	s.mu.Lock()
	defer s.mu.Unlock()
	db := s.db.WithContext(ctx)
	next := time.Now().Add(time.Duration(row.IntervalSeconds) * time.Second)
	claim := db.Model(&Schedule{}).
		Where("channel_id = ? AND enabled = ? AND next_run_at = ? AND interval_seconds = ?", row.ChannelID, true, row.NextRunAt, row.IntervalSeconds).
		Update("next_run_at", next)
	if claim.Error != nil || claim.RowsAffected != 1 {
		return claim.Error
	}
	if _, err := s.enqueueLocked(ctx, row.ChannelID, "schedule", ""); err != nil {
		saveErr := db.Model(&Schedule{}).Where("channel_id = ?", row.ChannelID).Update("last_error", err.Error()).Error
		return errors.Join(err, saveErr)
	}
	return nil
}
