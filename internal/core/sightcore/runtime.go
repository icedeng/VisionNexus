package sightcore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"time"
)

// RuntimeSummary 只携带升级中心可以展示的软件身份，不能用于授权部署。
type RuntimeSummary struct {
	Version      string
	Contract     string
	Capabilities []string
	Manifest     *RuntimeManifest
}

type RuntimeManifest struct {
	InstanceID         string         `json:"instance_id"`
	SoftwareVersion    string         `json:"software_version"`
	Build              string         `json:"build"`
	Contract           string         `json:"contract_version"`
	ControllerProtocol string         `json:"controller_protocol"`
	ControllerHealthy  *bool          `json:"controller_healthy"`
	SchemaRevision     string         `json:"schema_revision"`
	Deployment         string         `json:"deployment"`
	TasksHealthy       *bool          `json:"tasks_healthy"`
	QueueHealthy       *bool          `json:"queue_healthy"`
	Worker             *RuntimeWorker `json:"worker"`
}

type RuntimeWorker struct {
	NodeID       string     `json:"node_id"`
	Version      string     `json:"software_version"`
	Build        string     `json:"build"`
	Protocol     string     `json:"protocol"`
	Runtime      string     `json:"runtime"`
	Architecture string     `json:"architecture"`
	Deployment   string     `json:"deployment"`
	Heartbeat    *time.Time `json:"last_heartbeat_at"`
}

var runtimeLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,127}$`)
var runtimeNode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,99}$`)
var ErrRuntimeIdentity = errors.New("SightCore 服务身份或版本清单不匹配")

// Runtime 复用既有服务凭据与受限连接。三次请求绑定同一配置修订，不读取管理令牌或模型配置。
func (s *Store) Runtime(ctx context.Context, revision int) (RuntimeSummary, error) {
	var result RuntimeSummary
	cfg, err := s.Connection(ctx)
	if err != nil || !cfg.Enabled || cfg.Revision != revision {
		return result, ErrUnavailable
	}
	read := func(path string, dst any) error {
		resp, e := s.requestWith(ctx, cfg, http.MethodGet, path, nil, "application/json", "", "visionnexus:upgrade-inventory", false)
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return &RemoteError{Status: resp.StatusCode}
		}
		raw, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		if e != nil || len(raw) > 1<<20 || json.Unmarshal(raw, dst) != nil {
			return ErrRuntimeIdentity
		}
		return nil
	}
	var id serviceIdentity
	if err = read("/v1/identity", &id); err != nil {
		return result, err
	}
	if owner, e := id.owner(); e != nil || owner != cfg.IntegrationID {
		return result, ErrRuntimeIdentity
	}
	var caps struct {
		Version         string   `json:"software_version"`
		Contract        string   `json:"contract_version"`
		Backends        []string `json:"backends"`
		ManifestVersion string   `json:"runtime_manifest_version"`
		Features        []string `json:"features"`
		Worker          struct {
			Remote bool `json:"remote_worker_enrollment"`
		} `json:"worker_deployment"`
		Outputs struct {
			Recording bool `json:"event_recording"`
		} `json:"optional_outputs"`
	}
	if err = read("/v1/capabilities", &caps); err != nil {
		return result, err
	}
	if !runtimeLabel.MatchString(caps.Version) || !runtimeLabel.MatchString(caps.Contract) {
		return result, ErrRuntimeIdentity
	}
	result.Version, result.Contract = caps.Version, caps.Contract
	if caps.Worker.Remote {
		result.Capabilities = append(result.Capabilities, "支持远端节点接入")
	}
	if caps.Outputs.Recording {
		result.Capabilities = append(result.Capabilities, "支持事件录像")
	}
	for _, backend := range caps.Backends {
		if runtimeLabel.MatchString(backend) && len(result.Capabilities) < 16 {
			result.Capabilities = append(result.Capabilities, backend)
		}
	}
	if caps.ManifestVersion != "v1" && !(caps.ManifestVersion == "" && slices.Contains(caps.Features, "runtime_manifest_v1")) {
		return result, nil
	}
	var manifest RuntimeManifest
	if err = read("/v1/runtime-manifest", &manifest); err != nil {
		return result, err
	}
	if manifest.SoftwareVersion != caps.Version || manifest.Contract != caps.Contract {
		return result, ErrRuntimeIdentity
	}
	labels := []string{manifest.InstanceID, manifest.Build, manifest.ControllerProtocol, manifest.SchemaRevision, manifest.Deployment}
	if w := manifest.Worker; w != nil {
		if !runtimeNode.MatchString(w.NodeID) {
			return result, ErrRuntimeIdentity
		}
		labels = append(labels, w.Version, w.Build, w.Protocol, w.Runtime, w.Deployment)
		if w.Architecture != "" {
			labels = append(labels, w.Architecture)
		}
	}
	for _, label := range labels {
		if !runtimeLabel.MatchString(label) {
			return result, ErrRuntimeIdentity
		}
	}
	result.Manifest = &manifest
	return result, nil
}
