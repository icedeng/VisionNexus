package configdb

import (
	"github.com/icedeng/VisionNexus/internal/core/config"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ config.Storer = DB{}

type DB struct{ db *gorm.DB }

func NewDB(db *gorm.DB) DB               { return DB{db: db} }
func (d DB) Config() config.ConfigStorer { return NewConfig(d.db) }
func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(config.Config))
	return d
}
