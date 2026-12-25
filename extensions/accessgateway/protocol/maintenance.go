package protocol

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"time"
)

const MaintenanceCapability = "gateway_maintenance_v1"

// MaintenancePlan 只传递目标身份和摘要。Nonce 由宿主机生成，跨重连保持不变。
type MaintenancePlan struct {
	PlanID        string `json:"plan_id"`
	InstanceID    string `json:"instance_id"`
	GatewayID     string `json:"gateway_id"`
	OwnerID       string `json:"owner_id"`
	TargetVersion string `json:"target_version"`
	SHA256        string `json:"sha256"`
	Nonce         string `json:"nonce"`
	Revision      string `json:"revision"`
	NotBefore     int64  `json:"not_before,omitempty"`
	WindowEnd     int64  `json:"window_end,omitempty"`
}

func (p MaintenancePlan) Valid() bool {
	if p.NotBefore != 0 || p.WindowEnd != 0 {
		if p.NotBefore < 1 || p.WindowEnd <= p.NotBefore || p.WindowEnd-p.NotBefore > 25*3600 || p.WindowEnd > 253402300799 {
			return false
		}
	}
	_, err := Decimal(p.Revision).Int64()
	return err == nil && ValidID(p.Nonce) && ValidGatewayID(p.GatewayID) && p.OwnerID != "" && len(p.OwnerID) <= 64 && len(p.PlanID) > 0 && len(p.PlanID) <= 128 && len(p.InstanceID) > 0 && len(p.InstanceID) <= 128 && len(p.TargetVersion) > 0 && len(p.TargetVersion) <= 128 && ValidHash(p.SHA256)
}
func (p MaintenancePlan) InWindow(now time.Time) bool {
	return p.WindowEnd == 0 || now.Unix() >= p.NotBefore && now.Unix() < p.WindowEnd
}

// MaintenanceGrant 与发行签名分离。授权、停机许可与恢复结果不能混用。
type MaintenanceGrant struct {
	Plan         MaintenancePlan `json:"plan"`
	Phase        string          `json:"phase"`
	Generation   string          `json:"generation"`
	Epoch        string          `json:"epoch"`
	OwnerVersion string          `json:"owner_version"`
	Expires      int64           `json:"expires"`
	Signature    string          `json:"signature"`
}

func (g MaintenanceGrant) message() []byte {
	g.Signature = ""
	b, _ := json.Marshal(g)
	return append([]byte("visionnexus.gateway.maintenance.v1\n"), b...)
}
func (g *MaintenanceGrant) Sign(key ed25519.PrivateKey) {
	g.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, g.message()))
}
func (g MaintenanceGrant) Verify(key ed25519.PublicKey, p MaintenancePlan, phase, generation, epoch, ownerVersion string, now time.Time) bool {
	sig, e := base64.StdEncoding.DecodeString(g.Signature)
	limit := now.Add(16 * time.Minute).Unix()
	if phase == "approved" && p.WindowEnd != 0 {
		limit = p.WindowEnd
	}
	if (phase == "approved" || phase == "ready") && !p.InWindow(now) {
		return false
	}
	return e == nil && len(key) == ed25519.PublicKeySize && p.Valid() && g.Plan == p && g.Phase == phase && g.Generation == generation && g.Epoch == epoch && g.OwnerVersion == ownerVersion && g.Expires > now.Unix() && g.Expires <= limit && ed25519.Verify(key, g.message(), sig)
}

type MaintenanceQuery struct {
	OwnerVersion string            `json:"owner_version"`
	Grant        *MaintenanceGrant `json:"grant"`
}
type MaintenanceState struct {
	Plan  *MaintenancePlan  `json:"plan"`
	Phase string            `json:"phase"`
	Grant *MaintenanceGrant `json:"grant"`
}

func (s MaintenanceState) Frozen() bool {
	switch s.Phase {
	case "draining", "ready", "switching", "verifying", "resume", "abort":
		return true
	}
	return false
}

type MaintenanceStatus struct {
	State        MaintenanceState `json:"state"`
	GatewayID    string           `json:"gateway_id"`
	OwnerID      string           `json:"owner_id"`
	OwnerVersion string           `json:"owner_version"`
	Generation   string           `json:"generation"`
	Epoch        string           `json:"epoch"`
	Revision     string           `json:"revision"`
	Version      string           `json:"version"`
	Connected    bool             `json:"connected"`
	Draining     bool             `json:"draining"`
	Idle         bool             `json:"idle"`
}

// LocalMaintenance 仅用于宿主代理的专属 Unix Socket，不能作为 WSS 请求。
type LocalMaintenance struct {
	Action string           `json:"action"`
	Plan   *MaintenancePlan `json:"plan"`
}
