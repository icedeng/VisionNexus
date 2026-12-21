package eventcache

import (
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/records"
	"github.com/ixugo/goddd/pkg/conc"
)

var _ event.Storer = (*Cache)(nil)

type Cache struct {
	source  event.Storer
	entries conc.Cacher
}

func NewCache(store event.Storer, cache conc.Cacher) *Cache {
	return &Cache{source: store, entries: cache}
}
func (c *Cache) Event() event.EventStorer {
	layer := records.WithCache(c.source.Event(), c.entries, "EVENT:", (*event.Event).CacheKey)
	return &Event{Cached: layer}
}
