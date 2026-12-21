package pushdb

import (
	"github.com/icedeng/VisionNexus/internal/core/push"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ push.Storer = DB{}

type DB struct{ db *gorm.DB }

func NewDB(db *gorm.DB) DB                     { return DB{db: db} }
func (d DB) StreamPush() push.StreamPushStorer { return NewStreamPush(d.db) }
func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(push.StreamPush))
	return d
}
