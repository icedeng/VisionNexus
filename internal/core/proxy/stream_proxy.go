package proxy

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/bz"
	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

type StreamProxyStorer interface{ records.Store[StreamProxy] }

func (c *Core) ListStreamProxys(ctx context.Context, in *FindStreamProxyInput) ([]*StreamProxy, int64, error) {
	return records.Page(ctx, c.store.StreamProxy(), in, orm.OrderBy("created_at desc"))
}

func (c *Core) GetStreamProxy(ctx context.Context, id string) (*StreamProxy, error) {
	return records.One(ctx, c.store.StreamProxy(), orm.Where("id=?", id))
}

func (c *Core) GetStreamProxyByAppStream(ctx context.Context, app, stream string) (*StreamProxy, error) {
	return records.One(ctx, c.store.StreamProxy(), orm.Where("app=? AND stream=?", app, stream))
}

func (c *Core) CreateStreamProxy(ctx context.Context, in *AddStreamProxyInput) (*StreamProxy, error) {
	row := new(StreamProxy)
	records.Apply[StreamProxy](ctx, in)(row)
	row.ID = c.uniqueID.UniqueID(bz.IDPrefixRTSP)
	row.App, row.Stream = "live", row.ID
	if err := c.store.StreamProxy().Create(ctx, row); err != nil {
		if orm.IsDuplicatedKey(err) {
			return nil, reason.ErrDB.WithMsg("stream 重复，请勿重复添加")
		}
		return nil, reason.ErrDB.Withf("Create err[%s]", err.Error())
	}
	return row, nil
}

func (c *Core) UpdateStreamProxy(ctx context.Context, in *EditStreamProxyInput, id string) (*StreamProxy, error) {
	return records.Edit(ctx, c.store.StreamProxy(), id, records.Apply[StreamProxy](ctx, in))
}

func (c *Core) DeleteStreamProxy(ctx context.Context, id string) (*StreamProxy, error) {
	return records.Remove(ctx, c.store.StreamProxy(), id)
}

func (c *Core) UpdateStreamProxyKey(ctx context.Context, streamKey, id string) (*StreamProxy, error) {
	return records.Edit(ctx, c.store.StreamProxy(), id, func(row *StreamProxy) { row.StreamKey = streamKey })
}
