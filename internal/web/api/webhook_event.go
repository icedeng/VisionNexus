package api

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/pkg/thumbnail"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/system"
	"github.com/ixugo/goddd/pkg/web"
)

const maxEventTextBytes = 4096

func validEventText(value string) bool {
	return len(value) <= maxEventTextBytes
}

func validScore(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1
}

// onWebhookEvents 仅接收通过实例密钥鉴权的事件转发。
func (w WebHookAPI) onWebhookEvents(c *gin.Context) {
	ctx := c.Request.Context()
	var in webhookForwardInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 1, "msg": err.Error()})
		return
	}
	if strings.TrimSpace(in.CID) == "" || !validEventText(in.CID) || !validEventText(in.DID) || !validEventText(in.Label) ||
		!validEventText(in.Zones) || !validEventText(in.Model) || !validEventText(in.ImagePath) || !validScore(float64(in.Score)) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 1, "msg": "invalid event payload"})
		return
	}

	w.log.InfoContext(ctx, "webhook forward event received", "cid", in.CID, "did", in.DID, "label", in.Label)

	imagePath := in.ImagePath
	if in.ImageBase64 != "" {
		// 优先解码 base64 图片落盘，避免依赖对方文件路径
		saved, err := saveEventSnapshot(in.CID, in.StartedAt, in.ImageBase64)
		if err != nil {
			w.log.WarnContext(ctx, "webhook forward: save image failed, skipping image", "err", err)
		} else {
			imagePath = saved
		}
	} else if imagePath != "" {
		validated, err := resolveEventImagePath(imagePath)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"code": 1, "msg": "invalid image path"})
			return
		}
		imagePath = validated
	}

	_, err := w.eventCore.CreateEvent(ctx, &event.AddEventInput{
		DID:       in.DID,
		CID:       in.CID,
		StartedAt: in.StartedAt,
		EndedAt:   in.EndedAt,
		Label:     in.Label,
		Score:     in.Score,
		Zones:     in.Zones,
		ImagePath: imagePath,
		Model:     in.Model,
	})
	if err != nil {
		slog.ErrorContext(ctx, "webhook forward event save failed", "err", err)
		c.JSON(http.StatusOK, gin.H{"code": 1, "msg": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"code": 0, "msg": "ok"})
}

// webhookForwardInput 接收来自其他 visionnexus 实例的告警事件 payload
// ImageBase64 非空时解码存文件，ImagePath 作为兜底（旧版本兼容）
type webhookForwardInput struct {
	DID         string   `json:"did"`
	CID         string   `json:"cid"`
	StartedAt   orm.Time `json:"started_at"`
	EndedAt     orm.Time `json:"ended_at"`
	Label       string   `json:"label"`
	Score       float32  `json:"score"`
	Zones       string   `json:"zones"`
	ImageBase64 string   `json:"image_base64"` // 推荐：base64 图片，接收方解码落盘
	ImagePath   string   `json:"image_path"`   // 兜底：旧格式，仅当 ImageBase64 为空时使用
	Model       string   `json:"model"`
}

// saveEventSnapshot 将 Base64 编码的快照保存到 configs/events/{cid}/ 目录
// 返回相对路径: cid/年月日时分秒_随机6位.jpg
func saveEventSnapshot(cid string, t orm.Time, snapshotB64 string) (string, error) {
	eventsDir := filepath.Join(system.Getwd(), "configs", "events")
	cid = strings.TrimSpace(cid)
	if cid == "" || cid == "." || filepath.Base(cid) != cid || strings.ContainsAny(cid, `/\\`) {
		return "", fmt.Errorf("invalid channel id")
	}
	if len(snapshotB64) > base64.StdEncoding.EncodedLen(maxSnapshotBytes) {
		return "", fmt.Errorf("snapshot exceeds %d bytes", maxSnapshotBytes)
	}

	data, err := base64.StdEncoding.DecodeString(snapshotB64)
	if err != nil {
		return "", fmt.Errorf("decode base64: %w", err)
	}

	if len(data) > maxSnapshotBytes {
		return "", fmt.Errorf("snapshot exceeds %d bytes", maxSnapshotBytes)
	}
	ext := ""
	switch http.DetectContentType(data) {
	case "image/jpeg":
		ext = ".jpg"
	case "image/png":
		ext = ".png"
	default:
		return "", fmt.Errorf("unsupported snapshot content type")
	}

	randomSuffix := fmt.Sprintf("%06d", rand.IntN(1000000))
	filename := fmt.Sprintf("%s_%s%s", t.Format("20060102150405"), randomSuffix, ext)

	relativePath := filepath.Join(cid, filename)
	fullPath := filepath.Join(eventsDir, relativePath)

	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return "", fmt.Errorf("create events dir: %w", err)
	}

	if err := os.WriteFile(fullPath, data, 0o644); err != nil {
		return "", fmt.Errorf("write file: %w", err)
	}
	if _, err := thumbnail.Ensure(context.Background(), fullPath); err != nil {
		slog.Warn("generate webhook event thumbnail", "err", err)
	}

	slog.Info("event snapshot saved", "path", fullPath, "size", len(data))
	return relativePath, nil
}

func resolveEventImagePath(path string) (string, error) {
	eventsDir := filepath.Join(system.Getwd(), "configs", "events")
	root, err := filepath.Abs(eventsDir)
	if err != nil {
		return "", err
	}
	candidate := filepath.Clean(strings.TrimSpace(path))
	if candidate == "" || candidate == "." {
		return "", fmt.Errorf("empty event image path")
	}
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, candidate)
	}
	candidate, err = filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("event image path escapes storage directory")
	}
	if info, statErr := os.Lstat(candidate); statErr == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("event image is not a regular file")
		}
		evaluatedRoot, rootErr := filepath.EvalSymlinks(root)
		evaluatedPath, pathErr := filepath.EvalSymlinks(candidate)
		if rootErr != nil || pathErr != nil {
			return "", fmt.Errorf("resolve event image symlink")
		}
		evaluatedRel, relErr := filepath.Rel(evaluatedRoot, evaluatedPath)
		if relErr != nil || evaluatedRel == "." || evaluatedRel == ".." || strings.HasPrefix(evaluatedRel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("event image symlink escapes storage directory")
		}
	}
	return filepath.ToSlash(rel), nil
}

// 确保 web 包被引用（web.WrapH 在其他文件中已使用）
var _ = web.WrapH[struct{}, struct{}]
