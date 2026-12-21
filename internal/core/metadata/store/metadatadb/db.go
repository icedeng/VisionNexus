package metadatadb

import (
	"github.com/icedeng/VisionNexus/internal/core/metadata"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ metadata.Storer = DB{}

type DB struct{ db *gorm.DB }

func NewDB(db *gorm.DB) DB                     { return DB{db: db} }
func (d DB) Metadata() metadata.MetadataStorer { return NewMetadata(d.db) }
func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(metadata.Metadata))
	return d
}
