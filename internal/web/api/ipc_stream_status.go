package api

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/icedeng/VisionNexus/pkg/zlm"
	"github.com/ixugo/goddd/pkg/reason"
)

// channelStreamStatus 仅用于列表响应，不将媒体节点的瞬时状态持久化。
type channelStreamStatus struct {
	*ipc.Channel
	readers         int
	aliveSeconds    int
	RecordingStatus string `json:"recording_status,omitempty" enums:"recording,idle,unknown"` // 当前媒体节点 MP4 录制状态，独立于通道策略
	StreamStatus    string `json:"stream_status,omitempty" enums:"streaming,idle,unknown"`    // 仅 include_stream_status=true 返回；直播推流中、未推流或未知
}

type activeStream struct {
	ID              string `json:"id"`
	DID             string `json:"did"`
	DeviceID        string `json:"device_id"`
	DeviceName      string `json:"device_name"`
	ChannelID       string `json:"channel_id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	GBVersionYear   string `json:"gb_version_year,omitempty"`
	Node            string `json:"media_server_id"`
	App             string `json:"app"`
	Stream          string `json:"stream"`
	Readers         int    `json:"readers"`
	AliveSeconds    int    `json:"alive_seconds"`
	AutoStopSeconds int    `json:"auto_stop_seconds,omitempty"`
	RecordingStatus string `json:"recording_status"`
}

// 先按全量通道匹配各节点的一次快照，再将正在推流的通道交给管理台分页。
func (a IPCAPI) activeStreams(c *gin.Context, _ *struct{}) (any, error) {
	ctx := c.Request.Context()
	var rows []struct {
		ipc.Channel
		DeviceName    string
		DeviceExt     ipc.DeviceExt
		DeviceOnline  bool
		DeviceAddress string
	}
	err := a.uc.DB.WithContext(ctx).Table("channels AS ch").
		Select(`ch.id, ch.did, ch.channel_id, ch.name, ch.type, ch.app, ch.stream, ch.config, ch.ext,
			d.ext AS device_ext, d.is_online AS device_online, d.address AS device_address,
			COALESCE(NULLIF(ch.device_id, ''), d.device_id, '') AS device_id, d.name AS device_name`).
		Joins("LEFT JOIN devices AS d ON d.id = ch.did").Order("ch.did, ch.channel_id, ch.id").Scan(&rows).Error
	if err != nil {
		return nil, reason.ErrDB.WithMsg("读取通道档案失败")
	}
	channels := make([]*ipc.Channel, len(rows))
	for i := range rows {
		channels[i] = &rows[i].Channel
	}
	items := make([]activeStream, 0)
	unknown := make(map[string]int)
	for i, ch := range a.channelStreamStatuses(ctx, channels) {
		key, ok := liveChannelStream(ch.Channel)
		if !ok {
			continue
		}
		if ch.StreamStatus == "unknown" {
			unknown[key.node]++
		}
		if ch.StreamStatus == "streaming" {
			// 只返回展示字段，避免透出 RTSP 源地址和 RTMP 推流凭据。
			item := activeStream{
				ID: ch.ID, DID: ch.DID, DeviceID: ch.DeviceID, DeviceName: rows[i].DeviceName,
				ChannelID: ch.ChannelID, Name: ch.Name, Type: ch.GetType(), Node: key.node,
				App: key.app, Stream: key.stream, Readers: ch.readers, AliveSeconds: ch.aliveSeconds, RecordingStatus: ch.RecordingStatus,
			}
			if item.Type == ipc.TypeGB28181 {
				item.GBVersionYear = gbs.DeviceProtocolVersion(&ipc.Device{
					Ext: rows[i].DeviceExt, Address: rows[i].DeviceAddress, IsOnline: rows[i].DeviceOnline,
				}).StandardYear()
			}
			if item.Readers == 0 && item.RecordingStatus == "idle" && (ch.Ext.IsNoneRecord() || (a.uc.Conf != nil && a.uc.Conf.Server.Recording.Disabled)) {
				item.AutoStopSeconds = a.uc.SMSAPI.smsCore.StreamIdleRemaining(key.node, key.app, key.stream)
			}
			items = append(items, item)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].AliveSeconds < items[j].AliveSeconds })
	c.Header("Cache-Control", "private, no-store")
	return gin.H{"items": items, "unknown_nodes": unknown}, nil
}

type liveStreamKey struct{ app, stream string }
type channelStreamKey struct {
	node string
	liveStreamKey
}

func liveChannelStream(ch *ipc.Channel) (channelStreamKey, bool) {
	key := channelStreamKey{node: channelMediaServerID(ch)}
	switch ch.GetType() {
	case ipc.TypeGB28181:
		key.app, key.stream = "rtp", ch.ID
	case ipc.TypeRTMP, ipc.TypeRTSP:
		key.app, key.stream = ch.App, ch.Stream
		if key.app == "" {
			key.app = "live"
		}
	case ipc.TypeOnvif:
		key.app, key.stream = "live", ch.ID
	default:
		return key, false
	}
	return key, key.app != "" && key.stream != ""
}

func (a IPCAPI) channelStreamStatuses(ctx context.Context, items []*ipc.Channel) []*channelStreamStatus {
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	return queryChannelStreamStatuses(ctx, items, func(ctx context.Context, id string) (*zlm.GetMediaListResponse, error) {
		if a.uc == nil || a.uc.SMSAPI.smsCore.NodeManager == nil {
			return nil, nil
		}
		server, err := a.uc.SMSAPI.smsCore.GetMediaServer(ctx, id)
		if err != nil {
			return nil, err
		}
		return a.uc.SMSAPI.smsCore.GetMediaListContext(ctx, server)
	})
}

// 每个节点只查一次；节点失败保留 unknown，不能把无法查询误报为未推流。
func queryChannelStreamStatuses(ctx context.Context, items []*ipc.Channel, fetch func(context.Context, string) (*zlm.GetMediaListResponse, error)) []*channelStreamStatus {
	out := make([]*channelStreamStatus, len(items))
	groups := make(map[string][]int)
	keys := make([]channelStreamKey, len(items))
	for i, ch := range items {
		out[i] = &channelStreamStatus{Channel: ch, StreamStatus: "unknown", RecordingStatus: "unknown"}
		if key, ok := liveChannelStream(ch); ok {
			keys[i] = key
			groups[key.node] = append(groups[key.node], i)
		}
	}
	jobs := make(chan string, len(groups))
	for node := range groups {
		jobs <- node
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(4, len(groups)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for node := range jobs {
				if ctx.Err() != nil {
					return
				}
				response, err := fetch(ctx, node)
				if err != nil || response == nil || response.Code != zlm.Success {
					continue
				}
				type summary struct {
					recording        bool
					readers, seconds int
				}
				streams := make(map[liveStreamKey]summary, len(response.Data))
				for _, stream := range response.Data {
					if stream.Vhost != "" && stream.Vhost != recording.DefaultVhost {
						continue
					}
					key := liveStreamKey{stream.App, stream.Stream}
					current := streams[key]
					current.recording = current.recording || stream.IsRecordingMP4
					current.readers = max(current.readers, stream.TotalReaderCount, stream.ReaderCount)
					current.seconds = max(current.seconds, stream.AliveSecond)
					streams[key] = current
				}
				// 各节点对应互不重叠的下标；不按观看人数或历史会话判断。
				for _, i := range groups[node] {
					out[i].StreamStatus = "idle"
					out[i].RecordingStatus = "idle"
					if active, ok := streams[keys[i].liveStreamKey]; ok {
						out[i].readers, out[i].aliveSeconds = active.readers, active.seconds
						if active.recording {
							out[i].RecordingStatus = "recording"
						}
						out[i].StreamStatus = "streaming"
					}
				}
			}
		}()
	}
	workers.Wait()
	return out
}
