package recording

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
)

type RecordingStorer interface{ records.History[Recording] }

// ListRecordings 分页查询录像列表，支持通道ID和时间范围筛选
func (c Core) ListRecordings(ctx context.Context, in *FindRecordingInput) ([]*Recording, int64, error) {
	filters := []orm.QueryOption{orm.OrderBy("started_at DESC")}
	for _, field := range []struct{ condition, value string }{{"cid = ?", in.CID}, {"app = ?", in.App}, {"stream = ?", in.Stream}} {
		if field.value != "" {
			filters = append(filters, orm.Where(field.condition, field.value))
		}
	}
	if in.StartMs > 0 && in.EndMs > 0 {
		filters = append(filters, orm.Where("started_at >= ? AND ended_at <= ?", in.StartAt(), in.EndAt()))
	}
	return records.HistoryPage(ctx, c.store.Recording(), in, filters...)
}

func (c Core) GetRecording(ctx context.Context, id int64) (*Recording, error) {
	return records.ByID(ctx, c.store.Recording(), id, &Recording{ID: id})
}

// CreateRecording Insert into database
func (c Core) CreateRecording(ctx context.Context, in *AddRecordingInput) (*Recording, error) {
	var out Recording
	records.Apply[Recording](ctx, in)(&out)

	if out.MediaServerID != "" && out.FilePath != "" {
		key := fmt.Sprintf("%x", sha256.Sum256([]byte(out.MediaServerID+"\x00"+normalizeVhost(out.Vhost)+"\x00"+out.FilePath+"\x00"+strconv.FormatInt(out.StartedAt.Unix(), 10))))
		out.FileKey = &key
	}
	if err := c.store.Recording().Create(ctx, &out); err != nil {
		return nil, reason.ErrDB.Withf(`Create err[%s]`, err.Error())
	}
	return &out, nil
}

func (c Core) UpdateRecording(ctx context.Context, in *EditRecordingInput, id int64) (*Recording, error) {
	row := new(Recording)
	err := c.store.Recording().Update(ctx, row, records.Apply[Recording](ctx, in), orm.Where("id=?", id))
	if err != nil {
		return nil, reason.ErrDB.Withf("Edit id[%v] err[%s]", id, err.Error())
	}
	return row, nil
}

// DeleteRecording Delete object
func (c Core) DeleteRecording(ctx context.Context, id int64) (*Recording, error) {
	rec, err := c.GetRecording(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := c.removeRecordingFile(ctx, rec); err != nil {
		return nil, reason.ErrServer.WithMsg("录像文件删除失败，已保留记录: " + err.Error())
	}
	out := *rec
	if err := c.store.Recording().Delete(ctx, &out, orm.Where("id=?", id)); err != nil {
		return nil, reason.ErrDB.Withf(`Del id[%v] err[%s]`, id, err.Error())
	}
	return &out, nil
}

// GetTimeline 获取时间轴数据，返回指定时间范围内的录像时段列表
func (c Core) GetTimeline(ctx context.Context, in *TimelineInput) ([]TimeRange, error) {
	if in.CID == "" {
		return nil, reason.ErrBadRequest.Withf("cid is required")
	}
	if in.StartMs <= 0 || in.EndMs <= in.StartMs {
		return nil, reason.ErrBadRequest.Withf("a valid start_ms and end_ms range is required")
	}

	result := make([]TimeRange, 0)
	err := c.store.Recording().Session(ctx, func(db *gorm.DB) error {
		// 时间轴返回整个查询范围；仅逐行读取展示字段，避免分页上限及完整模型的额外内存。
		rows, err := db.Model(&Recording{}).
			Select("id, started_at, ended_at, duration, object_count, delete_flag").
			Where("cid = ? AND started_at < ? AND ended_at > ?", in.CID, in.EndAt(), in.StartAt()).
			Order("started_at ASC, id ASC").Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		// 扫描目标可复用，追加时按值复制，不保留数据库行的引用。
		var item TimeRange
		var start, end orm.Time
		for rows.Next() {
			if err := rows.Scan(&item.ID, &start, &end, &item.Duration, &item.ObjectCount, &item.DeleteFlag); err != nil {
				return err
			}
			item.StartMs, item.EndMs = start.UnixMilli(), end.UnixMilli()
			result = append(result, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, reason.ErrDB.Withf(`GetTimeline err[%s]`, err.Error())
	}
	return result, nil
}

// 只返回有分组的通道，未查到的通道不添加键。
func (c Core) HasRecordings(ctx context.Context, cids []string) (map[string]bool, error) {
	available := make(map[string]bool, len(cids))
	if len(cids) == 0 {
		return available, nil
	}
	// 只需判断录像是否存在。直接读取去重后的 cid，避免按结构体字段名推断成 c_id。
	var found []string
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		return tx.Model(new(Recording)).Where("cid IN ?", cids).Distinct().Pluck("cid", &found).Error
	})
	if err != nil {
		return available, err
	}
	for _, id := range found {
		available[id] = true
	}
	return available, nil
}

// monthlyQuery 按服务时区分别计算每天的起点，跨夏令时仍使用日历日。
func monthlyQuery(first time.Time, days int, cid string) (string, []any) {
	const prefix = "SELECT "
	const union = " UNION ALL "
	condition := " AS day WHERE EXISTS (SELECT 1 FROM recordings WHERE started_at >= ? AND started_at < ?"
	if cid != "" {
		condition += " AND cid = ?"
	}
	condition += ")"

	var query strings.Builder
	query.Grow(days * (len(union) + len(prefix) + 2 + len(condition)))
	args := make([]any, 0, days*3)
	for offset := range days {
		if offset > 0 {
			query.WriteString(union)
		}
		query.WriteString(prefix)
		query.WriteString(strconv.Itoa(offset + 1))
		query.WriteString(condition)
		start := first.AddDate(0, 0, offset)
		args = append(args, orm.Time{Time: start}, orm.Time{Time: start.AddDate(0, 0, 1)})
		if cid != "" {
			args = append(args, cid)
		}
	}
	return query.String(), args
}

// GetMonthlyStats 按录像起始日期生成月度位图，首位对应当月第一天。
func (c Core) GetMonthlyStats(ctx context.Context, in *MonthlyStatsInput) (*MonthlyStatsOutput, error) {
	month := time.Month(in.Month)
	if in.Year < 1 || month < time.January || month > time.December {
		return nil, reason.ErrBadRequest.Withf("invalid year or month")
	}
	first := time.Date(in.Year, month, 1, 0, 0, 0, 0, time.Local)
	daysInMonth := first.AddDate(0, 1, -1).Day()
	query, args := monthlyQuery(first, daysInMonth, in.CID)
	// 一次查询最多返回 31 个日期。每个 EXISTS 命中首条即停止，兼容 PG、MySQL 和 SQLite。
	var days []struct{ Day int }
	err := c.store.Recording().Session(ctx, func(db *gorm.DB) error {
		return db.Raw(query, args...).Scan(&days).Error
	})
	if err != nil {
		return nil, reason.ErrDB.Withf(`GetMonthlyStats err[%s]`, err.Error())
	}
	bitmap := []byte(strings.Repeat("0", daysInMonth))
	for _, hit := range days {
		bitmap[hit.Day-1] = '1'
	}
	return &MonthlyStatsOutput{Year: in.Year, Month: in.Month, Days: daysInMonth, HasVideo: string(bitmap)}, nil
}

func (c Core) RecordingsInRange(ctx context.Context, cid string, startMs, endMs int64) ([]*Recording, error) {
	if cid == "" || startMs <= 0 || endMs <= startMs {
		return nil, reason.ErrBadRequest.WithMsg("invalid recording time range")
	}
	var result []*Recording
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		return tx.Where("cid = ? AND started_at < ? AND ended_at > ?", cid, orm.Time{Time: time.UnixMilli(endMs)}, orm.Time{Time: time.UnixMilli(startMs)}).Order("started_at ASC, id ASC").Find(&result).Error
	})
	return result, err
}
