package recordingdb

import (
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ recording.Storer = DB{}

// DB Related business namespaces
type DB struct {
	db *gorm.DB
}

// NewDB instance object
func NewDB(db *gorm.DB) DB {
	return DB{db: db}
}

// Recording Get business instance
func (d DB) Recording() recording.RecordingStorer {
	return NewRecording(d.db)
}

func (d DB) AutoMigrate(enabled bool) DB {
	dbstore.Migrate(d.db, enabled, new(recording.Recording))
	return d
}
