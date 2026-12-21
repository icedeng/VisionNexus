package pushdb

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/data/dbtest"
)

func TestStreamPushGet(t *testing.T) {
	db, expect := dbtest.Open(t)
	result := dbtest.Lookup(t, expect, "stream_pushs", NewStreamPush(db).Get)
	if result.ID != "jack" {
		t.Errorf("返回的主键为 %q", result.ID)
	}
}
