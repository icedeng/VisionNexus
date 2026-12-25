package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	sc "github.com/icedeng/VisionNexus/internal/core/sightcore"
	"github.com/icedeng/VisionNexus/internal/upgrader"
)

type sightInventory struct {
	store    *sc.Store
	mu       sync.Mutex
	checking bool
	revision int
	rows     []upgrader.Component
}

func sightControl() upgrader.Component {
	row := upgrader.NewComponent("sightcore:connection", "sightcore", "SightCore 分析服务")
	row.HostID = "未登记主机"
	row.Service = "api"
	row.Blocked = []string{"仅查看，未授权服务部署"}
	return row
}

func sightHealth(status *bool) string {
	if status == nil {
		return "未知"
	}
	if *status {
		return "正常"
	}
	return "异常"
}

// 同一控制面可能也由本机代理管理。仅以已核实的实例和节点身份去重，保留主机的升级授权。
func appendSightComponents(registered, observed []upgrader.Component) []upgrader.Component {
	for _, row := range observed {
		if row.SightID != "" && slices.ContainsFunc(registered, func(host upgrader.Component) bool {
			return host.Component == row.Component && host.SightID == row.SightID && host.NodeID == row.NodeID
		}) {
			continue
		}
		registered = append(registered, row)
	}
	return registered
}

func sightRows(runtime sc.RuntimeSummary, now time.Time) []upgrader.Component {
	item := sightControl()
	item.Version = runtime.Version
	item.Protocol = runtime.Contract
	item.Capabilities = runtime.Capabilities
	item.CheckedAt = &now
	if runtime.Manifest == nil {
		item.Notes = "控制面未声明运行清单能力，仅显示 API 返回的版本与支持范围。无法核实节点、数据库修订和任务健康。"
		return []upgrader.Component{item}
	}
	m := runtime.Manifest
	item.InstanceID = "sightcore:" + m.InstanceID
	item.SightID = m.InstanceID
	item.Build = m.Build
	item.Service = "api / controller / admin-ui"
	item.Notes = "部署方式 " + m.Deployment + " · Controller 协议 " + m.ControllerProtocol + " · 数据库修订 " + m.SchemaRevision + "\n控制器 " + sightHealth(m.ControllerHealthy) + " · 任务 " + sightHealth(m.TasksHealthy) + " · 队列 " + sightHealth(m.QueueHealthy)
	rows := []upgrader.Component{item}
	if w := m.Worker; w != nil {
		worker := upgrader.NewComponent("sightcore-worker:"+m.InstanceID+":"+w.NodeID, "sightcore-worker", "SightCore 执行节点")
		worker.HostID = "未登记主机"
		worker.SightID, worker.NodeID = m.InstanceID, w.NodeID
		worker.Service = "worker · " + w.NodeID
		worker.Version = w.Version
		worker.Build = w.Build
		worker.Protocol = w.Protocol
		worker.Owner = m.InstanceID
		worker.CheckedAt = &now
		worker.Capabilities = []string{w.Runtime}
		if w.Architecture != "" {
			worker.Capabilities = append(worker.Capabilities, w.Architecture)
		}
		worker.Blocked = []string{"仅查看，需在节点所在主机完成授权登记"}
		worker.Notes = "部署方式 " + w.Deployment + " · 最近心跳未知"
		if w.Heartbeat != nil && !w.Heartbeat.IsZero() {
			worker.Notes = "部署方式 " + w.Deployment + " · 最近心跳 " + w.Heartbeat.UTC().Format(time.RFC3339)
		}
		if w.Protocol != m.ControllerProtocol {
			worker.Blocked = append(worker.Blocked, "节点协议与 Controller 不同，需核对兼容关系")
		}
		rows = append(rows, worker)
	}
	return rows
}

// sightComponents 在连接启用且明确检查时探测，其余读取只返回当前配置修订的内存快照。
func (uc *Usecase) sightComponents(ctx context.Context, check bool) []upgrader.Component {
	inv := &uc.sightInventory
	if inv.store == nil {
		return nil
	}
	cfg, err := inv.store.Connection(ctx)
	if err != nil || !cfg.Enabled {
		return nil
	}
	inv.mu.Lock()
	if inv.revision != cfg.Revision {
		inv.revision = cfg.Revision
		inv.rows = []upgrader.Component{sightControl()}
	}
	rows := slices.Clone(inv.rows)
	if !check || inv.checking || uc.upgrade != nil && uc.upgrade.Policy().Source == "offline" {
		inv.mu.Unlock()
		return rows
	}
	inv.checking = true
	inv.mu.Unlock()
	probe, cancel := context.WithTimeout(ctx, 6*time.Second)
	runtime, err := inv.store.Runtime(probe, cfg.Revision)
	cancel()
	current, changed := inv.store.Connection(ctx)
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.checking = false
	if changed != nil || !current.Enabled || current.Revision != cfg.Revision || inv.revision != cfg.Revision {
		return nil
	}
	if err == nil {
		rows = sightRows(runtime, time.Now().UTC())
	} else {
		msg := "SightCore 暂不可达，请检查连接。版本和时间如有显示，来自上次成功检查。"
		var remote *sc.RemoteError
		switch {
		case errors.Is(err, sc.ErrRuntimeIdentity):
			msg = "SightCore 身份或运行清单不匹配，请核对平台连接。"
		case errors.As(err, &remote) && (remote.Status == http.StatusUnauthorized || remote.Status == http.StatusForbidden):
			msg = "SightCore 服务凭据被拒绝，或没有读取清单的权限。"
		case errors.As(err, &remote) && remote.Status == http.StatusNotFound:
			msg = "SightCore 当前版本未提供对应接口。"
		}
		for i := range rows {
			rows[i].Error = msg
		}
	}
	inv.rows = rows
	return slices.Clone(rows)
}
