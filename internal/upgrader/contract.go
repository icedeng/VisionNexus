package upgrader

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"time"
	_ "time/tzdata"

	"golang.org/x/mod/semver"
)

const AgentVersion = "v2.0.0"

func Digest(b []byte) string             { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func KeyID(key ed25519.PublicKey) string { return Digest(key)[:16] }

type Target struct {
	Version        string `json:"version"`
	Build          string `json:"build"`
	Mode           string `json:"mode"`
	OS             string `json:"os"`
	Architecture   string `json:"architecture"`
	Database       string `json:"database"`
	Schema         string `json:"schema"`
	RequiredSchema string `json:"required_schema"`
}

func (t Target) Artifact() string {
	switch t.Mode {
	case "quick":
		return "quick"
	case "production", "standalone":
		return "service"
	case "native":
		return "native"
	}
	return ""
}

type Proof struct {
	Build              string   `json:"build,omitempty"`
	ArtifactType       string   `json:"artifact_type,omitempty"`
	MinAgentVersion    string   `json:"min_agent_version,omitempty"`
	Size               int64    `json:"size,omitempty" format:"int64"`
	SHA256             string   `json:"sha256,omitempty"`
	KeyID              string   `json:"key_id,omitempty"`
	SchemaFrom         []string `json:"schema_from,omitempty"`
	SchemaTo           string   `json:"schema_to,omitempty"`
	RollbackCompatible bool     `json:"rollback_compatible,omitempty"`
	NoAutoMigrate      bool     `json:"no_auto_migrate,omitempty"`
	PublishedAt        string   `json:"published_at,omitempty"`
	Impact             string   `json:"impact,omitempty"`
	Grade              string   `json:"grade,omitempty"`
	FilesSHA256        string   `json:"files_sha256,omitempty"`
}

func (m Manifest) Block(t Target, automatic bool) string {
	switch {
	case m.Format != 2 || !m.NoAutoMigrate:
		return "缺少与产物绑定的结构证明或禁止自动迁移能力，需人工维护"
	case !semver.IsValid(m.MinAgentVersion) || semver.Compare(m.MinAgentVersion, AgentVersion) > 0:
		return "请先升级宿主机代理"
	case m.OS != t.OS || m.Architecture != t.Architecture:
		return "发布包仅适用于 " + m.OS + "/" + m.Architecture
	case t.Artifact() == "" || m.ArtifactType != t.Artifact():
		return "发布包与部署方式不匹配"
	case !m.CanInstall(t.Version):
		return "来源版本不受支持或目标版本未高于当前版本"
	case automatic && m.ReplacesVersion != "":
		return "版本重编号需要单独人工确认"
	case m.Migration || m.Grade != "normal" || !m.RollbackCompatible:
		return "含数据变更或无法安全回退，需人工维护"
	case t.Schema == "" || t.Schema != t.RequiredSchema || m.SchemaTo != t.Schema || !slices.Contains(m.SchemaFrom, t.Schema):
		return "实际数据库结构与来源或目标要求不符，需人工维护"
	}
	return ""
}

type Activity struct {
	Previews   int   `json:"previews"`
	Streams    int   `json:"streams"`
	Voice      int   `json:"voice"`
	Recordings int   `json:"recordings"`
	Evidence   int64 `json:"evidence"`
	Downloads  int   `json:"downloads"`
	Known      bool  `json:"known"`
}

func (b Activity) Block(auto bool) string {
	if !b.Known {
		return "无法确认媒体节点和业务状态"
	}
	if b.Recordings > 0 || b.Downloads > 0 || b.Evidence > 0 {
		return "存在录像、下载或取证写入，请等待结束"
	}
	if auto && (b.Streams+b.Voice+b.Previews > 0) {
		return "存在活跃业务，已跳过自动安装"
	}
	return ""
}

const maxBackupKeep = 100

type Probe struct {
	ComponentPolicy  *Policy  `json:"component_policy,omitempty"`
	PlatformSequence int64    `json:"platform_sequence,omitempty"`
	PlatformIndexSHA string   `json:"platform_index_sha,omitempty"`
	PlatformArchives []string `json:"platform_archives,omitempty"`
	AgentSHA         string   `json:"agent_sha,omitempty"`
	Target
	Activity          Activity       `json:"activity"`
	Storage           *StoragePolicy `json:"storage,omitempty"`
	BackupKeep        int            `json:"backup_keep,omitempty"`
	PolicyVersion     int64          `json:"policy_version"`
	PolicyHash        string         `json:"policy_hash"`
	AuthorizedArchive string         `json:"authorized_archive"`
	AutoInstall       bool           `json:"auto_install"`
	Guard             string         `json:"guard"`
}
type Preflight struct {
	ID        string    `json:"preflight_id"`
	PackageID string    `json:"package_id"`
	ExpiresAt time.Time `json:"expires_at"`
	Target
	Activity      Activity `json:"activity"`
	TargetVersion string   `json:"target_version"`
	Backup        string   `json:"backup"`
	Impact        string   `json:"impact"`
	Blocked       []string `json:"blocked_reasons"`
}
type Installation struct {
	PackageID       string `json:"package_id"`
	PreflightID     string `json:"preflight_id"`
	ReplacesVersion string `json:"replaces_version,omitempty"`
}
type Policy struct {
	Version   int64     `json:"version"`
	Actor     string    `json:"actor"`
	UpdatedAt time.Time `json:"updated_at"`
	Source    string    `json:"source"`
	Root      string    `json:"root"`
	Channel   string    `json:"channel"`
	AutoCheck bool      `json:"auto_check"`
	CheckTime string    `json:"check_time"`
	// 未指定计划的旧策略仍由 AutoCheck 控制每日检查，保持旧维护计划的序列化摘要。
	CheckSchedule       string         `json:"check_schedule,omitempty"`
	CheckWeekday        int            `json:"check_weekday,omitempty"`
	IntervalMinutes     int            `json:"interval_minutes,omitempty"`
	CheckOnLogin        bool           `json:"check_on_login,omitempty"`
	CheckOnStartup      bool           `json:"check_on_startup,omitempty"`
	Storage             *StoragePolicy `json:"storage,omitempty"`
	BackupKeep          int            `json:"backup_keep,omitempty" minimum:"0" maximum:"100"` // 保留最近的成功升级备份份数，0 表示全部保留
	Notify              bool           `json:"notify"`
	DisableBadge        bool           `json:"disable_badge,omitempty"`
	DisableLoginNotice  bool           `json:"disable_login_notice,omitempty"`
	DisableResultNotice bool           `json:"disable_result_notice,omitempty"`
	AutoDownload        bool           `json:"auto_download"`
	AutoInstall         bool           `json:"auto_install"`
	Zone                string         `json:"zone"`
	Start               string         `json:"start"`
	End                 string         `json:"end"`
}

func DefaultPolicy() Policy {
	return Policy{Source: "offline", Channel: "stable", Notify: true, Zone: "Asia/Shanghai", CheckTime: "01:00", Start: "02:00", End: "04:00"}
}
func (p Policy) Validate() error {
	if p.Storage != nil {
		if err := p.Storage.validate(); err != nil {
			return err
		}
	}
	if p.BackupKeep < 0 || p.BackupKeep > maxBackupKeep {
		return errors.New("升级备份保留数量应为 0 至 100，0 表示全部保留")
	}
	if !slices.Contains([]string{"official", "github", "private", "offline"}, p.Source) || !slices.Contains([]string{"stable", "beta"}, p.Channel) {
		return errors.New("更新来源或通道无效")
	}
	if p.Source == "offline" && (p.AutoCheck || p.AutoDownload || p.AutoInstall) || p.AutoDownload && !p.AutoCheck || p.AutoInstall && !p.AutoDownload {
		return errors.New("请确认同步停用依赖的自动检查、下载或安装")
	}
	if !slices.Contains([]string{"", "none", "daily", "weekly", "interval"}, p.CheckSchedule) ||
		p.AutoCheck != (p.schedule() != "none" || p.CheckOnLogin || p.CheckOnStartup) {
		return errors.New("自动检查开关与检查方式不一致")
	}
	if p.CheckSchedule == "weekly" && (p.CheckWeekday < 1 || p.CheckWeekday > 7) {
		return errors.New("请选择周一至周日")
	}
	if p.CheckSchedule == "interval" && (p.IntervalMinutes < 15 || p.IntervalMinutes > 10080) {
		return errors.New("检查间隔应为 15 至 10080 分钟")
	}
	if _, err := time.LoadLocation(p.Zone); err != nil || p.Zone == "" || p.Zone == "Local" {
		return errors.New("维护时区无效")
	}
	for _, s := range []string{p.CheckTime, p.Start, p.End} {
		if _, err := time.Parse("15:04", s); err != nil || len(s) != 5 {
			return errors.New("时间应为 HH:mm")
		}
	}
	if p.Start == p.End {
		return errors.New("窗口起止时间必须不同")
	}
	return nil
}

// Window 返回当前或下一次维护窗口。跨午夜仍按开始日去重，按当地日历处理夏令时。
func (p Policy) Window(now time.Time) (time.Time, time.Time) {
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	local := now.In(loc)
	at := func(day int, hm string) time.Time {
		h, _ := time.Parse("15:04", hm)
		return time.Date(local.Year(), local.Month(), local.Day()+day, h.Hour(), h.Minute(), 0, 0, loc)
	}
	delta := 0
	if p.End < p.Start {
		delta = 1
	}
	for day := -1; day <= 1; day++ {
		start, end := at(day, p.Start), at(day+delta, p.End)
		if end.After(now) && end.After(start) {
			return start, end
		}
	}
	return time.Time{}, time.Time{}
}

type TaskAudit struct {
	ComponentPlanID string   `json:"component_plan_id,omitempty"`
	Before          Site     `json:"before"`
	TargetEnv       string   `json:"target_env"`
	Schema          string   `json:"schema"`
	Build           string   `json:"build"`
	PreviousBuild   string   `json:"previous_build"`
	Actor           string   `json:"actor"`
	Source          string   `json:"source"`
	SHA256          string   `json:"sha256"`
	PolicyVersion   int64    `json:"policy_version,omitempty"`
	Window          string   `json:"window,omitempty"`
	KeyHash         string   `json:"key_hash,omitempty"`
	RequestHash     string   `json:"request_hash,omitempty"`
	Activity        Activity `json:"activity"`
	ResolvedBy      string   `json:"resolved_by,omitempty"`
	Reason          string   `json:"resolution,omitempty"`
	DeploymentHash  string   `json:"deployment_hash"`
}
