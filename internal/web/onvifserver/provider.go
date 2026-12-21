package onvifserver

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"strconv"
	"sync"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/pkg/web"
)

// StreamProvider 将平台通道映射为 ONVIF Profile，并生成 ZLM RTSP 地址。
type StreamProvider struct {
	image   Snapshot
	ipc     ipc.Core
	smsCore sms.Core
	conf    *conf.Bootstrap

	mu               sync.RWMutex
	soap, diagnostic profileDirectory
	// 完整排障页可以更新回退基准，但不覆盖正在用于 SOAP 取址的目录。
	recovery profileDirectory
	// 排障页不完整时，等认证目录读取失败再处理页外缓存。
	pendingPage  bool
	channelCount int64
	moreDevices  bool
}

// 发布后只读，通道与父设备状态始终成对替换。
type profileDirectory struct {
	channels []*ipc.Channel
	devices  map[string]deviceMeta // DID -> 父设备展示名与在线状态
}

type deviceMeta struct {
	name   string
	online bool
}

type streamProfile struct{ Token, Name string }
type catalog interface {
	ListStreamProfiles() []streamProfile
	GetStreamURI(string, string) string
	GetSnapshotURI(string, string) string
}

func NewStreamProvider(devices ipc.Core, nodes sms.Core, settings *conf.Bootstrap) *StreamProvider {
	provider := &StreamProvider{conf: settings, ipc: devices, smsCore: nodes}
	// 启动时只预热原来的一页。首次认证请求再读取完整目录。
	provider.soap = provider.refreshDiagnostics()
	provider.recovery = provider.soap
	provider.pendingPage = false
	return provider
}

func (p *StreamProvider) refreshDiagnostics() profileDirectory {
	ctx := context.Background()
	rows, channelCount, err := p.ipc.ListChannels(ctx, &ipc.FindChannelInput{PagerFilter: web.NewPagerFilterMaxSize()})
	if err != nil {
		slog.Warn("onvif refresh channels failed", "err", err)
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.diagnostic
	}
	parents, deviceCount, err := p.ipc.ListDevices(ctx, &ipc.FindDeviceInput{PagerFilter: web.NewPagerFilterMaxSize()})
	next := newProfileDirectory(rows, parents, err)
	p.mu.Lock()
	p.diagnostic = next
	p.channelCount = channelCount
	p.moreDevices = err == nil && deviceCount > int64(len(parents))
	// 完整的一页已覆盖所有通道。立即替换旧目录，后续局部刷新不能再带回旧页尾。
	p.pendingPage = channelCount > int64(len(rows))
	if !p.pendingPage {
		p.recovery = p.fallbackDirectory()
	}
	p.mu.Unlock()
	return next
}

func (p *StreamProvider) refreshChannels() profileDirectory {
	ctx := context.Background()
	rows, err := p.ipc.ListONVIFChannels(ctx)
	if err != nil {
		slog.Warn("onvif refresh channels failed", "err", err)
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.pendingPage {
			p.recovery = p.fallbackDirectory()
			p.pendingPage = false
		}
		p.soap = p.recovery
		return p.soap
	}
	parents, err := p.ipc.ListONVIFDevices(ctx)
	next := newProfileDirectory(rows, parents, err)
	p.mu.Lock()
	p.soap, p.recovery = next, next
	p.pendingPage = false
	p.mu.Unlock()
	return next
}

// 调用方持有写锁。第一页以较新的查询为准，不能把页外记录误当成已删除。
func (p *StreamProvider) fallbackDirectory() profileDirectory {
	next := p.diagnostic
	if p.channelCount > int64(len(next.channels)) && len(p.recovery.channels) > 0 {
		next.channels = mergeChannelPage(next.channels, p.recovery.channels, p.channelCount)
	}
	if p.moreDevices && len(p.recovery.devices) > 0 {
		// 仅补齐本轮仍需的页外父设备，避免多次回退累积已无通道的设备。
		next.devices = maps.Clone(p.diagnostic.devices)
		for _, ch := range next.channels {
			if _, present := next.devices[ch.DID]; !present {
				if parent, ok := p.recovery.devices[ch.DID]; ok {
					next.devices[ch.DID] = parent
				}
			}
		}
	}
	return next
}

// 合并时只保留已知的页外通道。插入记录会将原首页末项挤到下一页，
// 删除记录则会让旧页尾前移。按主键去重，不能把原分页下标当作固定边界。
func mergeChannelPage(page, previous []*ipc.Channel, total int64) []*ipc.Channel {
	current := make(map[string]*ipc.Channel, len(page))
	for _, ch := range page {
		current[ch.ID] = ch
	}
	// 以仍在首页且排序字段未变的最后一条旧记录为界。数据库可能以任意顺序
	// 返回同一排序组，边界处的同组通道须按主键逐条判断。
	sameOrder := func(a, b *ipc.Channel) bool {
		return a.ChannelID == b.ChannelID && a.CreatedAt.Equal(b.CreatedAt.Time)
	}
	start := min(len(page), len(previous))
	for i := len(previous) - 1; i >= 0; i-- {
		ch := previous[i]
		if row := current[ch.ID]; row != nil && sameOrder(ch, row) {
			start = i
			for start > 0 && sameOrder(previous[start-1], ch) {
				start--
			}
			break
		}
	}
	// 总数只用于限制页尾长度，不能据此补回已从首页删除的通道。
	remaining := int(min(total-int64(len(page)), int64(len(previous)-start)))
	rows := make([]*ipc.Channel, len(page)+remaining)
	end := len(rows)
	for i := len(previous) - 1; i >= start && end > len(page); i-- {
		ch := previous[i]
		if current[ch.ID] == nil {
			end--
			rows[end] = ch
		}
	}
	result := rows[end-len(page):]
	copy(result, page)
	return result
}

func newProfileDirectory(rows []*ipc.Channel, parents []*ipc.Device, err error) profileDirectory {
	lookup := make(map[string]deviceMeta, len(parents))
	if err != nil {
		slog.Warn("onvif refresh devices failed", "err", err)
	} else {
		for _, d := range parents {
			lookup[d.ID] = deviceMeta{online: d.IsOnline, name: d.GetName()}
		}
	}
	return profileDirectory{channels: rows, devices: lookup}
}
func (p *StreamProvider) ListStreamProfiles() []streamProfile {
	dir := p.refreshChannels()
	return collectProfiles(dir, func(ch *ipc.Channel) streamProfile {
		return streamProfile{Token: ch.ID, Name: dir.profileName(ch)}
	})
}

// 在同一读锁下取出通道和父设备状态，释放锁后再查询媒体节点。
func (p *StreamProvider) lookup(token string) (*ipc.Channel, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, ch := range p.soap.channels {
		if ch.ID == token {
			return ch, p.soap.devices[ch.DID].online
		}
	}
	return nil, false
}
func (p *StreamProvider) GetStreamURI(token, _ string) string {
	ch, online := p.lookup(token)
	if ch == nil || (!ch.IsRTSP() && !ipc.ChannelReachable(ch, online)) {
		return ""
	}
	return p.buildRTSPURL(ch)
}

func (p profileDirectory) profileName(ch *ipc.Channel) string {
	parent := p.devices[ch.DID]
	return ipc.ONVIFProfileName(ch, cmp.Or(parent.name, ch.DID), parent.online)
}

type ProfileSnapshot struct {
	Token     string `json:"token"`
	Name      string `json:"name"`
	ChannelID string `json:"channel_id"`
	DID       string `json:"did"`
	Online    bool   `json:"online"`
}

func (p *StreamProvider) ProfileSnapshot() []ProfileSnapshot {
	return p.refreshDiagnostics().snapshot()
}
func (p profileDirectory) snapshot() []ProfileSnapshot {
	return collectProfiles(p, func(ch *ipc.Channel) ProfileSnapshot {
		return ProfileSnapshot{
			Token: ch.ID, Name: p.profileName(ch), ChannelID: ch.ChannelID, DID: ch.DID,
			Online: ipc.ChannelReachable(ch, p.devices[ch.DID].online),
		}
	})
}

// SOAP 和排障接口各自按查询顺序映射通道，只分配所需的结果列表。
func collectProfiles[T any](p profileDirectory, project func(*ipc.Channel) T) []T {
	items := make([]T, 0, len(p.channels))
	for _, ch := range p.channels {
		if ch.ID != "" {
			items = append(items, project(ch))
		}
	}
	return items
}

func (p *StreamProvider) buildRTSPURL(ch *ipc.Channel) string {
	id := sms.ResolveMediaServerID(ch.Config.MediaServerID)
	node, err := p.smsCore.GetMediaServer(context.Background(), id)
	if err != nil {
		slog.Warn("onvif build rtsp: media server", "err", err, "channel", ch.ID)
		return ""
	}
	host, port := rtspHost(node, p.conf), cmp.Or(node.Ports.RTSP, 554)
	if p.conf != nil && id == sms.DefaultMediaServerID {
		if h, n, ok := endpoint(p.conf.Server.ONVIF.RTSPAddress); ok {
			host, port = h, n
		}
	}
	return fmt.Sprintf("rtsp://%s/%s/%s", net.JoinHostPort(host, strconv.Itoa(port)), ch.GetApp(), ch.GetStream())
}
func rtspHost(node *sms.MediaServer, cfg *conf.Bootstrap) string {
	return cmp.Or(firstLANHost(node.StreamIP, node.IP), advertiseHost(cfg), node.IP, "127.0.0.1")
}
