package smsdb

import (
	"context"

	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data/dbexpr"
	"github.com/icedeng/VisionNexus/internal/data/dbstore"
	"gorm.io/gorm"
)

var _ sms.MediaServerStorer = MediaServer{}

type rows = dbstore.Table[sms.MediaServer]
type MediaServer struct{ rows }

func NewMediaServer(db *gorm.DB) MediaServer {
	return MediaServer{rows: dbstore.New[sms.MediaServer](db)}
}

// MediaServerUsage 按通道配置统计节点使用情况。
func (d MediaServer) MediaServerUsage(ctx context.Context, id string) (bound, active int64, err error) {
	query := dbexpr.ChannelMediaServer(id)(dbstore.Handle(d.rows).WithContext(ctx).Table("channels"))
	if err = query.Count(&bound).Error; err != nil {
		return
	}
	err = query.Where("is_playing = ?", true).Count(&active).Error
	return
}

func (d MediaServer) MediaServerRecordingCount(ctx context.Context, id string) (int64, error) {
	var count int64
	query := dbstore.Handle(d.rows).WithContext(ctx).Table("recordings")
	if id == sms.DefaultMediaServerID {
		query = query.Where("media_server_id = ? OR media_server_id = ''", id)
	} else {
		query = query.Where("media_server_id = ?", id)
	}
	err := query.Count(&count).Error
	return count, err
}
