package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/ixugo/goddd/pkg/reason"
)

type cascadeConfigItem struct {
	Platform conf.SIPUpstream    `json:"platform"`
	Secrets  SIPPeerSecretStatus `json:"secrets"`
	Revision string              `json:"revision"`
}

type cascadeConfigOutput struct {
	Items       []cascadeConfigItem `json:"items"`
	LocalID     string              `json:"local_id"`
	LocalDomain string              `json:"local_domain"`
	LocalHost   string              `json:"local_host"`
	Port        int                 `json:"port"`
	TLSPort     int                 `json:"tls_port"`
	EnableTLS   bool                `json:"enable_tls"`
}

type cascadeConfigInput struct {
	Action                string            `json:"action" binding:"required,oneof=create update enable disable delete" enums:"create,update,enable,disable,delete"`
	Revision              string            `json:"revision"` // 新增时省略，其他操作使用列表中目标平台的版本。
	Platform              *conf.SIPUpstream `json:"platform"` // 新增和编辑时提交完整单个平台配置，密码和摘要密钥留空时保留。
	ClearPassword         bool              `json:"clear_password"`
	ClearSignalDigestSeed bool              `json:"clear_signal_digest_seed"`
}

func cascadeConfig(cfg conf.SIP) cascadeConfigOutput {
	out := cascadeConfigOutput{
		Items:   make([]cascadeConfigItem, 0, len(cfg.Upstreams)),
		LocalID: cfg.ID, LocalDomain: cfg.Domain, LocalHost: cfg.Host,
		Port: cfg.Port, TLSPort: cfg.TLSPort, EnableTLS: cfg.EnableTLS,
	}
	for index, platform := range cfg.Upstreams {
		secrets := SIPPeerSecretStatus{PasswordConfigured: platform.Password != "", SignalDigestSeedConfigured: platform.SignalDigestSeed != ""}
		platform.Password, platform.SignalDigestSeed = "", ""
		item := cascadeConfigItem{Platform: platform, Secrets: secrets}
		// 只对脱敏内容计算版本。位置用于区分旧配置中同名或未命名的停用平台。
		data, _ := json.Marshal(item)
		item.Revision = fmt.Sprintf("%d-%x", index, sha256.Sum256(data))
		out.Items = append(out.Items, item)
	}
	return out
}

// getCascadeConfig 只返回级联档案及本地注册默认值，不下发全局接入密码。
// @Summary 查询所有上级平台配置及本机注册默认值
// @Tags Config
// @Produce json
// @Security BearerAuth
// @Success 200 {object} cascadeConfigOutput
// @Router /configs/info/cascade [get]
func (a ConfigAPI) getCascadeConfig(_ *gin.Context, _ *struct{}) (cascadeConfigOutput, error) {
	if a.conf == nil {
		return cascadeConfigOutput{}, reason.ErrServer.WithMsg("系统配置不可用")
	}
	a.sipMu.RLock()
	defer a.sipMu.RUnlock()
	return cascadeConfig(a.currentSIP()), nil
}

// updateCascadeConfig godoc
// @Summary 新增、编辑、启停或删除单个上级平台
// @Tags Config
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body cascadeConfigInput true "上级平台操作"
// @Success 200 {object} cascadeConfigOutput
// @Failure 400 {object} SwaggerErrorResponse
// @Router /configs/info/cascade [put]
func (a ConfigAPI) updateCascadeConfig(_ *gin.Context, in *cascadeConfigInput) (cascadeConfigOutput, error) {
	if a.conf == nil {
		return cascadeConfigOutput{}, reason.ErrServer.WithMsg("系统配置不可用")
	}
	a.sipMu.Lock()
	defer a.sipMu.Unlock()
	current := a.currentSIP()
	next := current
	next.Upstreams = slices.Clone(current.Upstreams)
	index := -1
	if in.Action != "create" {
		index = slices.IndexFunc(cascadeConfig(current).Items, func(item cascadeConfigItem) bool { return item.Revision == in.Revision })
		if index < 0 {
			return cascadeConfigOutput{}, reason.ErrBadRequest.WithMsg("平台配置已变化，请刷新列表后重新操作")
		}
	}
	switch in.Action {
	case "delete":
		next.Upstreams = slices.Delete(next.Upstreams, index, index+1)
	case "enable", "disable":
		next.Upstreams[index].Enabled = in.Action == "enable"
	case "create", "update":
		if in.Platform == nil || strings.TrimSpace(in.Platform.Name) == "" {
			return cascadeConfigOutput{}, reason.ErrBadRequest.WithMsg("请填写平台名称")
		}
		item := *in.Platform
		item.Name = strings.TrimSpace(item.Name)
		for i, other := range current.Upstreams {
			name := strings.TrimSpace(other.Name)
			if name == "" {
				name = strings.TrimSpace(other.ServerID)
			}
			if i != index && name == item.Name {
				return cascadeConfigOutput{}, reason.ErrBadRequest.WithMsg("平台名称已存在，请使用其他名称")
			}
		}
		if index < 0 {
			next.Upstreams = append(next.Upstreams, item)
		} else {
			// 只从原档案继承密钥，新增、改名时均不按其他平台的地址匹配。
			previous := current.Upstreams[index]
			if in.ClearPassword {
				item.Password = ""
			} else if item.Password == "" {
				item.Password = previous.Password
			}
			if in.ClearSignalDigestSeed {
				item.SignalDigestSeed = ""
			} else if item.SignalDigestSeed == "" {
				item.SignalDigestSeed = previous.SignalDigestSeed
			}
			next.Upstreams[index] = item
		}
	default:
		return cascadeConfigOutput{}, reason.ErrBadRequest.WithMsg("无效的级联平台操作")
	}
	if !reflect.DeepEqual(current.Upstreams, next.Upstreams) {
		if _, err := a.saveSIPLocked(current, next, true); err != nil {
			return cascadeConfigOutput{}, err
		}
	}
	return cascadeConfig(next), nil
}
