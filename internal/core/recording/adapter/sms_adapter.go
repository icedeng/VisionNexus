package adapter

import (
	"context"
	"errors"
	"strings"

	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/zlm"
)

var _ recording.SMSProvider = (*SMSAdapter)(nil)

// SMSAdapter 实现 recording.SMSProvider 接口
// 将 sms.Core 的录制能力适配给 recording 领域使用
type SMSAdapter struct {
	smsCore sms.Core
}

// NewSMSAdapter 创建 SMS 适配器，返回 recording.SMSProvider 接口
// Wire 通过此函数自动绑定 sms.Core -> recording.SMSProvider
func NewSMSAdapter(smsCore sms.Core) recording.SMSProvider {
	return &SMSAdapter{smsCore: smsCore}
}

// StartRecord 启动录制
func (a *SMSAdapter) StartRecord(nodeID, vhost, app, stream, customPath string, maxSecond int) error {
	ms, err := a.smsCore.GetMediaServer(context.Background(), nodeID)
	if err != nil {
		return err
	}
	reply, err := a.smsCore.StartRecord(ms, zlm.StartRecordRequest{
		Type:       1, // MP4
		Vhost:      vhost,
		App:        app,
		Stream:     stream,
		CustomPath: customPath,
		MaxSecond:  maxSecond,
	})
	if err == nil && (reply == nil || reply.Code != zlm.Success || !reply.Result) {
		return errors.New("媒体节点未确认启动 MP4 录像")
	}
	return err
}

// StopRecord 停止录制
func (a *SMSAdapter) StopRecord(nodeID, vhost, app, stream string) error {
	ms, err := a.smsCore.GetMediaServer(context.Background(), nodeID)
	if err != nil {
		return err
	}
	reply, err := a.smsCore.StopRecord(ms, zlm.StopRecordRequest{
		Type:   1, // MP4
		Vhost:  vhost,
		App:    app,
		Stream: stream,
	})
	if err == nil && (reply == nil || reply.Code != zlm.Success || !reply.Result) {
		return errors.New("媒体节点未确认停止 MP4 录像")
	}
	return err
}

// 单路判断与定时同步使用相同的节点和媒体列表，保留驱动的错误语义。
func (a *SMSAdapter) mediaList(nodeID string) ([]zlm.MediaItem, error) {
	ms, err := a.smsCore.GetMediaServer(context.Background(), nodeID)
	if err != nil {
		return nil, err
	}
	resp, err := a.smsCore.GetMediaList(ms)
	if err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// HasRecordingStream 在首个匹配协议处返回，不为其他流构造录像状态表。
func (a *SMSAdapter) HasRecordingStream(nodeID, key string) (bool, error) {
	items, err := a.mediaList(nodeID)
	if err != nil {
		return false, err
	}
	for i := range items {
		item := &items[i]
		// 先排除流名不符的项，避免为长流名逐条分配完整键。
		prefix, ok := strings.CutSuffix(key, item.Stream)
		if ok && recording.StreamKey(item.Vhost, item.App, "") == prefix {
			return true, nil
		}
	}
	return false, nil
}

// ListRecordingStreams 为定时同步保留所有在线流，包括未录制的流。
func (a *SMSAdapter) ListRecordingStreams(nodeID string) (map[string]bool, error) {
	items, err := a.mediaList(nodeID)
	if err != nil {
		return nil, err
	}
	// 一个流可同时通过多种协议暴露，任一条正在录制即算在录。
	states := make(map[string]bool, len(items))
	for i := range items {
		item := &items[i]
		stream := recording.StreamKey(item.Vhost, item.App, item.Stream)
		states[stream] = states[stream] || item.IsRecordingMP4
	}
	return states, nil
}

func (a *SMSAdapter) RecordingStorage(ctx context.Context, id string) (recording.NodeStorage, error) {
	ms, err := a.smsCore.GetMediaServer(ctx, id)
	if err != nil {
		return recording.NodeStorage{}, err
	}
	return recording.NodeStorage{Root: ms.RecordPath, Mount: ms.RecordMountPath}, nil
}
