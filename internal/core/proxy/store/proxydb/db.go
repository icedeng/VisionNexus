package proxydb

import (
	"github.com/icedeng/VisionNexus/internal/core/proxy"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ proxy.Storer = DB{}

type DB struct{ db *gorm.DB }

func NewDB(db *gorm.DB) DB                        { return DB{db: db} }
func (d DB) StreamProxy() proxy.StreamProxyStorer { return NewStreamProxy(d.db) }
func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(proxy.StreamProxy))
	return d
}
