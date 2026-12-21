package proxydb

import (
	"testing"

	"github.com/icedeng/VisionNexus/internal/data/dbtest"
)

func TestStreamProxyGet(t *testing.T) {
	db, expect := dbtest.Open(t)
	result := dbtest.Lookup(t, expect, "stream_proxys", NewStreamProxy(db).Get)
	if result.ID != "jack" {
		t.Errorf("返回的主键为 %q", result.ID)
	}
}
