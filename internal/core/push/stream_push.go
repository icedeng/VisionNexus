package push

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/icedeng/VisionNexus/internal/core/bz"
	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/hook"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

type StreamPushStorer interface{ records.Store[StreamPush] }

func (c Core) ListStreamPushs(ctx context.Context, in *FindStreamPushInput) ([]*StreamPush, int64, error) {
	filters := []orm.QueryOption{orm.OrderBy("created_at DESC")}
	if status := in.Status; status != "" {
		filters = append(filters, orm.Where("status=?", status))
	}
	if key := in.Key; key != "" {
		pattern := "%" + key + "%"
		filters = append(filters, orm.Where("id=? OR app LIKE ? OR stream LIKE ?", key, pattern, pattern))
	}
	return records.Page(ctx, c.store.StreamPush(), in, filters...)
}

func (c Core) GetStreamPush(ctx context.Context, id string) (*StreamPush, error) {
	return records.One(ctx, c.store.StreamPush(), orm.Where("id=?", id))
}

func (c Core) GetStreamPushByAppStream(ctx context.Context, app, stream string) (*StreamPush, error) {
	return records.One(ctx, c.store.StreamPush(), orm.Where("app=? AND stream=?", app, stream))
}

func (c Core) CreateStreamPush(ctx context.Context, in *AddStreamPushInput) (*StreamPush, error) {
	row := new(StreamPush)
	records.Apply[StreamPush](ctx, in)(row)
	row.ID = c.uniqueID.UniqueID(bz.IDPrefixRTMP)
	if err := c.store.StreamPush().Create(ctx, row); err != nil {
		if orm.IsDuplicatedKey(err) {
			return nil, reason.ErrDB.WithMsg("stream 重复，请勿重复添加")
		}
		return nil, reason.ErrDB.Withf("Create err[%s]", err.Error())
	}
	return row, nil
}

func (c Core) UpdateStreamPush(ctx context.Context, in *EditStreamPushInput, id string) (*StreamPush, error) {
	return records.Edit(ctx, c.store.StreamPush(), id, records.Apply[StreamPush](ctx, in))
}

func (c Core) DeleteStreamPush(ctx context.Context, id string) (*StreamPush, error) {
	return records.Remove(ctx, c.store.StreamPush(), id)
}

type PublishInput struct {
	App           string
	Stream        string
	MediaServerID string
	Sign          string
	Secret        string
	Session       string
}

func (c Core) Publish(ctx context.Context, in PublishInput) error {
	current, err := c.GetStreamPushByAppStream(ctx, in.App, in.Stream)
	if err != nil {
		return err
	}
	if !current.IsAuthDisabled && hook.MD5(in.Session+in.Secret) != in.Sign {
		slog.InfoContext(ctx, "推流鉴权失败")
		return fmt.Errorf("Unauthorized, rtmp secret error, got[%s]", in.Sign)
	}
	return c.store.StreamPush().Update(ctx, new(StreamPush), func(row *StreamPush) {
		row.MediaServerID, row.Session = in.MediaServerID, in.Session
		row.Status, row.PushedAt = StatusPushing, new(orm.Now())
	}, orm.Where("id=?", current.ID))
}

func (c Core) UnPublish(ctx context.Context, app, stream string) error {
	match := orm.Where("app = ? AND stream=?", app, stream)
	return c.store.StreamPush().Update(ctx, new(StreamPush), func(row *StreamPush) {
		row.Session = ""
		row.Status, row.StoppedAt = StatusStopped, new(orm.Now())
	}, match)
}

type OnPlayInput struct{ App, Stream, Session string }

func (c Core) OnPlay(ctx context.Context, in OnPlayInput) error {
	current, err := c.GetStreamPushByAppStream(ctx, in.App, in.Stream)
	if err != nil {
		return err
	}
	if current.IsAuthDisabled || current.Session == in.Session {
		return nil
	}
	slog.InfoContext(ctx, "拉流鉴权失败")
	return fmt.Errorf("Unauthorized, session error, got[%s]", in.Session)
}
