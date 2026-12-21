package config

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
)

type ConfigStorer interface {
	records.Store[Config]
	FirstOrCreate(*Config) error
}

func (c Core) ListConfigs(ctx context.Context, in *FindConfigInput) ([]*Config, int64, error) {
	return records.Page(ctx, c.store.Config(), in)
}

func (c Core) GetConfig(ctx context.Context, id int) (*Config, error) {
	return records.One(ctx, c.store.Config(), orm.Where("id=?", id))
}

func (c Core) CreateConfig(ctx context.Context, in *AddConfigInput) (*Config, error) {
	row := new(Config)
	records.Apply[Config](ctx, in)(row)

	if err := c.store.Config().Create(ctx, row); err != nil {
		return nil, reason.ErrDB.Withf("Create err[%s]", err.Error())
	}
	return row, nil
}

func (c Core) UpdateConfig(ctx context.Context, in *EditConfigInput, id int) (*Config, error) {
	return records.Edit(ctx, c.store.Config(), id, records.Apply[Config](ctx, in))
}

func (c Core) DeleteConfig(ctx context.Context, id int) (*Config, error) {
	return records.Remove(ctx, c.store.Config(), id)
}
