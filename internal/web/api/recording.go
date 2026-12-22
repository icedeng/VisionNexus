package api

import (
	"context"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/grafov/m3u8"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/recording/store/recordingdb"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

// RecordingAPI 为 http 提供业务方法
type RecordingAPI struct {
	recordingCore recording.Core
	conf          *conf.Bootstrap
}

// NewRecordingStore 创建录像存储层
func NewRecordingStore(db *gorm.DB) recording.Storer {
	return recordingdb.NewDB(db)
}

// NewRecordingCore 创建录像管理核心服务
// 依赖 recording.SMSProvider 接口而非 sms.Core，避免循环依赖
func NewRecordingCore(
	store recording.Storer,
	cfg *conf.Bootstrap,
	provider recording.SMSProvider,
	ipcProvider recording.IPCProvider,
	playProvider recording.PlayProvider,
) (recording.Core, func()) {
	core := recording.NewCore(store,
		recording.WithConfig(&cfg.Server.Recording),
		recording.WithSMSProvider(provider),
		recording.WithIPCProvider(ipcProvider),
		recording.WithPlayProvider(playProvider),
	)

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := core.BackfillLocalRecordings(ctx); err != nil {
			slog.WarnContext(ctx, "旧录像本地归属回填未完成", "err", err)
		}
		core.StartCleanupWorker(ctx)
	}()
	syncDone := core.StartRecordingSyncLoop(ctx)

	return core, func() {
		cancel()
		wg.Wait()
		<-syncDone
	}
}

func NewRecordingAPI(core recording.Core, conf *conf.Bootstrap) RecordingAPI {
	return RecordingAPI{recordingCore: core, conf: conf}
}

// recordingIDInput 录像 ID 路径参数
type recordingIDInput = resourceID[int64]

// updateRecordingInput 更新录像的请求参数（路径 ID + 请求体）
type updateRecordingInput struct {
	ID int64 `uri:"id" binding:"required"`
	recording.EditRecordingInput
}

func RegisterRecording(g gin.IRouter, api RecordingAPI, handler ...gin.HandlerFunc) {
	index := g.Group("/recordings", handler...)
	index.GET("", web.WrapH(api.listRecordings))
	index.GET("/timeline", web.WrapH(api.getTimeline))
	index.GET("/monthly", web.WrapH(api.getMonthlyStats))
	index.GET("/channels/:cid/index.m3u8", api.channelPlaylist)
	item := index.Group("/:id")
	item.GET("", web.WrapH(api.getRecording))
	item.PUT("", web.WrapH(api.updateRecording))
	item.DELETE("", web.WrapH(api.deleteRecording))
	for _, endpoint := range []struct {
		path  string
		serve gin.HandlerFunc
	}{{"/file", api.recordingFile}, {"/download", api.downloadRecording}} {
		item.GET(endpoint.path, endpoint.serve)
		item.HEAD(endpoint.path, endpoint.serve)
	}

	// 录像文件服务使用统一路径解析，拒绝目录穿越及指向根目录外的符号链接。
	// 路径格式: /static/recordings/xxx.mp4?token=xxx
	// Gin Static 支持 HTTP Range 请求，实现边下载边播放（秒播）
	if api.conf != nil && api.conf.Server.Recording.StorageDir != "" {
		slog.Info("注册录像静态文件服务", "path", "/static/recordings", "dir", api.conf.Server.Recording.StorageDir)
		g.Group("/static", handler...).GET("/recordings/*path", api.serveRecordingFile)
	}
}

func (a RecordingAPI) serveRecordingFile(c *gin.Context) {
	requestPath := strings.TrimPrefix(c.Param("path"), "/")
	filePath, err := a.recordingCore.ResolvePath(requestPath)
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"code": 1, "msg": "invalid recording path"})
		return
	}
	info, err := os.Stat(filePath)
	if err != nil || !info.Mode().IsRegular() {
		c.JSON(http.StatusNotFound, gin.H{"code": 1, "msg": "recording file not found"})
		return
	}
	c.File(filePath)
}

// 保留原字符串字段，补充与时间轴一致的绝对时间，避免浏览器按本地时区误读。
type recordingItem struct {
	*recording.Recording
	StartMs int64 `json:"start_ms"`
	EndMs   int64 `json:"end_ms"`
}

func newRecordingItem(row *recording.Recording) recordingItem {
	return recordingItem{Recording: row, StartMs: row.StartedAt.UnixMilli(), EndMs: row.EndedAt.UnixMilli()}
}

// listRecordings 分页查询录像列表
func (a RecordingAPI) listRecordings(c *gin.Context, in *recording.FindRecordingInput) (SwaggerRecordingsResponse, error) {
	rows, total, err := a.recordingCore.ListRecordings(web.WithContext(c.Request), in)
	if err != nil {
		return SwaggerRecordingsResponse{}, err
	}
	items := make([]recordingItem, len(rows))
	for i, row := range rows {
		items[i] = newRecordingItem(row)
	}
	return SwaggerRecordingsResponse{
		Items: items, Total: total, RecordingEnabled: a.recordingCore.IsEnabled(),
	}, nil
}

// getTimeline 获取时间轴数据
func (a RecordingAPI) getTimeline(c *gin.Context, in *recording.TimelineInput) (any, error) {
	items, err := a.recordingCore.GetTimeline(c.Request.Context(), in)
	return gin.H{"items": items}, err
}

func (a RecordingAPI) getRecording(c *gin.Context, in *recordingIDInput) (recordingItem, error) {
	row, err := a.recordingCore.GetRecording(c.Request.Context(), in.ID)
	if err != nil {
		return recordingItem{}, err
	}
	return newRecordingItem(row), nil
}

func (a RecordingAPI) updateRecording(c *gin.Context, in *updateRecordingInput) (*recording.Recording, error) {
	return a.recordingCore.UpdateRecording(c.Request.Context(), &in.EditRecordingInput, in.ID)
}

func (a RecordingAPI) deleteRecording(c *gin.Context, in *recordingIDInput) (*recording.Recording, error) {
	return a.recordingCore.DeleteRecording(c.Request.Context(), in.ID)
}

// getMonthlyStats 获取月度录像统计
func (a RecordingAPI) getMonthlyStats(c *gin.Context, in *recording.MonthlyStatsInput) (*recording.MonthlyStatsOutput, error) {
	return a.recordingCore.GetMonthlyStats(c.Request.Context(), in)
}

// downloadRecording 下载录像文件
func (a RecordingAPI) downloadRecording(c *gin.Context) { a.serveRecordingByID(c, true) }
func (a RecordingAPI) recordingFile(c *gin.Context)     { a.serveRecordingByID(c, false) }

func (a RecordingAPI) serveRecordingByID(c *gin.Context, download bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 1, "msg": "invalid recording id"})
		return
	}
	rec, err := a.recordingCore.GetRecording(c.Request.Context(), id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 1, "msg": "recording not found"})
		return
	}
	file, err := a.recordingCore.RecordingFile(c.Request.Context(), rec)
	if err != nil {
		if os.IsNotExist(err) {
			c.JSON(http.StatusNotFound, gin.H{"code": 1, "msg": "recording file not found"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"code": 1, "msg": err.Error()})
		}
		return
	}
	if download {
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(file)}))
	}
	c.Header("Cache-Control", "private, no-store")
	// ServeFile/ServeContent 支持 Range、If-Range、HEAD；浏览器永远只访问平台鉴权地址。
	c.File(file)
}

func (a RecordingAPI) channelPlaylist(c *gin.Context) {
	fail := func(status int, message string) { c.JSON(status, gin.H{"code": 1, "msg": message}) }
	channel := c.Param("cid")
	if channel == "" {
		fail(400, "cid is required")
		return
	}
	ms := func(key string) int64 { v, _ := strconv.ParseInt(c.Query(key), 10, 64); return v }
	start, end := ms("start_ms"), ms("end_ms")
	if start <= 0 || start >= end {
		fail(400, "start_ms and end_ms are required")
		return
	}
	rows, err := a.recordingCore.RecordingsInRange(web.WithContext(c.Request), channel, start, end)
	switch {
	case err != nil:
		fail(500, err.Error())
	case len(rows) == 0:
		fail(404, "no recordings found in time range")
	default:
		c.Header("Cache-Control", "no-cache")
		c.Header("Content-Type", "application/vnd.apple.mpegurl")
		c.String(http.StatusOK, a.generateM3U8WithToken(rows, "", c.Query("token")))
	}
}

// 片段以平台录像 ID 寻址，避免改绑后把历史请求发给当前节点。
func (a RecordingAPI) generateM3U8WithToken(rows []*recording.Recording, _ string, token string) string {
	if len(rows) == 0 {
		return ""
	}
	list, err := m3u8.NewMediaPlaylist(0, uint(len(rows)))
	if err != nil {
		return ""
	}
	list.MediaType = m3u8.VOD
	ordered := slices.Clone(rows)
	slices.SortStableFunc(ordered, func(a, b *recording.Recording) int { return a.StartedAt.Time.Compare(b.StartedAt.Time) })
	suffix := ""
	if token != "" {
		suffix = "?token=" + url.QueryEscape(token)
	}
	for index, record := range ordered {
		// 每个 fMP4 分片的解码时间独立。
		if err := list.AppendSegment(&m3u8.MediaSegment{
			URI:           fmt.Sprintf("/recordings/%d/file%s", record.ID, suffix),
			Duration:      record.Duration,
			Discontinuity: index > 0,
		}); err != nil {
			return ""
		}
	}
	list.Close()
	return list.String()
}
