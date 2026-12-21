package eventdb

import (
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ event.Storer = DB{}

// DB Related business namespaces
type DB struct {
	db *gorm.DB
}

// NewDB instance object
func NewDB(db *gorm.DB) DB {
	return DB{db: db}
}

// Event Get business instance
func (d DB) Event() event.EventStorer {
	return Event(d)
}

func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(event.Event), new(event.Policy), new(event.Action), new(event.EvidenceTask), new(event.AlarmReport), new(event.MediaCleanupTask))
	return d
}
