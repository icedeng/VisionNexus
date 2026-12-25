package upgrader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
)

type gatewayRecoveryPoint struct {
	Ticket                         gatewayTicket
	Original, Staged, ConfigSHA256 string
}

func gatewayLeaseOwner(planID string) string {
	return `{"role":"gateway","token":"component-` + Digest([]byte(planID)) + `"}`
}

func (g gatewayHost) releaseLease() error {
	lease := filepath.Join(g.Directory, ".visionnexus-release-active")
	if e := os.Remove(filepath.Join(lease, "owner.json")); e != nil {
		return e
	}
	if e := os.Remove(lease); e != nil {
		return e
	}
	return syncDirectory(g.Directory)
}

// GatewayApply 由已持有本站发布锁的代理调用。与独立 CLI 互认网关目录的锁及持久租约。
func GatewayApply(ctx context.Context, root, id, planID, targetVersion, binaryPath, binarySHA256 string) (out error) {
	defer func() {
		var pe *os.PathError
		if errors.As(out, &pe) {
			switch {
			case errors.Is(out, ErrGatewayRecovery):
				out = ErrGatewayRecovery
			case errors.Is(out, ErrGatewayRolledBack):
				out = ErrGatewayRolledBack
			default:
				out = errors.New("网关文件操作失败，请检查备份空间和目录权限")
			}
		}
	}()
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return e
	}
	t, e := g.ticket(planID)
	if e != nil || t.Plan.SHA256 != binarySHA256 || t.Plan.TargetVersion != targetVersion || fileDigest(binaryPath) != binarySHA256 {
		return errGatewayIdentity
	}
	if reason := GatewayBlocked(root, id, planID, binarySHA256); reason != "" {
		return errors.New(reason)
	}
	if !t.Plan.InWindow(time.Now()) {
		return errors.New("当前不在批准的网关维护窗口内")
	}
	lock, e := ExclusiveLock(filepath.Join(g.Directory, ".gateway-release.lock"))
	if e != nil {
		return e
	}
	defer unlock(lock)
	lease := filepath.Join(g.Directory, ".visionnexus-release-active")
	if e = os.Mkdir(lease, 0700); e != nil {
		return errors.New("网关已有发布租约或目录不可写")
	}
	owner := filepath.Join(lease, "owner.json")
	defer func() {
		if !errors.Is(out, ErrGatewayRecovery) {
			if err := g.releaseLease(); err != nil {
				out = errors.Join(ErrGatewayRecovery, out)
			}
		}
	}()
	if e = atomicWrite(owner, []byte(gatewayLeaseOwner(planID))); e != nil {
		return e
	}
	backup := filepath.Join(g.dir, "backups", t.Plan.Nonce)
	if e = os.MkdirAll(filepath.Dir(backup), 0700); e != nil {
		return e
	}
	if e = os.Mkdir(backup, 0700); e != nil {
		return errors.New("网关已有同一恢复点或无法创建备份")
	}
	oldPath, e := filepath.EvalSymlinks(g.Binary)
	if e != nil {
		return errGatewayIdentity
	}
	oldInfo, e := os.Lstat(oldPath)
	if e != nil || !oldInfo.Mode().IsRegular() || oldInfo.Mode().Perm() != 0755 || !gatewayProtected(oldInfo) {
		return errors.New("网关程序需由 root 管理且权限为 0755")
	}
	oldCopy := filepath.Join(backup, "program")
	if e = gatewayCopy(oldPath, oldCopy, t.SHA256, 0600); e != nil {
		return e
	}
	configDigest := fileDigest(g.Config)
	if configDigest == "" {
		return errGatewayIdentity
	}
	if e = gatewayCopy(g.Config, filepath.Join(backup, "gateway.toml"), configDigest, 0600); e != nil {
		return e
	}
	next := filepath.Join(filepath.Dir(g.Binary), ".staged-"+t.Plan.Nonce)
	if g.Layout == "current" {
		dir := filepath.Join(g.Directory, "releases", t.Plan.Nonce)
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0755); err != nil {
			return err
		}
		next = filepath.Join(dir, filepath.Base(g.Binary))
	} else {
		defer os.Remove(next)
	}
	if e = gatewayCopy(binaryPath, next, binarySHA256, 0755); e != nil {
		return e
	}
	token, err := json.Marshal(gatewayRecoveryPoint{t, oldPath, next, configDigest})
	if err != nil {
		return err
	}
	if e = atomicWrite(filepath.Join(backup, "previous.json"), token); e != nil {
		return e
	}
	if _, _, e = g.call(ctx, "begin", &t.Plan); e != nil {
		// 回执丢失时先查持久阶段，不能把已撤销的许可误报为恢复失败。
		r, _, err := g.call(ctx, "status", &t.Plan)
		if err == nil && !r.State.Frozen() {
			return e
		}
		if err == nil && r.State.Phase == "draining" {
			return g.abort(t, e)
		}
		return errors.Join(ErrGatewayRecovery, e)
	}
	if e = g.wait(ctx, t, "ready", t.SHA256, 2*time.Minute); e != nil {
		return g.abort(t, e)
	}
	r, actual, e := g.call(ctx, "commit", &t.Plan)
	if e != nil || !r.Idle || !r.Draining || r.State.Phase != "switching" || r.State.Grant == nil || !r.State.Grant.Verify(g.key, t.Plan, "ready", t.Generation, t.Epoch, t.OwnerVersion, time.Now()) || actual != t.SHA256 || fileDigest(next) != binarySHA256 || fileDigest(g.Config) != configDigest {
		return g.abort(t, errGatewayIdentity)
	}
	if e = atomicJSON(filepath.Join(backup, "stop-grant.json"), r.State.Grant); e != nil {
		return g.abort(t, e)
	}
	if _, e = g.system(ctx, "stop"); e != nil {
		return errors.Join(ErrGatewayRecovery, e)
	}
	// 原程序停止后再备份一致状态。任何新写入均由现场状态继续承载，回退绝不覆盖它。
	if e = gatewayStateBackup(g.State, filepath.Join(backup, "state"), t.Plan); e != nil {
		return g.rollback(t, oldPath, oldCopy, configDigest, e)
	}
	if fileDigest(g.Config) != configDigest || fileDigest(next) != binarySHA256 || fileDigest(oldPath) != t.SHA256 {
		return errors.Join(ErrGatewayRecovery, errGatewayIdentity)
	}
	if g.Layout == "current" {
		e = pointNative(g.Directory, filepath.Dir(next))
	} else {
		e = os.Rename(next, g.Binary)
		if e == nil {
			e = syncDirectory(filepath.Dir(g.Binary))
		}
	}
	if e == nil {
		_, e = g.system(ctx, "start")
	}
	if e == nil {
		// 历史资源在重启后的最长冷却为 300 秒租约加 30 秒。
		e = g.wait(ctx, t, "verifying", binarySHA256, 6*time.Minute)
	}
	if e != nil {
		return g.rollback(t, oldPath, oldCopy, configDigest, e)
	}
	if _, _, e = g.call(ctx, "resume", &t.Plan); e != nil {
		return errors.Join(ErrGatewayRecovery, e)
	}
	// 恢复请求发出后业务可能已经开放，禁止因回执缺失自动再次停机。
	if e = g.wait(ctx, t, "restored", binarySHA256, 3*time.Minute); e != nil {
		return errors.Join(ErrGatewayRecovery, e)
	}
	return nil
}

func (g gatewayHost) abort(t gatewayTicket, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	if _, _, e := g.call(ctx, "abort", &t.Plan); e != nil {
		return errors.Join(ErrGatewayRecovery, cause)
	}
	if e := g.wait(ctx, t, "restored", t.SHA256, 9*time.Minute); e != nil {
		return errors.Join(ErrGatewayRecovery, cause)
	}
	return cause
}
func (g gatewayHost) rollback(t gatewayTicket, oldPath, oldCopy, configDigest string, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	failed := errors.Join(ErrGatewayRecovery, cause)
	if fileDigest(g.Config) != configDigest || fileDigest(oldCopy) != t.SHA256 {
		return failed
	}
	if !gatewayRecoverable(g.State, t.Plan) {
		return failed
	}
	if _, err := g.system(ctx, "stop"); err != nil {
		return failed
	}
	if !gatewayRecoverable(g.State, t.Plan) {
		return failed
	}
	if g.Layout == "current" {
		if fileDigest(oldPath) != t.SHA256 || pointNative(g.Directory, filepath.Dir(oldPath)) != nil {
			return failed
		}
	} else {
		temp := filepath.Join(filepath.Dir(g.Binary), ".rollback-"+t.Plan.Nonce)
		defer os.Remove(temp)
		if gatewayCopy(oldCopy, temp, t.SHA256, 0755) != nil || os.Rename(temp, g.Binary) != nil || syncDirectory(filepath.Dir(g.Binary)) != nil {
			return failed
		}
	}
	if _, e := g.system(ctx, "start"); e != nil {
		return failed
	}
	for i := 0; i < 30 && ctx.Err() == nil; i++ {
		if r, actual, e := g.call(ctx, "status", &t.Plan); e == nil && actual == t.SHA256 && r.Connected && r.Draining && r.Version == t.Version {
			return g.abort(t, errors.Join(ErrGatewayRolledBack, cause))
		}
		time.Sleep(time.Second)
	}
	return failed
}
func gatewayCopy(src, dst, sha string, mode fs.FileMode) error {
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = gatewayWriteCopy(f, dst, mode); e != nil {
		return e
	}
	if sha == "" || fileDigest(dst) != sha {
		return errors.New("网关程序或配置备份摘要不一致")
	}
	return nil
}
func gatewayWriteCopy(f *os.File, dst string, mode fs.FileMode) error {
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() {
		return errGatewayIdentity
	}
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	n, e := io.Copy(out, f)
	if e == nil && n != st.Size() {
		e = io.ErrUnexpectedEOF
	}
	if e == nil {
		e = out.Chmod(mode)
	}
	if e == nil {
		e = out.Sync()
	}
	if e = errors.Join(e, out.Close()); e != nil {
		return e
	}
	return syncDirectory(filepath.Dir(dst))
}
func gatewayRecoverable(dir string, p protocol.MaintenancePlan) bool {
	var state struct {
		Version     int                       `json:"version"`
		Owner       string                    `json:"platform_id"`
		ID          string                    `json:"gateway_id"`
		Revision    string                    `json:"applied_revision"`
		Maintenance protocol.MaintenanceState `json:"maintenance"`
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return false
	}
	defer root.Close()
	if st, e := root.Lstat("state.json"); e != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
		return false
	}
	f, e := root.Open("state.json")
	if e != nil {
		return false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 16<<20+1))
	return e == nil && len(b) <= 16<<20 && json.Unmarshal(b, &state) == nil && state.Version == 1 && state.Owner == p.OwnerID && state.ID == p.GatewayID && state.Revision == p.Revision && state.Maintenance.Plan != nil && *state.Maintenance.Plan == p && (state.Maintenance.Phase == "switching" || state.Maintenance.Phase == "verifying")
}
func gatewayStateBackup(src, dst string, p protocol.MaintenancePlan) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if name == "maintenance.sock" && entry.Type()&os.ModeSocket != 0 {
			return nil
		}
		target := filepath.Join(dst, name)
		if entry.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if !entry.Type().IsRegular() {
			return errGatewayIdentity
		}
		f, e := root.Open(name)
		if e != nil {
			return e
		}
		defer f.Close()
		return gatewayWriteCopy(f, target, 0600)
	})
	if err != nil {
		return err
	}
	if !gatewayRecoverable(dst, p) {
		return errGatewayIdentity
	}
	return syncDirectory(dst)
}

// GatewayRecover 在代理异常退出后只收敛原任务，不重新申请、排空或重装。
// 现场身份、租约、状态和恢复点必须能相互印证，证据不足时保留租约。
func GatewayRecover(ctx context.Context, root, id, planID, targetVersion, binarySHA256 string) (out error) {
	g, e := gatewayRegistration(root, id)
	if e != nil {
		return ErrGatewayRecovery
	}
	t, e := g.ticket(planID)
	if e != nil || t.Plan.SHA256 != binarySHA256 || t.Plan.TargetVersion != targetVersion {
		return ErrGatewayRecovery
	}
	lock, e := ExclusiveLock(filepath.Join(g.Directory, ".gateway-release.lock"))
	if e != nil {
		return ErrGatewayRecovery
	}
	defer unlock(lock)
	lease := filepath.Join(g.Directory, ".visionnexus-release-active")
	interrupted := errors.New("代理中断，已取消本次网关维护")
	if _, err := os.Lstat(lease); errors.Is(err, os.ErrNotExist) {
		// 可能在取得租约前或释放租约后中断。无租约时绝不启停服务。
		r, sha, err := g.call(ctx, "status", &t.Plan)
		if err != nil || r.Draining {
			return ErrGatewayRecovery
		}
		if g.allowed(r, t, "restored") {
			if sha == binarySHA256 && r.Version == targetVersion {
				return nil
			}
			if sha == t.SHA256 && r.Version == t.Version {
				return ErrGatewayRolledBack
			}
		}
		if sha == t.SHA256 && (r.State.Phase == "pending" || r.State.Phase == "approved") && GatewayCancel(ctx, root, id, planID) == nil {
			return interrupted
		}
		return ErrGatewayRecovery
	}
	owner, err := os.ReadFile(filepath.Join(lease, "owner.json"))
	if err != nil || string(owner) != gatewayLeaseOwner(planID) {
		return ErrGatewayRecovery
	}
	defer func() {
		if !errors.Is(out, ErrGatewayRecovery) && g.releaseLease() != nil {
			out = errors.Join(ErrGatewayRecovery, out)
		}
	}()
	backup := filepath.Join(g.dir, "backups", t.Plan.Nonce)
	oldCopy := filepath.Join(backup, "program")
	var prev gatewayRecoveryPoint
	if readJSON(filepath.Join(backup, "previous.json"), &prev) != nil || prev.Ticket != t || fileDigest(oldCopy) != t.SHA256 || fileDigest(g.Config) != prev.ConfigSHA256 {
		return ErrGatewayRecovery
	}
	if g.Layout == "current" && (filepath.Dir(filepath.Dir(prev.Original)) != filepath.Join(g.Directory, "releases") || filepath.Base(prev.Original) != filepath.Base(g.Binary) || !gatewayTrustedPath(prev.Original)) {
		return ErrGatewayRecovery
	}
	r, sha, e := g.call(ctx, "status", &t.Plan)
	if e != nil {
		// 仅当 unit 已停止且目录仍属于本任务时，才允许拉回旧程序。
		pid, err := g.system(ctx, "show")
		actual := fileDigest(g.Binary)
		if err != nil || pid != "0" || actual != t.SHA256 && actual != binarySHA256 {
			return ErrGatewayRecovery
		}
		return g.rollback(t, prev.Original, oldCopy, prev.ConfigSHA256, interrupted)
	}
	if sha != t.SHA256 && sha != binarySHA256 {
		return ErrGatewayRecovery
	}
	switch r.State.Phase {
	case "approved", "pending":
		if sha != t.SHA256 || GatewayCancel(ctx, root, id, planID) != nil {
			return ErrGatewayRecovery
		}
		return interrupted
	case "draining", "ready":
		if sha != t.SHA256 {
			return ErrGatewayRecovery
		}
		return g.abort(t, interrupted)
	case "switching", "verifying":
		if sha == t.SHA256 {
			return g.abort(t, interrupted)
		}
		if !r.Draining || !gatewayRecoverable(g.State, t.Plan) {
			return ErrGatewayRecovery
		}
		if e = g.wait(ctx, t, "verifying", sha, 6*time.Minute); e != nil {
			return g.rollback(t, prev.Original, oldCopy, prev.ConfigSHA256, e)
		}
		if _, _, e = g.call(ctx, "resume", &t.Plan); e != nil {
			return ErrGatewayRecovery
		}
	case "abort", "resume", "recovering", "restored":
	default:
		return ErrGatewayRecovery
	}
	if e = g.wait(ctx, t, "restored", sha, 3*time.Minute); e != nil {
		return ErrGatewayRecovery
	}
	if sha == t.SHA256 {
		return ErrGatewayRolledBack
	}
	return nil
}
