// Package records 处理管理接口共用的分页、主键操作和错误映射。
package records

import (
	"context"
	"log/slog"

	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
	"github.com/jinzhu/copier"
)

type Reader[T any] interface {
	Get(context.Context, *T, ...orm.QueryOption) error
}

type Store[T any] interface {
	Reader[T]
	List(context.Context, *[]*T, orm.Pager, ...orm.QueryOption) (int64, error)
	Create(context.Context, *T) error
	Update(context.Context, *T, func(*T), ...orm.QueryOption) error
	Delete(context.Context, *T, ...orm.QueryOption) error
}

func Page[T any](ctx context.Context, store Store[T], page orm.Pager, filters ...orm.QueryOption) ([]*T, int64, error) {
	rows := []*T{}
	n, err := store.List(ctx, &rows, page, filters...)
	if err != nil {
		return nil, 0, reason.ErrDB.Withf("List err[%s]", err.Error())
	}
	return rows, n, nil
}

func One[T any](ctx context.Context, store Reader[T], filter orm.QueryOption) (*T, error) {
	row := new(T)
	err := store.Get(ctx, row, filter)
	if err == nil {
		return row, nil
	}
	if orm.IsErrRecordNotFound(err) {
		return nil, reason.ErrNotFound.Withf("Get err[%s]", err.Error())
	}
	return nil, reason.ErrDB.Withf("Get err[%s]", err.Error())
}

// 保留各表输入与模型的同名字段映射，包括编辑时传入的零值。
func Apply[T any](ctx context.Context, input any) func(*T) {
	return func(row *T) {
		if err := copier.Copy(row, input); err != nil {
			slog.ErrorContext(ctx, "Copy", "err", err)
		}
	}
}

func Edit[T any](ctx context.Context, store Store[T], id any, apply func(*T)) (*T, error) {
	row := new(T)
	err := store.Update(ctx, row, apply, orm.Where("id=?", id))
	if err != nil {
		return nil, reason.ErrDB.Withf("Update err[%s]", err.Error())
	}
	return row, nil
}

func Remove[T any](ctx context.Context, store Store[T], id any) (*T, error) {
	row := new(T)
	err := store.Delete(ctx, row, orm.Where("id=?", id))
	if err != nil {
		return nil, reason.ErrDB.Withf("Delete err[%s]", err.Error())
	}
	return row, nil
}
