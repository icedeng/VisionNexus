package controller

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/gateway/internal/config"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/gateway/internal/lease"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/gateway/internal/state"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/localstatus"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/transport"
)

func testController(t *testing.T) *Controller {
	t.Helper()
	c := config.Config{GatewayID: "b1", PublicIP: "203.0.113.1", MediaPortRange: "30000-30199", TLSCertFile: "cert", TLSKeyFile: "key", ClientCAFile: "ca", Platform: config.Platform{ID: "a", ClientCertificateCN: "a"}}
	c.Defaults()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	s, e := state.Open(dir, c.GatewayID, c.Platform.ID)
	if e != nil {
		t.Fatal(e)
	}
	v, e := New(context.Background(), c, s)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { v.Close(); s.Close() })
	return v
}
func TestLocalStatusUsesAppliedPortsWithoutOwner(t *testing.T) {
	c := testController(t)
	c.config.LocalStatusDir = t.TempDir()
	c.config.Listen = ":8443"
	c.config.TaskListen = ":9443"
	c.effective.MediaPortEnd = 30099
	c.revision = "2"
	if err := c.writeLocalStatus(time.Now()); err != nil {
		t.Fatal(err)
	}
	s, err := localstatus.Read(c.config.LocalStatusDir)
	if err != nil || s.OwnerConnected || s.PlatformID != "a" || s.GatewayID != "b1" ||
		s.ConfigRevision != "2" || s.MediaPortEnd != 30099 || s.WSSPort != 8443 || s.TaskPort != 9443 {
		t.Fatalf("unexpected gateway status: %+v, %v", s, err)
	}
}

func TestConfigPrepareApplyAndIdempotency(t *testing.T) {
	c := testController(t)
	next := c.effective
	next.MaxMediaSessions = 20
	hash, e := protocol.ConfigHash(next)
	if e != nil {
		t.Fatal(e)
	}
	owner := lease.Owner{PlatformID: "a", Generation: uuid.NewString(), Epoch: "1", OwnerEpoch: "1", Fingerprint: "cert"}
	request := protocol.ConfigPrepare{OperationID: uuid.NewString(), ExpectedRevision: "0", DesiredRevision: "1", Config: next, ConfigSHA256: hash}
	in := transport.Incoming{Envelope: protocol.Envelope{Type: "config.prepare"}, Payload: &request}
	result, failure := c.executeIdempotent(context.Background(), owner, in)
	if failure != nil {
		t.Fatal(failure)
	}
	prepared := result.(protocol.ConfigPrepared)
	again, failure := c.executeIdempotent(context.Background(), owner, in)
	if failure != nil || again.(protocol.ConfigPrepared).PrepareID != prepared.PrepareID {
		t.Fatal("prepare allocated duplicate ticket")
	}
	changed := request
	changed.Config.MaxMediaSessions = 21
	changed.ConfigSHA256, _ = protocol.ConfigHash(changed.Config)
	in.Payload = &changed
	if _, failure = c.executeIdempotent(context.Background(), owner, in); failure == nil || failure.Code != protocol.IdempotencyConflict {
		t.Fatal("same operation accepted different config")
	}
	applied, e := c.apply(protocol.ConfigApply{OperationID: uuid.NewString(), PrepareID: prepared.PrepareID, DesiredRevision: "1", ConfigSHA256: hash})
	if e != nil || !applied.Applied {
		t.Fatal(e)
	}
	if c.store.Snapshot().AppliedRevision != "1" {
		t.Fatal("applied config not persisted")
	}
	if _, e = c.apply(protocol.ConfigApply{OperationID: uuid.NewString(), PrepareID: prepared.PrepareID, DesiredRevision: "1", ConfigSHA256: hash}); e != nil {
		t.Fatal("same version/hash retry rejected", e)
	}
	if _, e = c.prepare(request); e == nil {
		t.Fatal("stale expected version accepted")
	}
	rollback := request
	rollback.ExpectedRevision = "1"
	rollback.DesiredRevision = "0"
	if protocol.Validate(&rollback) == nil {
		t.Fatal("revision rollback accepted")
	}
	if len(c.Capabilities()) == 0 {
		t.Fatal("missing actual capabilities")
	}
}
func TestExpiredPreparationDoesNotChangeConfig(t *testing.T) {
	c := testController(t)
	next := c.effective
	next.MaxMediaSessions = 10
	hash, _ := protocol.ConfigHash(next)
	p, e := c.prepare(protocol.ConfigPrepare{OperationID: uuid.NewString(), ExpectedRevision: "0", DesiredRevision: "1", Config: next, ConfigSHA256: hash})
	if e != nil {
		t.Fatal(e)
	}
	c.mu.Lock()
	v := c.prepared[p.PrepareID]
	v.expires = time.Now().Add(-time.Second)
	c.prepared[p.PrepareID] = v
	c.mu.Unlock()
	if _, e = c.apply(protocol.ConfigApply{OperationID: uuid.NewString(), PrepareID: p.PrepareID, DesiredRevision: "1", ConfigSHA256: hash}); e == nil {
		t.Fatal("expired prepare applied")
	}
	if c.revision != "0" || c.store.Snapshot().AppliedConfig != nil {
		t.Fatal("failed apply modified config")
	}
}
func TestHelloSampleRemainsStrict(t *testing.T) {
	data := protocol.Payload(protocol.Hello{ClientInstanceID: uuid.NewString(), SupportedVersions: []int{1}, RequiredCapabilities: []string{}, LastAppliedRevision: "0"})
	var decoded protocol.Hello
	if e := protocol.DecodeStrict(json.RawMessage(data), &decoded); e != nil {
		t.Fatal(e)
	}
}

func TestRestartClosesUncommittedReceiptsWithoutInventingSuccess(t *testing.T) {
	original := testController(t)
	pending := state.TransferResult{Ref: protocol.ResourceRef{ResourceType: "transfer", ID: uuid.NewString(), Generation: uuid.NewString(), ConnectionEpoch: "1"}, PlatformID: "a", TaskID: uuid.NewString(), TransferID: uuid.NewString(), Received: "8", Sent: "0", Phase: "waiting_commit", State: "receiving", CleanupReserve: "reserved", ExpiresAt: time.Now().Add(time.Hour)}
	committed := pending
	committed.TaskID = uuid.NewString()
	committed.TransferID = uuid.NewString()
	committed.Committed = true
	committed.Phase = "completed"
	committed.State = "closed"
	if err := original.store.Update(func(d *state.Data) error { d.Transfers = []state.TransferResult{pending, committed}; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(t.Context(), original.config, original.store)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if restarted.generation == original.generation {
		t.Fatal("restart reused generation")
	}
	receipts := original.store.Snapshot().Transfers
	if len(receipts) != 2 || receipts[0].Committed || receipts[0].State != "closed" || receipts[0].Phase != "failed" || !receipts[1].Committed || receipts[1].Phase != "completed" || receipts[0].CleanupReserve != "" {
		t.Fatalf("invalid recovered receipts: %+v", receipts)
	}
}

func TestExtensionCapabilitiesRemainCompatibleWithOldA(t *testing.T) {
	c := testController(t)
	if slices.Contains(c.Probe(protocol.MaintenanceCapability).Capabilities, protocol.MaintenanceCapability) {
		t.Fatal("未启用维护通道时不能声明可升级")
	}
	c.config.MaintenanceEnabled = true
	old := c.Probe()
	for _, cap := range protocol.ExtensionCapabilities {
		if slices.Contains(old.Capabilities, cap) {
			t.Fatal("旧 A 收到未知能力", cap)
		}
	}
	current := c.Probe(strings.Join(protocol.ExtensionCapabilities, ","))
	for _, cap := range protocol.ExtensionCapabilities {
		if !slices.Contains(current.Capabilities, cap) {
			t.Fatal("新 A 未协商到扩展能力", cap)
		}
	}
}

func TestMaintenanceSurvivesGatewayRestart(t *testing.T) {
	c := testController(t)
	p := protocol.MaintenancePlan{PlanID: "test", InstanceID: "gw", GatewayID: "b1", OwnerID: "a", TargetVersion: "v1.1.0", SHA256: strings.Repeat("f", 64), Revision: string(c.revision), Nonce: uuid.NewString()}
	c.config.MaintenanceEnabled = true
	if e := c.saveMaintenance(protocol.MaintenanceState{Plan: &p, Phase: "switching"}); e != nil {
		t.Fatal(e)
	}
	restarted, e := New(t.Context(), c.config, c.store)
	if e != nil {
		t.Fatal(e)
	}
	defer restarted.Close()
	if !restarted.draining || restarted.maintenanceStatus().State.Phase != "switching" {
		t.Fatal("maintenance was lost on restart")
	}
	if _, err := restarted.execute(t.Context(), lease.Owner{}, transport.Incoming{Payload: &protocol.Resume{ConfigRevision: c.revision}}); err == nil {
		t.Fatal("ordinary resume bypassed frozen maintenance")
	}
	if _, err := restarted.maintenanceLocal(protocol.LocalMaintenance{Action: "resume", Plan: &p}); err == nil {
		t.Fatal("unverified candidate resumed")
	}
}

func TestMaintenanceReservationAndDrainGates(t *testing.T) {
	c := testController(t)
	c.config.MaintenanceEnabled = true
	c.ready, c.maintenanceNegotiated, c.peer = true, true, &transport.Peer{}
	defer func() { c.peer = nil }()
	c.owner.Epoch = "1"
	c.ownerVersion = "v1.0.1"
	p := protocol.MaintenancePlan{PlanID: "first", InstanceID: "gw", GatewayID: "b1", OwnerID: "a", TargetVersion: "v1.1.0", SHA256: strings.Repeat("f", 64), Revision: string(c.revision), Nonce: uuid.NewString(), NotBefore: time.Now().Add(time.Hour).Unix(), WindowEnd: time.Now().Add(2 * time.Hour).Unix()}
	local := func(action string, allow bool) {
		t.Helper()
		if _, e := c.maintenanceLocal(protocol.LocalMaintenance{Action: action, Plan: &p}); (e == nil) != allow {
			t.Fatalf("%s allow=%t: %v", action, allow, e)
		}
	}
	grant := func(phase string, allow bool) {
		t.Helper()
		g := protocol.MaintenanceGrant{Plan: p, Generation: c.generation, Epoch: "1", OwnerVersion: c.ownerVersion, Phase: phase, Expires: p.WindowEnd, Signature: "checked-by-host"}
		if _, e := c.maintenanceRemote(protocol.MaintenanceQuery{OwnerVersion: c.ownerVersion, Grant: &g}); (e == nil) != allow {
			t.Fatalf("%s allow=%t: %v", phase, allow, e)
		}
	}
	local("request", true)
	p.PlanID = "other"
	local("request", false)
	p.PlanID = "first"
	grant("approved", true)
	local("begin", false)
	local("cancel", true)
	p.NotBefore, p.Nonce = time.Now().Add(-time.Minute).Unix(), uuid.NewString()
	local("request", true)
	grant("approved", true)
	c.owner.Epoch = "2"
	local("begin", false)
	c.owner.Epoch = "1"
	local("begin", true)
	if e := c.store.Update(func(d *state.Data) error { d.Ports["30001"] = time.Now().Add(time.Minute); return nil }); e != nil {
		t.Fatal(e)
	}
	grant("ready", false)
	if e := c.store.Update(func(d *state.Data) error { delete(d.Ports, "30001"); return nil }); e != nil {
		t.Fatal(e)
	}
	grant("ready", true)
	local("commit", true)
	c.generation = uuid.NewString()
	grant("verifying", true)
	local("resume", true)
	local("abort", false)
	grant("recovering", true)
	grant("restored", true)
	if c.draining {
		t.Fatal("maintenance did not resume")
	}
}
