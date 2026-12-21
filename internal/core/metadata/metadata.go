package metadata

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/reason"
	"gorm.io/gorm"
)

type MetadataStorer interface {
	records.Store[Metadata]
	Count(context.Context, ...orm.QueryOption) (int64, error)

	Session(context.Context, ...func(*gorm.DB) error) error
	UpdateWithSession(*gorm.DB, *Metadata, func(b *Metadata) error, ...orm.QueryOption) error
}

func (c Core) GetMetadata(ctx context.Context, id string) (*Metadata, error) {
	item := &Metadata{ID: id}
	err := c.store.Metadata().Get(ctx, item, orm.Where("id=?", id))
	if err == nil {
		return item, nil
	}
	if orm.IsErrRecordNotFound(err) {
		return nil, reason.ErrNotFound.Withf("Get id[%v] err[%s]", id, err.Error())
	}
	return nil, reason.ErrDB.Withf("Get id[%v] err[%s]", id, err.Error())
}

func (c Core) CreateMetadata(ctx context.Context, in *AddMetadataInput) (*Metadata, error) {
	item := new(Metadata)
	records.Apply[Metadata](ctx, in)(item)
	if err := c.store.Metadata().Create(ctx, item); err != nil {
		if orm.IsDuplicatedKey(err) {
			return nil, reason.ErrBadRequest.WithMsg("数据重复").Withf("key[%s]", in.ID)
		}
		return nil, reason.ErrDB.Withf("Create err[%s]", err.Error())
	}
	return item, nil
}

func (c Core) update(ctx context.Context, id string, apply func(*Metadata)) (*Metadata, error) {
	item := new(Metadata)
	err := c.store.Metadata().Update(ctx, item, apply, orm.Where("id=?", id))
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (c Core) UpdateMetadata(ctx context.Context, in *EditMetadataInput, id string) (*Metadata, error) {
	saved, err := c.update(ctx, id, func(row *Metadata) { row.Ext, row.LastUpdatedBy = in.Ext, in.LastUpdatedBy })
	if err != nil {
		return nil, reason.ErrDB.Withf("Edit id[%v] err[%s]", id, err.Error())
	}
	return saved, nil
}

// 仅在缺少该记录时创建，不能把事务错误当成新建请求。
func (c Core) SaveMetadata(ctx context.Context, in *SaveMetadataInput, id string) (*Metadata, error) {
	saved, err := c.update(ctx, id, func(row *Metadata) { row.Ext, row.LastUpdatedBy = in.Ext, in.LastUpdatedBy })
	switch {
	case err == nil:
		return saved, nil
	case orm.IsErrRecordNotFound(err):
		return c.CreateMetadata(ctx, &AddMetadataInput{ID: id, Ext: in.Ext, CreatedBy: in.CreatedBy, LastUpdatedBy: in.LastUpdatedBy})
	default:
		return nil, reason.ErrDB.Withf("Edit id[%v] err[%s]", id, err.Error())
	}
}
