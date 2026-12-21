package configdb

import (
	"github.com/icedeng/VisionNexus/internal/core/config"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ config.ConfigStorer = Config{}

type rows = dbstore.Table[config.Config]
type Config struct{ rows }

func NewConfig(db *gorm.DB) Config { return Config{rows: dbstore.New[config.Config](db)} }

func (d Config) FirstOrCreate(value *config.Config) error {
	return dbstore.Handle(d.rows).FirstOrCreate(value).Error
}
