package event

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ixugo/goddd/pkg/system"
	"gorm.io/gorm"
)

// SightCoreImagePath 为转存和回收生成相同的相对路径，不接受目录或其他文件名。
func SightCoreImagePath(id string) (string, error) {
	// 兼容历史 36 位工件标识，限制为 URL 和文件名中的安全字符。
	if len(id) != 36 || strings.IndexFunc(id, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_')
	}) != -1 {
		return "", errors.New("SightCore 图片标识无效")
	}
	return "sightcore/" + id + ".jpg", nil
}

// 事件行已锁定。转存和回调先锁映射再锁事件，这里仅读取映射，避免反向加锁。
func queueSightCoreMedia(tx *gorm.DB, e *Event) error {
	if e.SourceKey == nil {
		return nil
	}
	id, ok := strings.CutPrefix(*e.SourceKey, "sightcore:")
	if !ok {
		return nil
	}
	var owner struct{ SourceID string }
	if err := tx.Table("sightcore_incidents").Select("source_id").Where("id = ? AND event_id = ?", id, e.ID).Take(&owner).Error; err != nil {
		return err
	}
	images := func() *gorm.DB {
		return tx.Table("sightcore_evidence").Where("incident_id = ? AND source_id = ?", id, owner.SourceID)
	}
	// 从未成功转存且根目录尚未创建时，无文件需要回收。已落盘的任务即使挂载丢失也必须保留。
	_, rootErr := os.Lstat(filepath.Join(system.Getwd(), "configs", "events"))
	var cursor string
	for {
		var rows []struct{ ID, Status string }
		batch := images().Select("id, status").Order("id").Limit(100)
		if cursor != "" {
			batch = batch.Where("id > ?", cursor)
		}
		if err := batch.Find(&rows).Error; err != nil {
			return err
		}
		jobs := make([]MediaCleanupTask, 0, len(rows))
		for _, row := range rows {
			path, err := SightCoreImagePath(row.ID)
			if err != nil {
				return err
			}
			if os.IsNotExist(rootErr) && (row.Status == "pending" || row.Status == "retrying" || row.Status == "missing_or_expired") {
				continue
			}
			if path != e.ImagePath && path != e.VideoPath {
				jobs = append(jobs, MediaCleanupTask{EventID: e.ID, ImagePath: path})
			}
		}
		if len(jobs) > 0 {
			if err := tx.Create(&jobs).Error; err != nil {
				return err
			}
		}
		if len(rows) < 100 {
			break
		}
		cursor = rows[len(rows)-1].ID
	}
	// 保留变化序号、去重记录和已成功的回执。
	return images().Where("status IN ?", []string{"pending", "retrying", "stored"}).Updates(map[string]any{
		"status": "cancelled", "last_error": "", "updated_at": time.Now(),
	}).Error
}

// 其他事件可能将仍在使用的副图设为主图。只检查活事件，保留的历史映射不占用文件。
func sightCoreMediaReferenced(tx *gorm.DB, path string) (bool, error) {
	name, ok := strings.CutPrefix(filepath.ToSlash(filepath.Clean(path)), "sightcore/")
	if !ok || !strings.HasSuffix(name, ".jpg") {
		return false, nil
	}
	id := strings.TrimSuffix(name, ".jpg")
	if _, err := SightCoreImagePath(id); err != nil {
		return false, nil
	}
	var owner struct {
		IncidentID string
		SourceKey  *string
	}
	err := tx.Table("sightcore_evidence AS img").Select("img.incident_id, ev.source_key").
		Joins("JOIN sightcore_incidents AS inc ON inc.id = img.incident_id AND inc.source_id = img.source_id").
		Joins("JOIN events AS ev ON ev.id = inc.event_id").Where("img.id = ?", id).Find(&owner).Error
	return owner.SourceKey != nil && *owner.SourceKey == "sightcore:"+owner.IncidentID, err
}
