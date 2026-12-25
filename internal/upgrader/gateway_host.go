package upgrader

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
	"golang.org/x/mod/semver"
)

var (
	ErrGatewayRolledBack = errors.New("网关切换失败，已恢复旧程序并核对所属平台连接")
	ErrGatewayRecovery   = errors.New("网关业务恢复待核实，保留维护租约，请人工核查")
	errGatewayIdentity   = errors.New("网关运行身份、维护能力或登记不匹配")
)

type GatewaySnapshot struct {
	Version, SHA256, Unit, GatewayID, OwnerID, OwnerVersion, Protocol string
	Capabilities                                                      []string
}
type gatewayHost struct {
	componentRegistration
	GatewayID      string `json:"gateway_id"`
	OwnerID        string `json:"owner_id"`
	Directory      string `json:"directory"`
	Config         string `json:"config"`
	State          string `json:"state"`
	OwnerPublicKey string `json:"owner_public_key"`
	User           string `json:"user"`
	Layout         string `json:"layout"`
	key            ed25519.PublicKey
	dir            string
}

func gatewayRegistration(root, id string) (gatewayHost, error) {
	var g gatewayHost
	if runtime.GOOS != "linux" || !serviceName.MatchString(id) {
		return g, errGatewayIdentity
	}
	g.dir = filepath.Join(root, "components", id)
	if readJSON(filepath.Join(g.dir, "registration.json"), &g) != nil || g.Component != "gateway" || g.InstanceID != id || !serviceName.MatchString(g.Unit) || !strings.HasSuffix(g.Unit, ".service") || !protocol.ValidGatewayID(g.GatewayID) || g.OwnerID == "" || !serviceName.MatchString(g.User) || g.User == "root" || g.User == "0" {
		return g, errGatewayIdentity
	}
	for _, path := range []string{g.Directory, g.Binary, g.Config, g.State, g.OwnerPublicKey} {
		if !filepath.IsAbs(path) || path == "/" || filepath.Clean(path) != path {
			return g, errGatewayIdentity
		}
	}
	if g.Layout != "current" && g.Layout != "fixed" || g.Layout == "current" && filepath.Dir(g.Binary) != filepath.Join(g.Directory, "current") {
		return g, errGatewayIdentity
	}
	for _, path := range []string{g.Directory, filepath.Dir(g.State), filepath.Join(g.dir, "registration.json"), g.OwnerPublicKey, g.Config} {
		if !gatewayTrustedPath(path) {
			return g, errGatewayIdentity
		}
	}
	if st, err := os.Lstat(g.State); err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || !gatewayStateOwner(st, g.User) {
		return g, errGatewayIdentity
	}
	if g.Layout == "current" && !gatewayTrustedPath(filepath.Join(g.Directory, "releases")) || g.Layout == "fixed" && !gatewayTrustedPath(g.Binary) {
		return g, errGatewayIdentity
	}
	var err error
	if g.key, err = ReadPublicKey(g.OwnerPublicKey); err != nil {
		return g, errGatewayIdentity
	}
	return g, nil
}
func gatewayTrustedPath(path string) bool {
	for ; path != "/"; path = filepath.Dir(path) {
		st, err := os.Lstat(path)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !gatewayProtected(st) {
			return false
		}
	}
	return true
}
func (g gatewayHost) system(ctx context.Context, action string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	args := []string{action, g.Unit}
	if action == "show" {
		args = append(args, "--property=MainPID", "--value")
	}
	out, e := exec.CommandContext(ctx, "systemctl", args...).Output()
	if e != nil {
		return "", errors.New("网关服务管理器操作失败")
	}
	return strings.TrimSpace(string(out)), nil
}
func (g gatewayHost) running(ctx context.Context) (int, string, error) {
	pid, e := g.system(ctx, "show")
	n, err := strconv.Atoi(pid)
	if e != nil || err != nil || n <= 1 {
		return 0, "", errGatewayIdentity
	}
	proc := filepath.Join("/proc", pid)
	args, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil || string(args) != g.Binary+"\x00-config\x00"+g.Config+"\x00" {
		return 0, "", errGatewayIdentity
	}
	actual, e := os.Readlink(filepath.Join(proc, "exe"))
	want, e2 := filepath.EvalSymlinks(g.Binary)
	if e != nil || e2 != nil || actual != want || !gatewayTrustedPath(actual) {
		return 0, "", errGatewayIdentity
	}
	if g.Layout == "current" {
		if filepath.Dir(filepath.Dir(actual)) != filepath.Join(g.Directory, "releases") || filepath.Base(actual) != filepath.Base(g.Binary) {
			return 0, "", errGatewayIdentity
		}
	} else if actual != g.Binary {
		return 0, "", errGatewayIdentity
	}
	sha := fileDigest(filepath.Join(proc, "exe"))
	if sha == "" {
		return 0, "", errGatewayIdentity
	}
	return n, sha, nil
}
func (g gatewayHost) call(ctx context.Context, action string, p *protocol.MaintenancePlan) (protocol.MaintenanceStatus, string, error) {
	var r protocol.MaintenanceStatus
	pid, sha, e := g.running(ctx)
	if e != nil {
		return r, "", e
	}
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, e := d.DialContext(ctx, "unix", filepath.Join(g.State, "maintenance.sock"))
	if e != nil {
		return r, "", errGatewayIdentity
	}
	defer conn.Close()
	if !gatewayPeer(conn, pid, g.User) {
		return r, "", errGatewayIdentity
	}
	_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
	if json.NewEncoder(conn).Encode(protocol.LocalMaintenance{Action: action, Plan: p}) != nil || json.NewDecoder(io.LimitReader(conn, 16384)).Decode(&r) != nil || r.GatewayID != g.GatewayID || r.OwnerID != g.OwnerID || !semver.IsValid(r.Version) || p != nil && (r.State.Plan == nil || *r.State.Plan != *p) {
		return r, "", errGatewayIdentity
	}
	return r, sha, nil
}
func GatewayStatus(root, id string) (GatewaySnapshot, error) {
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return GatewaySnapshot{}, e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, sha, e := g.call(ctx, "status", nil)
	if e != nil || !r.Connected || !semver.IsValid(r.OwnerVersion) {
		return GatewaySnapshot{}, errGatewayIdentity
	}
	return GatewaySnapshot{Version: r.Version, SHA256: sha, Unit: g.Unit, GatewayID: g.GatewayID, OwnerID: g.OwnerID, OwnerVersion: r.OwnerVersion, Protocol: "v1", Capabilities: []string{protocol.MaintenanceCapability}}, nil
}
func GatewayRequest(ctx context.Context, root, id, planID, targetVersion, binarySHA256 string) error {
	return GatewayRequestWindow(ctx, root, id, planID, targetVersion, binarySHA256, nil, time.Time{})
}
func GatewayRequestWindow(ctx context.Context, root, id, planID, targetVersion, binarySHA256 string, start *time.Time, end time.Time) error {
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return e
	}
	r, sha, e := g.call(ctx, "status", nil)
	if e != nil || !r.Connected || r.Draining || !semver.IsValid(targetVersion) || semver.Compare(targetVersion, r.Version) <= 0 || !semver.IsValid(r.OwnerVersion) {
		return errGatewayIdentity
	}
	p := protocol.MaintenancePlan{PlanID: planID, InstanceID: id, GatewayID: g.GatewayID, OwnerID: g.OwnerID, TargetVersion: targetVersion, SHA256: binarySHA256, Nonce: uuid.NewString(), Revision: r.Revision}
	if start != nil {
		p.NotBefore, p.WindowEnd = start.Unix(), end.Unix()
	}
	if !p.Valid() {
		return errGatewayIdentity
	}
	if old := r.State.Plan; old != nil && old.PlanID == planID && old.SHA256 == binarySHA256 && old.TargetVersion == targetVersion && old.NotBefore == p.NotBefore && old.WindowEnd == p.WindowEnd && (r.State.Phase == "approved" || r.State.Phase == "pending") {
		return nil
	}
	if r.State.Phase == "pending" || r.State.Phase == "recovering" || r.State.Phase == "approved" && r.State.Grant != nil && r.State.Grant.Expires > time.Now().Unix() {
		return errors.New("网关已有维护申请，请先结束原计划")
	}
	b, _ := json.Marshal(gatewayTicket{Plan: p, Registration: g.registrationHash(), SHA256: sha, OwnerVersion: r.OwnerVersion, Version: r.Version, Generation: r.Generation, Epoch: r.Epoch})
	if e = atomicWrite(g.ticketPath(planID), b); e != nil {
		return errors.New("不能保存网关维护申请")
	}
	_, _, e = g.call(ctx, "request", &p)
	return e
}

func (g gatewayHost) registrationHash() string {
	return hashValue([]string{fileDigest(filepath.Join(g.dir, "registration.json")), Digest(g.key), fileDigest(g.Config)})
}

type gatewayTicket struct {
	Registration                                     string
	Plan                                             protocol.MaintenancePlan
	SHA256, OwnerVersion, Version, Generation, Epoch string
}

func (g gatewayHost) ticketPath(planID string) string {
	return filepath.Join(g.dir, "maintenance-"+Digest([]byte(planID))+".json")
}
func (g gatewayHost) ticket(planID string) (gatewayTicket, error) {
	var t gatewayTicket
	if readJSON(g.ticketPath(planID), &t) != nil || t.Registration != g.registrationHash() || t.Plan.PlanID != planID || t.Plan.InstanceID != g.InstanceID || t.Plan.OwnerID != g.OwnerID || t.Plan.GatewayID != g.GatewayID || !t.Plan.Valid() {
		return t, errGatewayIdentity
	}
	return t, nil
}
func (g gatewayHost) allowed(r protocol.MaintenanceStatus, t gatewayTicket, phase string) bool {
	return g.allowedAt(r, t, phase, time.Now())
}
func (g gatewayHost) allowedAt(r protocol.MaintenanceStatus, t gatewayTicket, phase string, when time.Time) bool {
	return r.Connected && r.OwnerVersion == t.OwnerVersion && r.Revision == t.Plan.Revision && r.State.Plan != nil && *r.State.Plan == t.Plan && r.State.Phase == phase && r.State.Grant != nil && r.State.Grant.Verify(g.key, t.Plan, phase, r.Generation, r.Epoch, t.OwnerVersion, when)
}
func GatewayBlocked(root, id, planID, binarySHA256 string) string {
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return e.Error()
	}
	t, e := g.ticket(planID)
	if e != nil || binarySHA256 != t.Plan.SHA256 {
		return "网关维护申请不存在或已变化"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, sha, e := g.call(ctx, "status", &t.Plan)
	if e != nil || sha != t.SHA256 || r.Generation != t.Generation || r.Epoch != t.Epoch || r.Draining || r.Version != t.Version {
		return "网关状态或控制连接已变化，请重新申请"
	}
	if r.State.Phase == "rejected" {
		return "所属平台已拒绝或撤销网关维护"
	}
	// 预约预检可在窗口前核验届时的授权，实际排空和停机各按当前时间再验。
	when := time.Now()
	if when.Unix() < t.Plan.NotBefore {
		when = time.Unix(t.Plan.NotBefore, 0)
	}
	if r.State.Grant != nil && r.State.Phase == "approved" && time.Unix(r.State.Grant.Expires, 0).Sub(when) < 3*time.Minute {
		return "所属平台许可剩余不足 3 分钟，请撤销后重新申请"
	}
	if !g.allowedAt(r, t, "approved", when) {
		return "等待所属平台批准有效的网关维护许可"
	}
	return ""
}
func GatewayCancel(ctx context.Context, root, id, planID string) error {
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return e
	}
	t, e := g.ticket(planID)
	if e != nil {
		if _, err := os.Lstat(g.ticketPath(planID)); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return e
	}
	r, _, e := g.call(ctx, "status", nil)
	if e != nil {
		return e
	}
	if r.State.Plan == nil || *r.State.Plan != t.Plan || r.State.Phase == "cancelled" || r.State.Phase == "rejected" || r.State.Phase == "restored" {
		return nil
	}
	_, _, e = g.call(ctx, "cancel", &t.Plan)
	return e
}
func (g gatewayHost) wait(ctx context.Context, t gatewayTicket, phase, sha string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		r, actual, err := g.call(ctx, "status", &t.Plan)
		if err == nil && actual == sha && g.allowed(r, t, phase) {
			switch phase {
			case "ready":
				if r.Idle && r.Draining && r.Generation == t.Generation && r.Epoch == t.Epoch && r.Version == t.Version {
					return nil
				}
			case "verifying":
				if r.Idle && r.Draining && r.Generation != t.Generation && r.Version == t.Plan.TargetVersion {
					return nil
				}
			case "restored":
				if !r.Draining && ((sha == t.Plan.SHA256 && r.Version == t.Plan.TargetVersion) || (sha == t.SHA256 && r.Version == t.Version)) {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("网关 %s 验证超时", phase)
		case <-ticker.C:
		}
	}
}
