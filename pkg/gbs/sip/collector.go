package sip

import (
	"log/slog"
	"time"
)

// CollectorMsg 是一次分包回传，Total 为设备声明的总数。
type CollectorMsg[T any] struct {
	Key   string
	Data  *T
	Total int
}
type NoRepeatFn[T any] func(*T, *T) bool

// Content 只由 Start 的事件循环持有和修改。
type Content[T any] struct {
	entries  []*T
	expected int
	updated  time.Time
}

type Collector[T any] struct {
	open     chan string
	input    chan *CollectorMsg[T]
	same     NoRepeatFn[T]
	observer *Observer
}

func NewCollector[T any](same NoRepeatFn[T]) *Collector[T] {
	return &Collector[T]{same: same, observer: NewObserver(), open: make(chan string, 100), input: make(chan *CollectorMsg[T], 512)}
}

func (c *Collector[T]) Run(key string) {
	select {
	case c.open <- key:
	default:
	}
}
func (c *Collector[T]) Write(part *CollectorMsg[T]) { c.input <- part }
func (c *Collector[T]) Wait(key string)             { c.observer.DefaultRegister(key) }

func (c *Collector[T]) accept(batch *Content[T], part *CollectorMsg[T]) {
	if batch == nil {
		slog.Debug("key 不存在或已过期", "key", part.Key, "data", part.Data)
		return
	}
	for _, prior := range batch.entries {
		if c.same(prior, part.Data) {
			slog.Debug("catalog 发现重复数据", "key", part.Key, "data", part.Data)
			return
		}
	}
	batch.entries = append(batch.entries, part.Data)
	batch.expected, batch.updated = part.Total, time.Now()
}

func (b *Content[T]) ready() bool {
	complete := b.expected > 0 && len(b.entries) >= b.expected
	return complete || time.Since(b.updated) > 10*time.Second
}

func (c *Collector[T]) Start(save func(string, []*T)) {
	active := make(map[string]*Content[T])
	timer := time.NewTicker(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case key := <-c.open:
			active[key] = &Content[T]{entries: make([]*T, 0, 2), updated: time.Now()}
		case part := <-c.input:
			c.accept(active[part.Key], part)
		case <-timer.C:
			for key, batch := range active {
				if !batch.ready() {
					continue
				}
				save(key, batch.entries)
				c.observer.Notify(key)
				delete(active, key)
			}
		}
	}
}
