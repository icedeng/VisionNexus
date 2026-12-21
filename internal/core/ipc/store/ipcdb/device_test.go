package ipcdb

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/data/dbtest"
)

func TestDeviceGet(t *testing.T) {
	db, expect := dbtest.Open(t)
	result := dbtest.Lookup(t, expect, "devices", NewDevice(db).Get)
	if result.ID != "jack" {
		t.Errorf("返回的主键为 %q", result.ID)
	}
}
