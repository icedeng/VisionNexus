// Package dbstore 统一单表存储的查询、更新和事务调用约定。
package dbstore

import (
	"context"

	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

// Table 保留 FindWithContext 的分页逻辑。各领域自行提供特殊写入和统计。
type Table[T any] struct{ db *gorm.DB }

func New[T any](db *gorm.DB) Table[T] { return Table[T]{db: db} }

// Handle 供领域内的专用查询复用同一个连接或事务。
func Handle[T any](table Table[T]) *gorm.DB { return table.db }

func (t Table[T]) List(ctx context.Context, rows *[]*T, page orm.Pager, filters ...orm.QueryOption) (int64, error) {
	return orm.FindWithContext(ctx, t.db, rows, page, filters...)
}
func (t Table[T]) Get(ctx context.Context, row *T, filters ...orm.QueryOption) error {
	return orm.FirstWithContext(ctx, t.db, row, filters...)
}
func (t Table[T]) Create(ctx context.Context, row *T) error {
	return t.db.WithContext(ctx).Create(row).Error
}
func (t Table[T]) Delete(ctx context.Context, row *T, filters ...orm.QueryOption) error {
	return orm.DeleteWithContext(ctx, t.db, row, filters...)
}
func (t Table[T]) Update(ctx context.Context, row *T, apply func(*T), filters ...orm.QueryOption) error {
	return orm.UpdateWithContext(ctx, t.db, row, apply, filters...)
}
func (t Table[T]) UpdateWithSession(tx *gorm.DB, row *T, apply func(*T) error, filters ...orm.QueryOption) error {
	return orm.UpdateWithSession(tx, row, apply, filters...)
}

func (t Table[T]) Session(ctx context.Context, steps ...func(*gorm.DB) error) error {
	return Transaction(ctx, t.db, steps...)
}

// Transaction 按调用顺序执行，首个错误返回给 GORM 回滚，后续步骤不能运行。
func Transaction(ctx context.Context, db *gorm.DB, steps ...func(*gorm.DB) error) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var failure error
		for _, step := range steps {
			failure = step(tx)
			if failure != nil {
				break
			}
		}
		return failure
	})
}

func Migrate(db *gorm.DB, enabled bool, models ...any) {
	if enabled {
		if err := db.AutoMigrate(models...); err != nil {
			panic(err)
		}
	}
}
