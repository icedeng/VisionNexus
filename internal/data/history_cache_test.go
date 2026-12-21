package data_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/event/store/eventcache"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/recording/store/recordingcache"
	"github.com/ixugo/goddd/pkg/orm"
	"gorm.io/gorm"
)

type cacheLog struct {
	calls []string
	hit   bool
}

func (l *cacheLog) Get(_ context.Context, key string, _ any) error {
	l.calls = append(l.calls, "get "+key)
	if l.hit {
		return nil
	}
	return errors.New("miss")
}
func (l *cacheLog) Set(_ context.Context, key string, _ any) { l.calls = append(l.calls, "set "+key) }
func (l *cacheLog) SetNX(_ context.Context, key string, _ any) {
	l.calls = append(l.calls, "fill "+key)
}
func (l *cacheLog) Del(_ context.Context, key string) { l.calls = append(l.calls, "del "+key) }

type historyStore struct {
	events event.EventStorer
	videos recording.RecordingStorer
}

func (s historyStore) Event() event.EventStorer             { return s.events }
func (s historyStore) Recording() recording.RecordingStorer { return s.videos }

type cacheEventStore struct {
	event.EventStorer
	err error
}

func (s *cacheEventStore) Create(context.Context, *event.Event) error                  { return s.err }
func (s *cacheEventStore) Get(context.Context, *event.Event, ...orm.QueryOption) error { return s.err }
func (s *cacheEventStore) Delete(context.Context, *event.Event, ...orm.QueryOption) error {
	return s.err
}

type cacheVideoStore struct {
	recording.RecordingStorer
	err error
}

func (s cacheVideoStore) UpdateWithSession(*gorm.DB, *recording.Recording, func(*recording.Recording) error, ...orm.QueryOption) error {
	return s.err
}
func (s cacheVideoStore) Update(context.Context, *recording.Recording, func(*recording.Recording), ...orm.QueryOption) error {
	return s.err
}

func TestHistoryCacheCommitOrder(t *testing.T) {
	ctx := t.Context()
	miss := errors.New("store failure")
	events := &cacheEventStore{}
	videos := &cacheVideoStore{}
	store := historyStore{events, videos}
	log := new(cacheLog)
	ev := eventcache.NewCache(store, log).Event()
	video := recordingcache.NewCache(store, log).Recording()
	item := &event.Event{ID: 7}
	rec := &recording.Recording{ID: 7}
	if err := ev.Get(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := ev.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := video.Update(ctx, rec, nil); err != nil {
		t.Fatal(err)
	}
	events.err, videos.err = miss, miss
	log.hit = true
	if err := ev.Get(ctx, item); err != nil {
		t.Fatal("缓存命中仍回源", err)
	}
	if ev.Delete(ctx, item) != miss || ev.Create(ctx, item) != miss || video.Update(ctx, rec, nil) != miss {
		t.Fatal("未透传存储错误")
	}
	if ev.UpdateWithSession(nil, item, nil) != nil || video.UpdateWithSession(nil, rec, nil) != miss {
		t.Fatal("历史事务接口变化")
	}
	events.err = nil
	if err := ev.Delete(ctx, item); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(log.calls, []string{"get EVENT:7", "fill EVENT:7", "set EVENT:7", "set RECORDING:7", "get EVENT:7", "del EVENT:7"}) {
		t.Fatalf("缓存顺序 %v", log.calls)
	}
}
