package eventcache

import (
	"context"
	"fmt"

	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

var _ event.EventStorer = (*Event)(nil)

type Event struct{ records.Cached[event.Event] }

// CreateIdempotent 透传底层数据库原子去重能力；不支持时退化为普通创建。
func (c *Event) CreateIdempotent(ctx context.Context, model *event.Event) (bool, error) {
	store := c.History
	if idempotent, ok := store.(interface {
		CreateIdempotent(context.Context, *event.Event) (bool, error)
	}); ok {
		created, err := idempotent.CreateIdempotent(ctx, model)
		if err != nil {
			return false, err
		}
		c.Publish(ctx, model)
		return created, nil
	}
	if err := c.Create(ctx, model); err != nil {
		return false, err
	}
	return true, nil
}

func (c *Event) CreateAlarm(ctx context.Context, model *event.Event, occurrence string) (bool, error) {
	store, ok := c.History.(interface {
		CreateAlarm(context.Context, *event.Event, string) (bool, error)
	})
	if !ok {
		return false, fmt.Errorf("报警存储不支持原子聚合")
	}
	created, err := store.CreateAlarm(ctx, model, occurrence)
	if err == nil {
		c.Publish(ctx, model)
	}
	return created, err
}

// 旧事件缓存的事务编辑入口从未执行写入，保留其兼容行为。
func (*Event) UpdateWithSession(*gorm.DB, *event.Event, func(*event.Event) error, ...orm.QueryOption) error {
	return nil
}
