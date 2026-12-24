// Package localstatus 在同机网关与管理端之间共享只读运行摘要，不参与 WSS 协议。
package localstatus

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/icedeng/VisionNexus/extensions/accessgateway/protocol"
)

const filename = "status.json"

// 只发布展示所需字段，不序列化启动配置、证书、租约或原始状态文件。
type Snapshot struct {
	GatewayID      string           `json:"gateway_id"`
	PlatformID     string           `json:"platform_id"`
	Build          string           `json:"build"`
	SampledAt      time.Time        `json:"sampled_at"`
	OwnerConnected bool             `json:"owner_connected"`
	Draining       bool             `json:"draining"`
	ConfigRevision protocol.Decimal `json:"config_revision"`
	PublicIP       string           `json:"public_ip"`
	SIPPort        int              `json:"sip_port"`
	WSSPort        int              `json:"wss_port"`
	TaskPort       int              `json:"task_port"`
	MediaPortStart int              `json:"media_port_start"`
	MediaPortEnd   int              `json:"media_port_end"`
	PortUsed       int              `json:"port_used"`
	CooldownMS     int              `json:"cooldown_ms"`
}

func Write(dir string, s Snapshot) error {
	f, err := os.CreateTemp(dir, ".gateway-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), filepath.Join(dir, filename))
}

func Read(dir string) (*Snapshot, error) {
	const limit = 8192
	invalid := errors.New("网关运行摘要无效")
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err = root.Lstat(filename)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid
	}
	f, err := root.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	var s Snapshot
	if err != nil || len(b) > limit || json.Unmarshal(b, &s) != nil ||
		!protocol.ValidGatewayID(s.GatewayID) || s.PlatformID == "" || s.ConfigRevision == "" || s.SampledAt.IsZero() ||
		net.ParseIP(s.PublicIP) == nil || s.SIPPort < 1 || s.SIPPort > 65535 ||
		s.WSSPort < 1 || s.WSSPort > 65535 || s.TaskPort < 0 || s.TaskPort > 65535 ||
		s.MediaPortStart < 1 || s.MediaPortEnd < s.MediaPortStart || s.MediaPortEnd > 65535 {
		return nil, invalid
	}
	return &s, nil
}
