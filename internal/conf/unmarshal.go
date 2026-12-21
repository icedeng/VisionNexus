package conf

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// SetupConfig 读取后收紧配置文件权限，再应用兼容规则。
func SetupConfig(v any, path string) error {
	b, err := os.ReadFile(path)
	if err == nil {
		err = os.Chmod(path, 0600)
	}
	if err == nil {
		err = toml.Unmarshal(b, v)
	}
	if err != nil {
		return err
	}

	// 兼容升级前不存在 DeviceHistory 配置段的文件；只有显式配置 0 才表示不限制。
	if bootstrap, ok := v.(*Bootstrap); ok {
		var sections struct {
			Server struct {
				AI, Event struct{ RetainDays *int }
			}
			SIP struct {
				DeviceHistory *DeviceHistoryConfig
				SignalDigest  *SIPSignalDigest
			}
		}
		if err := toml.Unmarshal(b, &sections); err != nil {
			return err
		}
		// 旧版所有事件共用 Server.AI 的保留期限。新配置显式设置时优先，包括 0。
		if sections.Server.Event.RetainDays == nil && sections.Server.AI.RetainDays != nil {
			bootstrap.Server.Event.RetainDays = *sections.Server.AI.RetainDays
		}
		if sections.SIP.DeviceHistory == nil {
			bootstrap.Sip.DeviceHistory = DeviceHistoryConfig{MaxRecords: 1000, MaxDays: 30}
		}
		if sections.SIP.SignalDigest == nil {
			bootstrap.Sip.SignalDigest = DefaultConfig().Sip.SignalDigest
		}
		if err := bootstrap.LegacyAPI.validate(); err != nil {
			return err
		}
		if err := validateSnapshotEndpoint(bootstrap.Media, bootstrap.Server.HTTP.Port); err != nil {
			return err
		}
		if err := ValidateSIPConfig(bootstrap.Sip); err != nil {
			return err
		}
	}
	return nil
}

func validateSnapshotEndpoint(media Media, httpPort int) error {
	port := media.GBSnapshotListenPort
	if port < 0 || port > 65535 || (port != 0 && port == httpPort) {
		return fmt.Errorf("Media.GBSnapshotListenPort 必须为 0 或与主 HTTP 端口不同的 1–65535 端口")
	}
	base := strings.TrimSpace(media.GBSnapshotBaseURL)
	if base == "" {
		return nil
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(base, "?#\r\n") || strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("Media.GBSnapshotBaseURL 须为设备可达的 HTTP(S) 地址，不能包含账号、查询参数或片段")
	}
	if u.Port() != "" {
		if n, err := strconv.Atoi(u.Port()); err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("Media.GBSnapshotBaseURL 端口无效")
		}
	}
	return nil
}

// WriteConfig 使用同目录私有临时文件，完整编码并关闭成功后再替换配置。
func WriteConfig(v any, path string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	encodeErr := toml.NewEncoder(file).SetIndentTables(true).Encode(v)
	closeErr := file.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}
