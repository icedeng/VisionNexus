package smsdb

import (
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ sms.Storer = DB{}

type DB struct{ db *gorm.DB }

func NewDB(db *gorm.DB) DB                      { return DB{db: db} }
func (d DB) MediaServer() sms.MediaServerStorer { return NewMediaServer(d.db) }
func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(sms.MediaServer))
	return d
}
