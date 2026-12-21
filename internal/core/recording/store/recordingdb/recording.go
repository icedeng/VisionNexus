package recordingdb

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var _ recording.RecordingStorer = Recording{}

type rows = dbstore.Table[recording.Recording]
type Recording struct{ rows }

func NewRecording(db *gorm.DB) Recording {
	return Recording{rows: dbstore.New[recording.Recording](db)}
}

// Create implements recording.RecordingStorer.
func (d Recording) Create(ctx context.Context, model *recording.Recording) error {
	if model.FileKey == nil {
		return dbstore.Handle(d.rows).WithContext(ctx).Create(model).Error
	}
	result := dbstore.Handle(d.rows).WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "file_key"}}, DoNothing: true}).Create(model)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		var existing recording.Recording
		if err := dbstore.Handle(d.rows).WithContext(ctx).Where("file_key = ?", *model.FileKey).First(&existing).Error; err != nil {
			return err
		}
		*model = existing
		return nil
	}
	return nil
}

// Count implements recording.RecordingStorer.
func (d Recording) Count(ctx context.Context, opts ...orm.QueryOption) (int64, error) {
	return orm.CountWithContext[recording.Recording](ctx, dbstore.Handle(d.rows), opts...)
}
