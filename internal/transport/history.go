package transport

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Position 与最新定位一起提交。新的报警位在事件中心确认入库前保持待投递。
type Position struct {
	ID         int64   `gorm:"primaryKey" json:"id"`
	SIM        string  `gorm:"column:sim;size:20;uniqueIndex:ux_jt_point,priority:1" json:"sim"`
	Serial     string  `gorm:"size:30;uniqueIndex:ux_jt_point,priority:2" json:"serial"`
	PositionAt int64   `gorm:"uniqueIndex:ux_jt_point,priority:3" json:"position_at"`
	Alarm      string  `gorm:"size:8;uniqueIndex:ux_jt_point,priority:4" json:"alarm"`
	NewAlarm   uint32  `json:"new_alarm"`
	Pending    bool    `gorm:"index" json:"-"`
	ReceivedAt int64   `gorm:"index" json:"received_at"`
	Positioned bool    `json:"positioned"`
	Latitude   float64 `json:"latitude"`
	Longitude  float64 `json:"longitude"`
	Speed      float64 `json:"speed"`
	Heading    int     `json:"heading"`
	ACC        bool    `gorm:"column:acc" json:"acc"`
}

func (Position) TableName() string { return "jt_positions" }

func (s *Service) savePosition(point Position) error {
	err := s.db.WithContext(s.ctx).Transaction(func(tx *gorm.DB) error {
		var prev Terminal
		if err := tx.Select("sim", "serial", "position_at", "alarm").Where("sim = ?", point.SIM).Take(&prev).Error; err != nil {
			return err
		}
		point.Serial = prev.Serial
		last, _ := strconv.ParseUint(prev.Alarm, 16, 32)
		mask, _ := strconv.ParseUint(point.Alarm, 16, 32)
		point.NewAlarm = uint32(mask &^ last)
		point.Pending = point.NewAlarm != 0
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&point)
		if res.Error != nil {
			return res.Error
		}
		// 重复投递与补报只更新最后通信时间，避免覆盖当前状态。
		terminal := tx.Model(&Terminal{}).Where("sim = ?", point.SIM)
		if res.RowsAffected == 0 || point.PositionAt < prev.PositionAt {
			return terminal.Update("last_seen", point.ReceivedAt).Error
		}
		return terminal.Updates(map[string]any{
			"last_seen": point.ReceivedAt, "position_at": point.PositionAt, "positioned": point.Positioned,
			"latitude": point.Latitude, "longitude": point.Longitude, "speed": point.Speed,
			"heading": point.Heading, "acc": point.ACC, "alarm": point.Alarm,
		}).Error
	})
	if err == nil && point.Pending {
		select {
		case s.alarmReady <- struct{}{}:
		default:
		}
	}
	return err
}

// Track 按终端及当前设备标识隔离。按时间正序返回并显式指示需要缩小查询窗口。
func (s *Service) Track(ctx context.Context, sim string, from, to int64) ([]Position, bool, error) {
	if !number.MatchString(sim) || from < 1 || to <= from || to-from > 7*86400 {
		return nil, false, errors.New("请选择不超过七天的有效轨迹时段")
	}
	var rows []Position
	const limit = 5000
	db := s.db.WithContext(ctx)
	current := db.Model(&Terminal{}).Select("serial").Where("sim = ?", sim)
	if err := db.Where("sim = ? AND serial = (?) AND position_at >= ? AND position_at < ? AND positioned = ?", sim, current, from, to, true).Order("position_at, id").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, false, ErrDB
	}
	return rows[:min(limit, len(rows))], len(rows) > limit, nil
}

func (s *Service) StartHistory(deliver func(context.Context, Position) error) {
	s.wg.Go(func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		var nextCleanup time.Time
		for s.ctx.Err() == nil {
			if time.Now().After(nextCleanup) {
				nextCleanup = time.Now().Add(time.Hour)
				if err := s.db.WithContext(s.ctx).Where("received_at < ? AND pending = ?", time.Now().Add(-30*24*time.Hour).Unix(), false).Delete(&Position{}).Error; err != nil && s.ctx.Err() == nil {
					slog.Warn("部标轨迹清理失败")
				}
			}
			var rows []Position
			if err := s.db.WithContext(s.ctx).Where("pending = ?", true).Order("id").Limit(100).Find(&rows).Error; err == nil {
				sent := 0
				for _, p := range rows {
					if s.ctx.Err() != nil {
						return
					}
					if err := deliver(s.ctx, p); err != nil {
						slog.Warn("部标报警写入失败，稍后重试", "position_id", p.ID)
						continue
					}
					if s.db.WithContext(s.ctx).Model(&p).Update("pending", false).Error == nil {
						sent++
					}
				}
				if sent == 100 {
					continue
				}
			}
			select {
			case <-s.ctx.Done():
				return
			case <-s.alarmReady:
			case <-ticker.C:
			}
		}
	})
}
