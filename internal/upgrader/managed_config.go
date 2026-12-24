package upgrader

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

const mediaConfig = "data/zlm-config/config.ini"

// 仅从升级前的 on_play 推导回调，保留主机、端口、节点和完整查询参数。
// 首次启用流量回调时，ZLM 会将 LF 转为 CRLF 并重写末尾空行。
func expectedFlowConfig(before, after []byte, rollback bool) bool {
	if len(before) > 4<<20 || len(after) > 4<<20 {
		return false
	}
	lines := strings.Split(strings.TrimRight(strings.ReplaceAll(string(before), "\r\n", "\n"), "\n"), "\n")
	section, play, threshold, flow := "", "", -1, -1
	for i, line := range lines {
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch section + key {
		case "[general]flowThreshold":
			// 旧版回退后可能已保留 0，重试时只需启用回调。
			if threshold >= 0 || (value != "1024" && value != "0") {
				return false
			}
			threshold = i
		case "[hook]on_flow_report":
			if flow >= 0 || value != "" {
				return false
			}
			flow = i
		case "[hook]on_play":
			if play != "" || value == "" {
				return false
			}
			play = value
		}
	}
	u, err := url.Parse(play)
	if threshold < 0 || flow < 0 || err != nil || u.Scheme != "http" || u.Hostname() == "" ||
		u.User != nil || u.Path != "/webhook/on_play" || u.RawPath != "" || u.Fragment != "" {
		return false
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 2 || query.Get("media_server_id") != "local" || query.Get("secret") == "" || query.Encode() != u.RawQuery || len(query["secret"]) != 1 || len(query["media_server_id"]) != 1 {
		return false
	}
	lines[threshold] = "flowThreshold=0"
	// 旧版会清空回调，但不写回阈值。回退后仅接受这种结果或原始配置。
	if !rollback {
		u.Path = "/webhook/on_flow_report"
		lines[flow] = "on_flow_report=" + u.String()
	}
	for _, sep := range []string{"\r\n", "\n"} {
		expected := strings.Join(lines, sep)
		if strings.TrimRight(string(after), "\r\n") == expected {
			return true
		}
	}
	return false
}

// 预检、切换前与备份仍逐字节校验。仅在切换后的摘要不一致时读取可信快照。
func (a *Agent) checkConfig(t *Task, observed string, rollback bool) error {
	if observed == t.Before.Config {
		return nil
	}
	unknown := errors.New("配置文件与预期不一致，无法复核配置快照")
	if !idPattern.MatchString(t.ID) || t.Backup != "web-"+t.ID || t.DeploymentHash != a.deploymentHash() {
		return unknown
	}
	original, err := readConfigArchive(filepath.Join(a.Root, "backups", t.Backup, "config.tar.gz"))
	if err != nil || (a.Deployment.Mode != "native" && Digest(original[".env"]) != t.Before.Env) {
		return unknown
	}
	delete(original, ".env")
	if original.digest() != t.Before.Config {
		return unknown
	}
	current, err := a.configFiles()
	if err != nil || current.digest() != observed {
		return unknown
	}
	var changed []string
	for path, b := range original {
		if now, ok := current[path]; !ok || !bytes.Equal(now, b) {
			changed = append(changed, path)
		}
	}
	for path := range current {
		if _, ok := original[path]; !ok {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	if len(changed) == 1 && changed[0] == mediaConfig &&
		(a.Deployment.Mode == "standalone" || a.Deployment.Mode == "production") &&
		semver.Compare(t.Version, "v1.0.1-beta.7.0") >= 0 &&
		expectedFlowConfig(original[mediaConfig], current[mediaConfig], rollback) {
		return nil
	}
	for i, path := range changed {
		switch path {
		case mediaConfig, "data/zlm.ini", "data/configs/config.toml", "configs/config.toml", "data/config.toml":
			changed[i] += configDifference(original[path], current[path])
		case "docker-compose.yml", "postgres-init.sh":
		default:
			changed[i] = "其他配置或密钥文件"
		}
	}
	return fmt.Errorf("配置文件与预期不一致（%s）", strings.Join(slices.Compact(changed), "、"))
}

// 日志与任务历史只展示字段名，不写出回调参数、证书或密钥内容。
func configDifference(before, after []byte) string {
	if len(before) > 4<<20 || len(after) > 4<<20 {
		return ""
	}
	keys := func(data []byte) map[string]string {
		fields := map[string]string{}
		section := ""
		for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				section = strings.Trim(line, "[]")
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			key = strings.TrimSpace(key)
			if ok && serviceName.MatchString(section) && serviceName.MatchString(key) {
				fields[section+"."+key] = value
			}
		}
		return fields
	}
	old, now := keys(before), keys(after)
	var diff []string
	for k, v := range old {
		if n, ok := now[k]; !ok || v != n {
			diff = append(diff, k)
		}
	}
	for k := range now {
		if _, ok := old[k]; !ok {
			diff = append(diff, k)
		}
	}
	if len(diff) == 0 {
		return "（请核对文件内容和格式）"
	}
	slices.Sort(diff)
	return "（" + strings.Join(diff[:min(5, len(diff))], "、") + "）"
}
