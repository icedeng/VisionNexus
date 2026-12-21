// Package ota 保留历史版本查询接口。实际签名升级由 internal/upgrader 负责。
package ota

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const LastVersionURL = "https://api.github.com/repos/%s/releases/latest"

type ReleaseInfo struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
}

type OTA struct {
	repoName, filename string
	err                error
	onProgress         func(int64, int64)
}

func cleanRepoName(value string) string {
	for _, prefix := range []string{"https://", "http://", "github.com/", "api.github.com/repos/"} {
		value = strings.TrimPrefix(value, prefix)
	}
	return value
}
func NewOTA(name, file string) *OTA                           { return &OTA{repoName: cleanRepoName(name), filename: file} }
func (o *OTA) SetProgressCallback(fn func(int64, int64)) *OTA { o.onProgress = fn; return o }
func (o *OTA) Error() error                                   { return o.err }

// Download 保持历史空操作，不触发文件写入。
func (o *OTA) Download() *OTA { return o }
func (o *OTA) getDownloadLink() string {
	target, _ := url.JoinPath("https://github.com/"+o.repoName, "releases/latest/download/", o.filename)
	return target
}
func (o *OTA) GetLastVersion() (string, string, error) { return GetLastVersion(o.repoName) }
func GetLastVersion(name string) (string, string, error) {
	client := http.Client{Timeout: 10 * time.Second}
	var info ReleaseInfo
	err := readRelease(&client, fmt.Sprintf(LastVersionURL, cleanRepoName(name)), &info)
	if err != nil {
		return "", "", err
	}
	return info.TagName, info.Body, nil
}
func readRelease(client *http.Client, endpoint string, out *ReleaseInfo) error {
	query, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("创建请求失败: %w", err)
	}
	query.Header.Set("Accept", "application/vnd.github+json")
	reply, err := client.Do(query)
	if err != nil {
		return fmt.Errorf("请求失败: %w", err)
	}
	defer reply.Body.Close()
	if code := reply.StatusCode; code != http.StatusOK {
		return fmt.Errorf("请求失败，状态码: %d", code)
	}
	if err := json.NewDecoder(reply.Body).Decode(out); err != nil {
		return fmt.Errorf("解析响应失败: %w", err)
	}
	return nil
}
