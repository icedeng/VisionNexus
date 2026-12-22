package api

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
)

// 按现有通道列表的在线与播放字段汇总，避免逐个协议请求首页。
type OverviewCount struct {
	Total  int64 `json:"total"`
	Online int64 `json:"online"`
	Active int64 `json:"active"`
}

func (uc *Usecase) overviewResources(c *gin.Context, _ *struct{}) (gin.H, error) {
	db := uc.DB.WithContext(c.Request.Context())
	var devices, channels OverviewCount
	if err := db.Model(&ipc.Device{}).Select("COUNT(*) AS total, COALESCE(SUM(CASE WHEN is_online THEN 1 ELSE 0 END),0) AS online").Scan(&devices).Error; err != nil {
		return nil, reason.ErrDB.WithMsg("设备统计暂不可用")
	}
	var rows []struct {
		Type          string
		OverviewCount `gorm:"embedded"`
	}
	if err := db.Model(&ipc.Channel{}).Select("type, COUNT(*) AS total, SUM(CASE WHEN is_online THEN 1 ELSE 0 END) AS online, SUM(CASE WHEN is_playing THEN 1 ELSE 0 END) AS active").Group("type").Scan(&rows).Error; err != nil {
		return nil, reason.ErrDB.WithMsg("通道统计暂不可用")
	}
	protocols := map[string]OverviewCount{}
	for _, row := range rows {
		channels.Total += row.Total
		channels.Online += row.Online
		channels.Active += row.Active
		protocols[row.Type] = row.OverviewCount
	}
	return gin.H{"devices": devices, "channels": channels, "protocols": protocols}, nil
}

// 同一条查询按 [起点, 终点) 分组。只用时间比较，避免数据库日期函数和时区差异。
func eventBuckets(ctx context.Context, db *gorm.DB, end time.Time) ([12]int64, error) {
	var values [12]int64
	start := end.Add(-24 * time.Hour)
	var expr strings.Builder
	expr.WriteString("CASE ")
	args := make([]any, 0, 11)
	for i := 1; i < 12; i++ {
		fmt.Fprintf(&expr, "WHEN started_at < ? THEN %d ", i-1)
		args = append(args, start.Add(time.Duration(i)*2*time.Hour))
	}
	expr.WriteString("ELSE 11 END AS bucket, COUNT(*) AS total")
	var rows []struct {
		Bucket int
		Total  int64
	}
	err := db.WithContext(ctx).Model(&event.Event{}).Select(expr.String(), args...).Where("started_at >= ? AND started_at < ?", start, end).Group("bucket").Scan(&rows).Error
	for _, r := range rows {
		values[r.Bucket] = r.Total
	}
	return values, err
}
func (uc *Usecase) overviewTrend(c *gin.Context, _ *struct{}) (gin.H, error) {
	end := time.Now().Truncate(time.Second)
	values, err := eventBuckets(c.Request.Context(), uc.DB, end)
	if err != nil {
		return nil, reason.ErrDB.WithMsg("事件趋势暂不可用")
	}
	return gin.H{"end_ms": end.UnixMilli(), "values": values}, nil
}
