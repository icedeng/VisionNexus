package recording

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// syncDefaultInterval 默认录制同步周期
	syncDefaultInterval = 5 * time.Minute
	// syncInitialDelay 首次同步延迟，等待设备注册和 catalog 完成
	syncInitialDelay = 30 * time.Second
	// snapshotConcurrency 取快照触发拉流的最大并发数，防止大量 INVITE 冲击设备
	snapshotConcurrency = 5
	// snapshotTimeout 单次快照请求超时，ZLM getSnap 等待设备推流的最长时间
	snapshotTimeout = 30 * time.Second
)

// StartRecordingSyncLoop 启动录制同步协程
// 延迟 syncInitialDelay 后首次执行，之后每 syncInterval 同步一次
// 确保录制状态与通道配置一致，覆盖平台重启、ZLM 重启、流中断等异常场景
func (c Core) StartRecordingSyncLoop(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if !c.IsEnabled() {
		slog.Info("recording sync disabled (recording not enabled)")
		close(done)
		return done
	}
	if c.ipcProvider == nil || c.smsProvider == nil {
		slog.Warn("recording sync disabled: ipcProvider or smsProvider not configured")
		close(done)
		return done
	}

	interval := c.syncInterval
	if interval <= 0 {
		interval = syncDefaultInterval
	}

	slog.Info("recording sync loop started", "initial_delay", syncInitialDelay.String(), "interval", interval.String())

	go func() {
		defer close(done)
		first := time.NewTimer(syncInitialDelay)
		defer first.Stop()
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			c.syncRecordingTasks(ctx)
		}
		// 周期从首次同步结束算起，避免慢设备查询与下次任务重叠。
		ticks := time.NewTicker(interval)
		defer ticks.Stop()
		for {
			select {
			case <-ticks.C:
				c.syncRecordingTasks(ctx)
			case <-ctx.Done():
				slog.Info("recording sync loop stopped")
				return
			}
		}
	}()
	return done
}

func (c Core) syncRecordingTasks(ctx context.Context) {
	online, err := c.ipcProvider.ListOnlineChannels(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "sync: 查询在线通道失败", "err", err)
		return
	}
	if len(online) == 0 {
		slog.DebugContext(ctx, "sync: 无在线通道")
		return
	}
	// 读取媒体状态前固定通道快照，避免后续调用复用在线列表。
	syncNode := func(id string, members []ChannelInfo) {
		streams, err := c.smsProvider.ListRecordingStreams(id)
		if err != nil {
			slog.WarnContext(ctx, "sync: 获取节点录制状态失败", "node", id, "err", err)
			return
		}
		c.syncNodeRecordingTasks(ctx, members, streams)
	}
	// 单节点直接复制整批，多节点按实际数量分配，保持节点内的通道顺序。
	counts := make(map[string]int)
	for i := range online {
		counts[online[i].NodeID()]++
	}
	if len(counts) == 1 {
		syncNode(online[0].NodeID(), slices.Clone(online))
		return
	}
	nodes := make(map[string][]ChannelInfo, len(counts))
	for id, count := range counts {
		nodes[id] = make([]ChannelInfo, 0, count)
	}
	for i := range online {
		id := online[i].NodeID()
		nodes[id] = append(nodes[id], online[i])
	}
	for id, members := range nodes {
		syncNode(id, members)
	}
}

type recordingPlan struct{ start, stop, pull []*ChannelInfo }

func planRecordings(channels []ChannelInfo, streams map[string]bool) recordingPlan {
	var plan recordingPlan
	// 动作队列仅引用当前节点的快照，调用服务时仍按值传递。
	for i := range channels {
		ch := &channels[i]
		if ch.App == "" || ch.Stream == "" {
			continue
		}
		active, exists := streams[ch.StreamKey()]
		wanted := ch.RecordMode == "always"
		if active == wanted {
			continue
		}
		switch {
		case active:
			plan.stop = append(plan.stop, ch)
		case exists:
			plan.start = append(plan.start, ch)
		default:
			plan.pull = append(plan.pull, ch)
		}
	}
	return plan
}

func (c Core) syncNodeRecordingTasks(ctx context.Context, channels []ChannelInfo, streams map[string]bool) {
	plan := planRecordings(channels, streams)
	run := func(batch []*ChannelInfo, action func(context.Context, ChannelInfo) error, message string) int {
		completed := 0
		for _, ch := range batch {
			if err := action(ctx, *ch); err != nil {
				slog.WarnContext(ctx, message, "channel", ch.ID, "app", ch.App, "stream", ch.Stream, "err", err)
				continue
			}
			completed++
		}
		return completed
	}
	started := run(plan.start, c.StartRecordingOnNode, "sync: startRecord 失败")
	stopped := run(plan.stop, c.StopRecordingOnNode, "sync: stopRecord 失败")
	pulled := c.triggerStreamsBatch(ctx, plan.pull)
	skipped := len(channels) - len(plan.start) - len(plan.stop) - len(plan.pull)
	slog.Info("sync: 录制同步完成", "total", len(channels), "synced", started, "skipped", skipped, "stopped", stopped, "triggered", pulled)
}

// 只创建固定数量的工作协程，排队中的通道不占用单路超时预算。
func (c Core) triggerStreamsBatch(ctx context.Context, channels []*ChannelInfo) int {
	if c.playProvider == nil || len(channels) == 0 {
		return 0
	}
	jobs := make(chan ChannelInfo)
	var workers sync.WaitGroup
	var completed atomic.Int64
	for range min(snapshotConcurrency, len(channels)) {
		workers.Go(func() {
			for ch := range jobs {
				request, cancel := context.WithTimeout(ctx, snapshotTimeout)
				err := c.playProvider.TriggerStream(request, ch)
				cancel()
				if err == nil {
					completed.Add(1)
					continue
				}
				slog.DebugContext(ctx, "sync: 快照拉流失败（设备可能离线）", "channel", ch.ID, "type", ch.Type, "err", err)
			}
		})
	}
	for _, ch := range channels {
		jobs <- *ch
	}
	close(jobs)
	workers.Wait()
	return int(completed.Load())
}
