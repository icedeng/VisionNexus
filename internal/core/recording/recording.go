package recording

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // 兼容没有系统时区库的独立部署。

	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
)

type RecordingStorer interface{ records.History[Recording] }

// 查询区间为 [start, end)，零点结束的文件不属于次日。参数顺序为开始、结束。
const overlapsRecording = "ended_at > ? AND started_at < ?"

// ListRecordings 分页查询录像列表，支持通道ID和时间范围筛选
func (c Core) ListRecordings(ctx context.Context, in *FindRecordingInput) ([]*Recording, int64, error) {
	filters := []orm.QueryOption{orm.OrderBy("started_at DESC, id DESC")}
	for _, field := range []struct{ condition, value string }{{"cid = ?", in.CID}, {"app = ?", in.App}, {"stream = ?", in.Stream}} {
		if field.value != "" {
			filters = append(filters, orm.Where(field.condition, field.value))
		}
	}
	if in.StartMs > 0 && in.EndMs > 0 {
		if in.EndMs <= in.StartMs {
			return nil, 0, reason.ErrBadRequest.WithMsg("invalid recording time range")
		}
		filters = append(filters, orm.Where(overlapsRecording, in.StartAt(), in.EndAt()))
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

	// 和跨库导入、日期查询使用相同的时区和精度，避免 SQLite 文本排序偏移。
	out.StartedAt.Time = out.StartedAt.Local().Truncate(time.Microsecond)
	out.EndedAt.Time = out.EndedAt.Local().Truncate(time.Microsecond)
	if out.StartedAt.Unix() <= 0 || !out.EndedAt.After(out.StartedAt.Time) || out.Size <= 0 {
		return nil, reason.ErrBadRequest.WithMsg("录像起止时间或文件大小无效")
	}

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
	path, err := c.ResolveRecordingPath(ctx, rec)
	if err == nil {
		_, err = removeRecordingFile(path, rec)
	}
	if err != nil {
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
			Where("cid = ? AND "+overlapsRecording, in.CID, in.StartAt(), in.EndAt()).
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
	// 大页预览最多有 5 万个通道，分批查询避免超过数据库绑定参数上限。
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		for batch := range slices.Chunk(cids, 900) {
			var found []string
			if err := tx.Model(new(Recording)).Where("cid IN ?", batch).Distinct().Pluck("cid", &found).Error; err != nil {
				return err
			}
			for _, id := range found {
				available[id] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return available, nil
}

// 将跨月延续的录像归到第 1 天。按起始日取最晚结束时刻，避免逐日反复扫描历史记录。
func monthlyQuery(first time.Time, days int, cid string) (string, []any) {
	var query strings.Builder
	query.WriteString("SELECT CASE")
	args := make([]any, 0, days+2)
	for day := 1; day < days; day++ {
		query.WriteString(" WHEN started_at < ? THEN ")
		query.WriteString(strconv.Itoa(day))
		// 使用查询时区的自然日边界，绑定参数与列表一样使用服务本地时间。
		args = append(args, first.AddDate(0, 0, day).Local())
	}
	query.WriteString(" ELSE " + strconv.Itoa(days) + " END AS first_day, MAX(ended_at) AS last_end FROM recordings WHERE " + overlapsRecording)
	args = append(args, first.Local(), first.AddDate(0, 1, 0).Local())
	if cid != "" {
		query.WriteString(" AND cid = ?")
		args = append(args, cid)
	}
	query.WriteString(" GROUP BY 1")
	return query.String(), args
}

// GetMonthlyStats 按录像覆盖的自然日生成月度位图，首位对应当月第一天。
func (c Core) GetMonthlyStats(ctx context.Context, in *MonthlyStatsInput) (*MonthlyStatsOutput, error) {
	month := time.Month(in.Month)
	if in.Year < 1 || month < time.January || month > time.December {
		return nil, reason.ErrBadRequest.Withf("invalid year or month")
	}
	loc := time.Local
	if in.TimeZone != "" {
		var err error
		loc, err = time.LoadLocation(in.TimeZone)
		if err != nil {
			return nil, reason.ErrBadRequest.WithMsg("invalid recording time zone")
		}
	}
	first := time.Date(in.Year, month, 1, 0, 0, 0, 0, loc)
	daysInMonth := first.AddDate(0, 1, -1).Day()
	query, args := monthlyQuery(first, daysInMonth, in.CID)
	var days []struct {
		FirstDay int
		LastEnd  orm.Time
	}
	err := c.store.Recording().Session(ctx, func(db *gorm.DB) error {
		return db.Raw(query, args...).Scan(&days).Error
	})
	if err != nil {
		return nil, reason.ErrDB.Withf(`GetMonthlyStats err[%s]`, err.Error())
	}
	bitmap := []byte(strings.Repeat("0", daysInMonth))
	for _, hit := range days {
		for i := hit.FirstDay - 1; i < daysInMonth && first.AddDate(0, 0, i).Before(hit.LastEnd.Time); i++ {
			bitmap[i] = '1'
		}
	}
	return &MonthlyStatsOutput{Year: in.Year, Month: in.Month, Days: daysInMonth, HasVideo: string(bitmap)}, nil
}

func (c Core) RecordingsInRange(ctx context.Context, cid string, startMs, endMs int64) ([]*Recording, error) {
	if cid == "" || startMs <= 0 || endMs <= startMs {
		return nil, reason.ErrBadRequest.WithMsg("invalid recording time range")
	}
	var result []*Recording
	err := c.store.Recording().Session(ctx, func(tx *gorm.DB) error {
		return tx.Where("cid = ? AND "+overlapsRecording, cid, time.UnixMilli(startMs), time.UnixMilli(endMs)).Order("started_at ASC, id ASC").Find(&result).Error
	})
	return result, err
}
