package notify

import (
	"slices"
	"testing"
)

func TestNotificationHandlers(t *testing.T) {
	var received []string
	defer SetWarnFunc(nil)
	defer SetIPCWarnFunc(nil)
	defer SetIPCInfoFunc(nil)
	Warn("ignored")
	SetWarnFunc(func(s string) { received = append(received, s) })
	SetIPCWarnFunc(func(s, id, name string) { received = append(received, "warn "+s+id+name) })
	SetIPCInfoFunc(func(s, id, name string) { received = append(received, "info "+s+id+name) })
	Warn("global")
	IPCWarn("w", "1", "x")
	IPCInfo("i", "2", "y")
	SetWarnFunc(nil)
	Warn("ignored")
	if !slices.Equal(received, []string{"global", "warn w1x", "info i2y"}) {
		t.Fatal(received)
	}
}
