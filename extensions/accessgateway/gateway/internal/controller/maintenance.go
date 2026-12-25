package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/gateway/internal/state"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
)

func (c *Controller) maintenanceStatus() protocol.MaintenanceStatus {
	c.mu.Lock()
	version, _, _ := strings.Cut(protocol.GatewayBuild, "+")
	r := protocol.MaintenanceStatus{GatewayID: c.config.GatewayID, OwnerID: c.config.Platform.ID, OwnerVersion: c.ownerVersion, Revision: string(c.revision), Generation: c.generation, Epoch: string(c.owner.Epoch), Connected: c.ready && c.peer != nil && c.maintenanceNegotiated, Version: version, Draining: c.draining}
	c.mu.Unlock()
	snapshot := c.store.Snapshot()
	r.State = snapshot.Maintenance
	alarms, _, err := c.store.AlarmStats()
	r.Idle = err == nil && alarms == 0 && c.Ports.Used() == 0 && c.Ports.CooldownMS() == 0
	now := time.Now()
	for _, until := range snapshot.Ports {
		if now.Before(until) {
			r.Idle = false
			break
		}
	}
	for _, resource := range c.Registry.List(r.OwnerID) {
		if resource.Ref.ResourceType != "flow" {
			r.Idle = false
			break
		}
	}
	return r
}
func (c *Controller) saveMaintenance(s protocol.MaintenanceState) error {
	var changed bool
	if err := c.store.Update(func(d *state.Data) error {
		changed = d.Maintenance.Frozen() != s.Frozen()
		d.Maintenance = s
		return nil
	}); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	c.mu.Lock()
	c.draining = s.Frozen()
	c.mu.Unlock()
	c.Media.Drain(s.Frozen())
	c.Transfers.Drain(s.Frozen())
	return nil
}

// A 只经当前 mTLS 控制连接送达决策，宿主侧另验 A 的独立签名。
func (c *Controller) maintenanceRemote(q protocol.MaintenanceQuery) (protocol.MaintenanceStatus, error) {
	c.maintenanceMu.Lock()
	defer c.maintenanceMu.Unlock()
	c.mu.Lock()
	if !c.maintenanceNegotiated || !c.config.MaintenanceEnabled || len(q.OwnerVersion) > 128 {
		c.mu.Unlock()
		return protocol.MaintenanceStatus{}, protocol.Failure(protocol.CapabilityUnsupported, "maintenance unavailable")
	}
	c.ownerVersion = q.OwnerVersion
	c.mu.Unlock()
	r := c.maintenanceStatus()
	g := q.Grant
	if g == nil {
		return r, nil
	}
	conflict := protocol.Failure(protocol.ConfigConflict, "maintenance plan or connection changed")
	if !r.Connected || r.State.Plan == nil || *r.State.Plan != g.Plan || g.Generation != r.Generation || g.Epoch != r.Epoch || g.Plan.Revision != r.Revision || g.Expires <= time.Now().Unix() || g.OwnerVersion != r.OwnerVersion || g.Signature == "" {
		return r, conflict
	}
	switch g.Phase {
	case "approved", "rejected":
		if r.State.Phase != "pending" && r.State.Phase != "approved" || r.Draining {
			return r, conflict
		}
	case "ready":
		if r.State.Phase != "draining" || !r.Idle || !r.Draining {
			return r, conflict
		}
	case "verifying":
		if r.State.Phase != "switching" || !r.Idle || !r.Draining {
			return r, conflict
		}
	case "recovering":
		if r.State.Phase != "resume" && r.State.Phase != "abort" || c.Ports.CooldownMS() > 0 {
			return r, conflict
		}
	case "restored":
		if r.State.Phase != "recovering" || r.Draining {
			return r, conflict
		}
	default:
		return r, conflict
	}
	r.State.Phase = g.Phase
	r.State.Grant = g
	if err := c.saveMaintenance(r.State); err != nil {
		return r, err
	}
	return c.maintenanceStatus(), nil
}

func (c *Controller) maintenanceLocal(q protocol.LocalMaintenance) (protocol.MaintenanceStatus, error) {
	c.maintenanceMu.Lock()
	defer c.maintenanceMu.Unlock()
	r := c.maintenanceStatus()
	p := q.Plan
	if q.Action == "status" {
		return r, nil
	}
	conflict := errors.New("maintenance phase or registration changed")
	if p == nil || !p.Valid() || p.OwnerID != r.OwnerID || p.GatewayID != r.GatewayID || q.Action != "cancel" && p.Revision != r.Revision {
		return r, conflict
	}
	if q.Action != "request" && (r.State.Plan == nil || *r.State.Plan != *p) {
		return r, conflict
	}
	switch q.Action {
	case "request":
		if !r.Connected || r.Draining || r.State.Frozen() || r.State.Phase == "pending" || r.State.Phase == "recovering" || r.State.Phase == "approved" && r.State.Grant != nil && r.State.Grant.Expires > time.Now().Unix() {
			return r, conflict
		}
		r.State = protocol.MaintenanceState{Plan: p, Phase: "pending"}
	case "begin", "commit", "resume":
		g := r.State.Grant
		if !r.Connected || g == nil || g.Plan != *p || g.Phase != r.State.Phase || g.Generation != r.Generation || g.Epoch != r.Epoch || g.OwnerVersion != r.OwnerVersion || g.Expires <= time.Now().Unix() || q.Action != "resume" && !p.InWindow(time.Now()) {
			return r, conflict
		}
		if q.Action == "begin" && r.State.Phase == "approved" && !r.Draining {
			r.State.Phase = "draining"
		} else if q.Action == "commit" && r.State.Phase == "ready" && r.Draining && r.Idle {
			r.State.Phase = "switching"
		} else if q.Action == "resume" && r.State.Phase == "verifying" && r.Draining && r.Idle {
			r.State.Phase = "resume"
		} else {
			return r, conflict
		}
	case "cancel":
		if r.State.Phase != "pending" && r.State.Phase != "approved" {
			return r, conflict
		}
		r.State.Phase = "cancelled"
		r.State.Grant = nil
	case "abort":
		if !r.State.Frozen() || r.State.Phase == "resume" {
			return r, conflict
		}
		r.State.Phase = "abort"
	default:
		return r, conflict
	}
	if e := c.saveMaintenance(r.State); e != nil {
		return r, e
	}
	return c.maintenanceStatus(), nil
}

func (c *Controller) startMaintenance() error {
	path := filepath.Join(c.config.StateDir, "maintenance.sock")
	if st, e := os.Lstat(path); e == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return errors.New("invalid maintenance socket")
		}
		if e = os.Remove(path); e != nil {
			return e
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return err
	}
	c.wg.Add(2)
	go func() { defer c.wg.Done(); <-c.ctx.Done(); ln.Close() }()
	go func() {
		defer c.wg.Done()
		for {
			conn, e := ln.AcceptUnix()
			if e != nil {
				return
			}
			c.serveMaintenance(conn)
		}
	}()
	return nil
}
func (c *Controller) serveMaintenance(conn *net.UnixConn) {
	defer conn.Close()
	if !rootPeer(conn) {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	var q protocol.LocalMaintenance
	if json.NewDecoder(io.LimitReader(conn, 8192)).Decode(&q) != nil {
		return
	}
	if r, err := c.maintenanceLocal(q); err == nil {
		_ = json.NewEncoder(conn).Encode(r)
	}
}
