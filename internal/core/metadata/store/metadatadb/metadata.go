package metadatadb

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/metadata"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

var _ metadata.MetadataStorer = Metadata{}

type rows = dbstore.Table[metadata.Metadata]
type Metadata struct{ rows }

func NewMetadata(db *gorm.DB) Metadata { return Metadata{rows: dbstore.New[metadata.Metadata](db)} }

func (d Metadata) Count(ctx context.Context, filters ...orm.QueryOption) (int64, error) {
	return orm.CountWithContext[metadata.Metadata](ctx, dbstore.Handle(d.rows), filters...)
}
