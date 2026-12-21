package proxydb

import (
	"github.com/icedeng/VisionNexus/internal/core/proxy"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ proxy.StreamProxyStorer = StreamProxy{}

type rows = dbstore.Table[proxy.StreamProxy]
type StreamProxy struct{ rows }

func NewStreamProxy(db *gorm.DB) StreamProxy {
	return StreamProxy{rows: dbstore.New[proxy.StreamProxy](db)}
}
