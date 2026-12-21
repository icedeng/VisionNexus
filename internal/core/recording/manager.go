package recording

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
)

// 手动录像只关心流是否在线，未录制的在线流也无需再次拉流。
type recordingStreamLookup interface {
	HasRecordingStream(nodeID, key string) (bool, error)
}

func (c Core) hasRecordingStream(channel ChannelInfo) (bool, error) {
	if lookup, ok := c.smsProvider.(recordingStreamLookup); ok {
		return lookup.HasRecordingStream(channel.NodeID(), channel.StreamKey())
	}
	streams, err := c.smsProvider.ListRecordingStreams(channel.NodeID())
	if err != nil {
		return false, err
	}
	_, exists := streams[channel.StreamKey()]
	return exists, nil
}

// StartRequestedRecording 手动开启录像时立即拉流，不等待下一次五分钟策略同步。
func (c Core) StartRequestedRecording(ctx context.Context, channel ChannelInfo) error {
	if !c.IsEnabled() || c.smsProvider == nil {
		return fmt.Errorf("平台录像已禁用")
	}
	if _, err := c.StorageFor(ctx, channel.NodeID()); err != nil {
		return err
	}
	exists, err := c.hasRecordingStream(channel)
	if err != nil {
		return err
	}
	if !exists {
		if c.playProvider == nil {
			return fmt.Errorf("未配置录像拉流服务")
		}
		if err := c.playProvider.TriggerStream(ctx, channel); err != nil {
			return err
		}
	}
	return c.StartRecordingOnNode(ctx, channel)
}

// StartRecording 启动录制，在流注册时调用
// 根据配置决定是否录制该流，并通知 ZLM 开始 MP4 录制
func (c Core) StartRecording(ctx context.Context, channelType, app, stream string) error {
	return c.StartRecordingOnNode(ctx, ChannelInfo{Type: channelType, App: app, Stream: stream})
}

func (c Core) StartRecordingOnNode(ctx context.Context, info ChannelInfo) error {
	log := slog.With("app", info.App, "stream", info.Stream)
	switch {
	case !c.IsEnabled():
		log.DebugContext(ctx, "录制未启用")
		return nil
	case c.smsProvider == nil:
		log.WarnContext(ctx, "SMS provider 未配置，无法启动录制")
		return nil
	}
	node := info.NodeID()
	location, err := c.StorageFor(ctx, node)
	if err != nil {
		return err
	}
	seconds := min(max(c.conf.SegmentSeconds, 60), 3600)
	err = c.smsProvider.StartRecord(node, normalizeVhost(info.Vhost), info.App, info.Stream, location.Root, seconds)
	if err == nil {
		log.InfoContext(ctx, "启动录制成功", "path", location.Root)
	} else {
		log.ErrorContext(ctx, "启动录制失败", "err", err)
	}
	return err
}

// StopRecording 停止录制，在流注销时调用
// 流不存在时视为已停止（幂等），打 debug 而非 error
func (c Core) StopRecording(ctx context.Context, app, stream string) error {
	return c.StopRecordingOnNode(ctx, ChannelInfo{App: app, Stream: stream})
}

func (c Core) StopRecordingOnNode(ctx context.Context, info ChannelInfo) error {
	if c.smsProvider == nil {
		return nil
	}
	log := slog.With("app", info.App, "stream", info.Stream)
	err := c.smsProvider.StopRecord(info.NodeID(), normalizeVhost(info.Vhost), info.App, info.Stream)
	switch {
	case err == nil:
		log.InfoContext(ctx, "停止录制成功")
	case strings.Contains(err.Error(), "can not find the stream"):
		log.DebugContext(ctx, "流已不存在，无需停止录制")
	default:
		log.ErrorContext(ctx, "停止录制失败", "err", err)
		return err
	}
	return nil
}
