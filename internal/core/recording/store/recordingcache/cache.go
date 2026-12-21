package recordingcache

import (
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/conc"
)

var _ recording.Storer = (*Cache)(nil)

type Cache struct {
	source  recording.Storer
	entries conc.Cacher
}

func NewCache(store recording.Storer, cache conc.Cacher) *Cache {
	return &Cache{source: store, entries: cache}
}
func (c *Cache) Recording() recording.RecordingStorer {
	layer := records.WithCache(c.source.Recording(), c.entries, "RECORDING:", (*recording.Recording).CacheKey)
	return &Recording{Cached: layer}
}
