package event

import (
	"context"
	"strings"

	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/icedeng/VisionNexus/internal/data/dbexpr"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

type EventStorer interface{ records.History[Event] }

// idempotentEventStorer 由支持数据库唯一键原子去重的存储实现提供。
// 保持为可选接口，避免扩大已有 EventStorer 测试桩和外部实现的要求。
type idempotentEventStorer interface {
	CreateIdempotent(context.Context, *Event) (bool, error)
}

// ListEvents 分页查询事件列表，支持按 CID 和时间范围筛选
func (c Core) ListEvents(ctx context.Context, in *FindEventInput) ([]*Event, int64, error) {
	query := orm.NewQuery(4).OrderBy("started_at DESC, id DESC")

	if in.Status != "" {
		query.Where("status = ?", in.Status)
	}
	if in.Evidence == "image" {
		query.Where("image_path <> ''")
	}
	if in.Evidence == "video" {
		query.Where("video_path <> ''")
	}
	if in.Evidence == "failed" {
		query.Where("EXISTS (SELECT 1 FROM event_evidence_tasks t WHERE t.event_id = events.id AND (t.snapshot_state = 'failed' OR t.video_state = 'failed'))")
	}
	if key := strings.TrimSpace(in.Key); key != "" {
		key = "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(key)) + "%"
		query.Where(`(LOWER(label) LIKE ? ESCAPE '!' OR LOWER(model) LIKE ? ESCAPE '!' OR LOWER(did) LIKE ? ESCAPE '!' OR LOWER(cid) LIKE ? ESCAPE '!' OR EXISTS (SELECT 1 FROM devices d WHERE d.id = events.did AND (LOWER(d.name) LIKE ? ESCAPE '!' OR LOWER(d.device_id) LIKE ? ESCAPE '!' OR LOWER(?) LIKE ? ESCAPE '!')) OR EXISTS (SELECT 1 FROM channels ch WHERE ch.id = events.cid AND (events.did = '' OR ch.did = events.did) AND (LOWER(ch.name) LIKE ? ESCAPE '!' OR LOWER(ch.channel_id) LIKE ? ESCAPE '!')))`, key, key, key, key, key, key, dbexpr.DeviceExtText{}, key, key, key)
	}
	for _, filter := range []struct{ condition, value string }{{"cid = ?", in.CID}, {"did = ?", in.DID}, {"label = ?", in.Label}} {
		if filter.value != "" {
			query.Where(filter.condition, filter.value)
		}
	}

	// 在分页前筛选来源，避免仅在当前页过滤导致漏看设备报警。
	alarmSource := "(LOWER(model) = ? OR LOWER(model) LIKE ? OR LOWER(label) LIKE ? OR label LIKE ?)"
	if in.Source == "alarm" {
		query.Where("model <> ?", "AccessGateway")
		query.Where(alarmSource, "gb28181", "%alarm%", "%alarm%", "%报警%")
	} else if in.Source == "ai" {
		query.Where("model <> ?", "AccessGateway")
		query.Where("NOT "+alarmSource, "gb28181", "%alarm%", "%alarm%", "%报警%")
	} else if in.Source == "onvif" {
		query.Where("model = ?", "ONVIFAlarm")
	} else if in.Source == "transport" {
		query.Where("model = ?", "JT808Alarm")
	} else if in.Source == "gateway" {
		query.Where("model = ?", "AccessGateway")
	}

	if in.StartMs > 0 && in.EndMs > 0 {
		query.Where("started_at >= ? AND started_at <= ?", in.StartAt(), in.EndAt())
	}

	return records.HistoryPage(ctx, c.store.Event(), in, query.Encode()...)
}

func (c Core) GetEvent(ctx context.Context, id int64) (*Event, error) {
	return records.ByID(ctx, c.store.Event(), id, &Event{ID: id})
}

// CreateEvent 新增事件记录
func (c Core) CreateEvent(ctx context.Context, in *AddEventInput) (*Event, error) {
	out, _, err := c.createEvent(ctx, in)
	return out, err
}

func (c Core) createEvent(ctx context.Context, in *AddEventInput) (*Event, bool, error) {
	var out Event
	records.Apply[Event](ctx, in)(&out)

	store := c.store.Event()
	created := true
	var err error
	if out.SourceKey != nil && *out.SourceKey != "" {
		if idempotent, ok := store.(idempotentEventStorer); ok {
			created, err = idempotent.CreateIdempotent(ctx, &out)
		} else {
			err = store.Create(ctx, &out)
		}
	} else {
		err = store.Create(ctx, &out)
	}
	if err != nil {
		return nil, false, reason.ErrDB.Withf(`Create err[%s]`, err.Error())
	}
	return &out, created, nil
}

// UpdateEvent 更新事件信息
func (c Core) UpdateEvent(ctx context.Context, in *EditEventInput, id int64) (*Event, error) {
	row := new(Event)
	finish := func(target *Event) {
		if !in.EndedAt.IsZero() {
			target.EndedAt = in.EndedAt
		}
	}
	err := c.store.Event().Update(ctx, row, finish, orm.Where("id=?", id))
	if err != nil {
		return nil, reason.ErrDB.Withf("Edit id[%v] err[%s]", id, err.Error())
	}
	return row, nil
}

// DeleteEvent 删除事件
func (c Core) DeleteEvent(ctx context.Context, id int64) (*Event, error) {
	var out Event
	if err := c.store.Event().Delete(ctx, &out, orm.Where("id=?", id)); err != nil {
		return nil, err
	}
	c.cleanupPendingMedia(ctx, out.ID)
	return &out, nil
}
