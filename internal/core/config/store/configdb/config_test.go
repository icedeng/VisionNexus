package configdb

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/data/dbtest"
)

func TestConfigGet(t *testing.T) {
	db, expect := dbtest.Open(t)
	result := dbtest.Lookup(t, expect, "configs", NewConfig(db).Get)
	if result.ID != "jack" {
		t.Errorf("返回的主键为 %q", result.ID)
	}
}
