package pushdb

import (
	"github.com/icedeng/VisionNexus/internal/core/push"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ push.StreamPushStorer = StreamPush{}

type rows = dbstore.Table[push.StreamPush]
type StreamPush struct{ rows }

func NewStreamPush(db *gorm.DB) StreamPush { return StreamPush{rows: dbstore.New[push.StreamPush](db)} }
