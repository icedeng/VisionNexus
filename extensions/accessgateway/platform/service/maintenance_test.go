package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/core"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/migrations"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/platform/store"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type maintenanceHost struct {
	core.ManagementHost
	online int64
}

func (h *maintenanceHost) GatewayCounts(context.Context, string, core.RuntimeSnapshot) (core.Counts, error) {
	return core.Counts{DeviceOnline: h.online, ChannelOnline: h.online}, nil
}

type maintenanceRuntime struct {
	rotationRuntime
	state  protocol.MaintenanceStatus
	active bool
}

func (r *maintenanceRuntime) Call(ctx context.Context, id, method string, p any) (any, error) {
	switch method {
	case "gateway.maintenance":
		q := p.(protocol.MaintenanceQuery)
		if q.Grant != nil {
			r.state.State.Phase = q.Grant.Phase
			r.state.State.Grant = q.Grant
			if q.Grant.Phase == "recovering" {
				r.state.Draining = false
			}
		}
		copy := r.state
		return &copy, nil
	case "resources.list":
		if p.(protocol.ResourcesList).Cursor == nil {
			cursor := "flow"
			return &protocol.ResourcesResult{Items: []protocol.ResourceRecord{{Ref: protocol.ResourceRef{ResourceType: "flow"}}}, NextCursor: &cursor}, nil
		}
		if r.active {
			return &protocol.ResourcesResult{Items: []protocol.ResourceRecord{{Ref: protocol.ResourceRef{ResourceType: "transfer"}}}}, nil
		}
		return &protocol.ResourcesResult{}, nil
	case "gateway.drain":
		return &protocol.DrainResult{DrainState: "draining"}, nil
	}
	return nil, core.Conflict("unexpected method")
}

func TestMaintenanceApprovalDrainAndReconnect(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		t.Fatal(e)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	if e = migrations.Apply(db); e != nil {
		t.Fatal(e)
	}
	row := store.Gateway{Base: store.Base{ID: uuid.NewString()}, StableID: "gateway-1", Name: "public", AdminState: "enabled", Revision: 1, ConfigRevision: 2, AppliedRevision: 2, DesiredConfig: core.DesiredConfig{EffectiveConfig: protocol.DefaultEffectiveConfig()}}
	if e = db.Create(&row).Error; e != nil {
		t.Fatal(e)
	}
	repo := store.New(db)
	epoch, e := repo.AcquireOwner(t.Context(), row.ID, "owner")
	if e != nil {
		t.Fatal(e)
	}
	p := protocol.MaintenancePlan{InstanceID: "gw", PlanID: "plan", GatewayID: row.StableID, OwnerID: "platform-a", TargetVersion: "v1.1.0", Nonce: uuid.NewString(), Revision: "2", SHA256: strings.Repeat("a", 64)}
	generation := uuid.NewString()
	rt := &maintenanceRuntime{rotationRuntime: rotationRuntime{owner: "owner", epoch: epoch, snapshot: core.RuntimeSnapshot{Generation: generation, Epoch: "1", ConnectionState: "connected", HealthState: "ready", Capabilities: []string{protocol.MaintenanceCapability}}}, state: protocol.MaintenanceStatus{State: protocol.MaintenanceState{Plan: &p, Phase: "pending"}, GatewayID: p.GatewayID, OwnerID: p.OwnerID, OwnerVersion: "v1.0.0", Version: "v1.0.0", Generation: generation, Epoch: "1", Connected: true, Idle: true, Revision: "2"}, active: true}
	sampled := time.Now()
	rt.snapshot.StatusReceivedAt = &sampled
	rt.snapshot.Status = &protocol.StatusSnapshot{SIPUDPBound: true, SIPTCPBound: true, MediaReady: true, ConfigRevision: "2", DrainState: "enabled"}
	dir := t.TempDir()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	if e = os.WriteFile(filepath.Join(dir, "maintenance-ed25519.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); e != nil {
		t.Fatal(e)
	}
	h := &maintenanceHost{online: 2}
	s := New(t.Context(), core.Config{CredentialDir: dir, PlatformID: p.OwnerID, BuildVersion: rt.state.OwnerVersion}, repo, rt, nil, h)
	defer s.Close()
	m := core.Mutation{Actor: "alice", Route: "POST /maintenance", Key: uuid.NewString(), ExpectedRevision: &row.Revision}
	d := MaintenanceDecision{PlanID: p.PlanID, SHA256: strings.Repeat("b", 64), Action: "approve"}
	if _, e = s.DecideMaintenance(t.Context(), m, row.StableID, d); e == nil {
		t.Fatal("unexpected digest accepted")
	}
	d.SHA256 = p.SHA256
	for i := 0; i < 2; i++ {
		if result, err := s.DecideMaintenance(t.Context(), m, row.StableID, d); err != nil || result.Status != 202 {
			t.Fatalf("decision: %v %+v", err, result)
		}
	}
	advance := func(want string) {
		t.Helper()
		ops, e := repo.PendingOperations(t.Context())
		if e != nil || len(ops) != 1 {
			t.Fatalf("pending: %v %+v", e, ops)
		}
		s.advance(ops[0])
		if rt.state.State.Phase != want {
			t.Fatalf("expected %s got %s", want, rt.state.State.Phase)
		}
	}
	advance("approved")
	g := rt.state.State.Grant
	if !g.Verify(pub, p, "approved", generation, "1", rt.state.OwnerVersion, time.Now()) || g.Verify(pub, p, "ready", generation, "1", rt.state.OwnerVersion, time.Now()) || g.Verify(pub, p, "approved", generation, "2", rt.state.OwnerVersion, time.Now()) || g.Verify(pub, p, "approved", generation, "1", rt.state.OwnerVersion, time.Now().Add(20*time.Minute)) {
		t.Fatal("grant not bound to phase/epoch/time")
	}
	rt.state.State.Phase = "draining"
	rt.state.Draining = true
	rt.snapshot.Status.DrainState = "draining"
	advance("draining")
	advance("draining") // 第二页存在传输
	rt.active = false
	sampled = time.Now().Add(-time.Minute)
	advance("draining")
	sampled = time.Now()
	advance("ready")
	rt.state.State.Phase = "switching"
	rt.state.Version = p.TargetVersion
	advance("switching") // 同代连接不能证明已重启
	rt.state.Generation = uuid.NewString()
	rt.snapshot.Generation = rt.state.Generation
	advance("verifying")
	rt.state.State.Phase = "resume"
	advance("recovering")
	rt.snapshot.Status.DrainState = "enabled"
	h.online = 0
	advance("recovering")
	advance("recovering")
	h.online = 2
	advance("restored")
	after, e := repo.GetPK(t.Context(), row.ID)
	if e != nil || after.AdminState != "enabled" || after.PendingOperationID != nil {
		t.Fatal("administrative state was not restored")
	}
	// 预约可提前核对，许可只在指定时间段内有效。撤销后不得继续排空。
	decide := func(action string) {
		t.Helper()
		row, e := repo.GetPK(t.Context(), row.ID)
		if e != nil {
			t.Fatal(e)
		}
		m.Key = uuid.NewString()
		m.ExpectedRevision = &row.Revision
		d.PlanID, d.Action = p.PlanID, action
		if _, e := s.DecideMaintenance(t.Context(), m, row.StableID, d); e != nil {
			t.Fatal(e)
		}
	}
	start := time.Now().Add(time.Hour)
	end := start.Add(2 * time.Hour)
	p.PlanID, p.Nonce, p.NotBefore, p.WindowEnd = "scheduled", uuid.NewString(), start.Unix(), end.Unix()
	rt.state.State = protocol.MaintenanceState{Plan: &p, Phase: "pending"}
	decide("approve")
	advance("approved")
	grant := rt.state.State.Grant
	valid := func(when time.Time) bool {
		return grant.Verify(pub, p, "approved", rt.state.Generation, rt.state.Epoch, rt.state.OwnerVersion, when)
	}
	if valid(time.Now()) || !valid(start) || valid(end) {
		t.Fatal("scheduled grant was not restricted to the approved window")
	}
	decide("revoke")
	advance("rejected")
	p.PlanID, p.Nonce = "refused", uuid.NewString()
	rt.state.State = protocol.MaintenanceState{Plan: &p, Phase: "pending"}
	decide("reject")
	advance("rejected")
	p.PlanID, p.Nonce = "cancelled", uuid.NewString()
	rt.state.State = protocol.MaintenanceState{Plan: &p, Phase: "pending"}
	decide("approve")
	advance("approved")
	rt.state.State.Phase = "cancelled"
	advance("cancelled")
	after, e = repo.GetPK(t.Context(), row.ID)
	if e != nil || after.AdminState != "enabled" || after.PendingOperationID != nil {
		t.Fatal("cancelled approval left the gateway reserved")
	}
}
