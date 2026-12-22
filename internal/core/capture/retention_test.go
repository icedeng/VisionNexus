package capture

import (
	"errors"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestRetentionProtectsUnfinishedAndMissingStorage(t *testing.T) {
	svc := testService(t)
	ctx := t.Context()
	now := time.Now()
	save := func(id string, days int) *Record {
		row, err := svc.Complete(ctx, running(t, svc, id).ID, testPNG(t), "test")
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.db.Model(row).Update("captured_at", now.AddDate(0, 0, -days)).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	old := save("old", 20)
	middle := save("middle", 3)
	latest := save("latest", 1)
	pending := running(t, svc, "running")
	expect := func(row *Record, exists bool) {
		t.Helper()
		got, err := svc.Get(ctx, row.ID)
		if exists && (err != nil || got.State != row.State) || !exists && !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("%s expected present=%v, got %v err=%v", row.ID, exists, got, err)
		}
	}
	prune := func(rule Retention) {
		t.Helper()
		svc.SetRetention(rule)
		if err := svc.prune(ctx, rule, now); err != nil {
			t.Fatal(err)
		}
	}
	prune(Retention{})
	expect(old, true)
	prune(Retention{Days: 7})
	expect(old, false)
	expect(middle, true)
	path, _ := svc.Path(middle)
	if err := os.Truncate(path, 1<<20); err != nil {
		t.Fatal(err)
	}
	prune(Retention{MaxMiB: 1})
	expect(middle, false)
	expect(latest, true)
	expect(pending, true)
	if err := os.Rename(svc.root, svc.root+".offline"); err != nil {
		t.Fatal(err)
	}
	rule := Retention{Days: 1}
	svc.SetRetention(rule)
	if err := svc.prune(ctx, rule, now.AddDate(0, 0, 2)); err == nil {
		t.Fatal("expected missing storage error")
	}
	expect(latest, true)
}
