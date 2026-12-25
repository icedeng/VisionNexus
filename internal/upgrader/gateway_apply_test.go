package upgrader

import (
	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayRecoveryPointIdentity(t *testing.T) {
	src, base := t.TempDir(), t.TempDir()
	p := protocol.MaintenancePlan{PlanID: "plan-1", GatewayID: "b", OwnerID: "a", InstanceID: "gw", SHA256: strings.Repeat("b", 64), Nonce: uuid.NewString(), Revision: "5", TargetVersion: "v1.0.2"}
	state := map[string]any{"version": 1, "platform_id": "a", "gateway_id": "b", "applied_revision": "5", "maintenance": protocol.MaintenanceState{Plan: &p, Phase: "switching"}}
	if e := atomicJSON(filepath.Join(src, "state.json"), state); e != nil {
		t.Fatal(e)
	}
	dest := filepath.Join(base, "backup")
	if e := gatewayStateBackup(src, dest, p); e != nil {
		t.Fatal(e)
	}
	other := p
	other.Nonce = uuid.NewString()
	if gatewayRecoverable(dest, other) {
		t.Fatal("foreign recovery point accepted")
	}
	state["version"] = 2
	if e := atomicJSON(filepath.Join(src, "state.json"), state); e != nil {
		t.Fatal(e)
	}
	if gatewayRecoverable(src, p) {
		t.Fatal("unknown state schema accepted")
	}
	if e := os.Symlink(dest, filepath.Join(src, "other")); e == nil {
		state["version"] = 1
		_ = atomicJSON(filepath.Join(src, "state.json"), state)
		if gatewayStateBackup(src, filepath.Join(base, "unsafe"), p) == nil {
			t.Fatal("symlink in backup accepted")
		}
	}
}
