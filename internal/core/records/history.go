package records

import (
	"context"

	"github.com/ixugo/goddd/pkg/conc"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
)

// History 为事件和录像提供历史记录及事务接口。
type History[T any] interface {
	Store[T]
	Count(context.Context, ...orm.QueryOption) (int64, error)
	Session(context.Context, ...func(*gorm.DB) error) error
	UpdateWithSession(*gorm.DB, *T, func(*T) error, ...orm.QueryOption) error
}

// HistoryPage 保留历史查询的错误信息及空结果的 JSON 数组语义。
func HistoryPage[T any](ctx context.Context, store History[T], page orm.Pager, filters ...orm.QueryOption) ([]*T, int64, error) {
	rows := make([]*T, 0, page.Limit())
	count, err := store.List(ctx, &rows, page, filters...)
	if err == nil {
		return rows, count, nil
	}
	return nil, 0, reason.ErrDB.Withf("Find in[%+v] err[%s]", page, err.Error())
}

// ByID 保留查询前的模型主键，供实现了缓存的存储使用。
func ByID[T any](ctx context.Context, store Reader[T], id int64, row *T) (*T, error) {
	err := store.Get(ctx, row, orm.Where("id=?", id))
	if err == nil {
		return row, nil
	}
	if orm.IsErrRecordNotFound(err) {
		return nil, reason.ErrNotFound.Withf("Get id[%v] err[%s]", id, err.Error())
	}
	return nil, reason.ErrDB.Withf("Get id[%v] err[%s]", id, err.Error())
}

// Cached 不参与事务内的缓存更新。只有独立写操作成功后才发布结果。
type Cached[T any] struct {
	History[T]
	cache  conc.Cacher
	prefix string
	key    func(*T) string
}

func WithCache[T any](backend History[T], cache conc.Cacher, prefix string, key func(*T) string) Cached[T] {
	return Cached[T]{History: backend, cache: cache, prefix: prefix, key: key}
}
func (c Cached[T]) Get(ctx context.Context, row *T, where ...orm.QueryOption) error {
	id := c.key(row)
	if id != "" && c.cache.Get(ctx, c.prefix+id, row) == nil {
		return nil
	}
	err := c.History.Get(ctx, row, where...)
	if err == nil {
		c.cache.SetNX(ctx, c.prefix+c.key(row), row)
	}
	return err
}
func (c Cached[T]) Publish(ctx context.Context, row *T) { c.cache.Set(ctx, c.prefix+c.key(row), row) }
func (c Cached[T]) Create(ctx context.Context, row *T) error {
	err := c.History.Create(ctx, row)
	if err == nil {
		c.Publish(ctx, row)
	}
	return err
}
func (c Cached[T]) Update(ctx context.Context, row *T, apply func(*T), where ...orm.QueryOption) error {
	err := c.History.Update(ctx, row, apply, where...)
	if err == nil {
		c.Publish(ctx, row)
	}
	return err
}
func (c Cached[T]) Delete(ctx context.Context, row *T, where ...orm.QueryOption) error {
	err := c.History.Delete(ctx, row, where...)
	if err == nil {
		c.cache.Del(ctx, c.prefix+c.key(row))
	}
	return err
}
