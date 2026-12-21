package api

import (
	"crypto/md5"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/recording"
)

// 仅为已有调用方保留纯视频兼容处理器，默认路由未挂载。
var videoOnlyFiles sync.Map

func (a RecordingAPI) serveVideoOnly(c *gin.Context) {
	fail := func(status int, msg string) { c.JSON(status, gin.H{"msg": msg, "code": 1}) }
	raw := c.Param("path")
	if raw == "" {
		fail(http.StatusBadRequest, "path is required")
		return
	}
	path, err := a.recordingCore.ResolvePath(raw)
	if err != nil {
		fail(http.StatusForbidden, "invalid path")
		return
	}
	if _, err = os.Stat(path); os.IsNotExist(err) {
		fail(http.StatusNotFound, "file not found")
		return
	}
	if hit, ok := videoOnlyFiles.Load(path); ok {
		if _, err = os.Stat(hit.(string)); err == nil {
			c.File(hit.(string))
			return
		}
	}
	result, err := a.createVideoOnlyFile(path)
	if err != nil {
		slog.Error("创建纯视频文件失败", "path", path, "err", err)
		fail(500, err.Error())
		return
	}
	videoOnlyFiles.Store(path, result)
	c.File(result)
}
func (a RecordingAPI) createVideoOnlyFile(input string) (string, error) {
	marker, err := a.recordingCore.ResolvePath(".video-cache/cache.mp4")
	if err != nil {
		return "", fmt.Errorf("解析缓存目录失败: %w", err)
	}
	dir := filepath.Dir(marker)
	if err = os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("创建缓存目录失败: %w", err)
	}
	file := filepath.Join(dir, fmt.Sprintf("%x.mp4", md5.Sum([]byte(input))))
	if _, err = os.Stat(file); err == nil {
		return file, nil
	}
	args := []string{"-y", "-i", input, "-an", "-c:v", "copy", "-movflags", "+faststart", file}
	if output, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("ffmpeg 执行失败: %w, output: %s", err, output)
	}
	return file, nil
}

// RegisterRecordingVideoOnly 注册纯视频静态文件服务
// 需要在 RegisterRecording 之后调用
func RegisterRecordingVideoOnly(g gin.IRouter, api RecordingAPI, handler ...gin.HandlerFunc) {
	// 纯视频文件服务
	// 路径: /static/recordings-video/*path
	g.GET("/static/recordings-video/*path", append(handler, api.serveVideoOnly)...)
}

// generateM3U8VideoOnly 生成指向纯视频文件的 M3U8
// HLS.js 使用这个版本播放视频，音频由前端单独处理
func (a RecordingAPI) generateM3U8VideoOnly(recordings []*recording.Recording, baseURL, token string) string {
	// 这里直接复用原有逻辑，但路径改为 /static/recordings-video/
	// ... 实现类似 generateM3U8WithToken
	return ""
}
