package ipc

import (
	"context"
	"fmt"
	"slices"

	"github.com/icedeng/VisionNexus/internal/core/bz"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

// 为协议适配，提供协议会用到的功能
type Adapter struct {
	// deviceStore  DeviceStorer
	// channelStore ChannelStorer
	store Storer
	uni   uniqueid.Core
}

func (g Adapter) DeviceHistory() *DeviceHistoryStore {
	if g.store == nil {
		return nil
	}
	return g.store.DeviceHistory()
}

func GenerateDID(d *Device, uni uniqueid.Core) string {
	prefix := bz.IDPrefixGB
	if d.IsOnvif() {
		prefix = bz.IDPrefixOnvif
	}
	return uni.UniqueID(prefix)
}

// 推拉流的父设备和通道使用相同前缀。其他协议由各自的设备、通道规则决定。
func streamPrefix(protocol string) string {
	switch protocol {
	case TypeRTSP:
		return bz.IDPrefixRTSP
	case TypeRTMP:
		return bz.IDPrefixRTMP
	}
	return ""
}

func getDevicePrefix(protocol string) string {
	if prefix := streamPrefix(protocol); prefix != "" {
		return prefix
	}
	return bz.IDPrefixGB
}

func GenerateChannelID(ch *Channel, uni uniqueid.Core) string {
	prefix := streamPrefix(ch.GetType())
	if prefix == "" {
		prefix = bz.IDPrefixGBChannel
		if ch.IsOnvif() {
			prefix = bz.IDPrefixOnvifChannel
		}
	}
	return uni.UniqueID(prefix)
}

func NewAdapter(store Storer, uni uniqueid.Core) Adapter { return Adapter{store: store, uni: uni} }

func (g Adapter) Store() Storer {
	return g.store
}

func (g Adapter) ListDevices(ctx context.Context) ([]*Device, error) {
	devices, _, err := protocolPage(ctx, g.store.Device())
	return devices, err
}

type protocolLister[T any] interface {
	List(context.Context, *[]T, orm.Pager, ...orm.QueryOption) (int64, error)
}

// 兼容列表只取一页，保留存储的空值和原始错误。
func protocolPage[T any](ctx context.Context, store protocolLister[T], opts ...orm.QueryOption) ([]T, int64, error) {
	var rows []T
	total, err := store.List(ctx, &rows, web.NewPagerFilterMaxSize(), opts...)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// 内部恢复按主键续读。最大页的实际条数小于声明的页大小，按页号翻页会跳过记录。
func allProtocolRows[T interface {
	*Device | *Channel
	GetID() string
}](ctx context.Context, store protocolLister[T], filter orm.QueryOption) ([]T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	order := orm.OrderBy("id ASC")
	rows, remaining, err := protocolPage(ctx, store, filter, order)
	if err != nil {
		return nil, err
	}
	// 每次计数只包含游标之后符合过滤条件的记录，故只与当前批次比较。
	for batch := rows; int64(len(batch)) < remaining; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(batch) == 0 || batch[len(batch)-1] == nil {
			return nil, fmt.Errorf("missing IPC catalog cursor")
		}
		cursor := batch[len(batch)-1].GetID()
		batch, remaining, err = protocolPage(ctx, store, filter, order, orm.Where("id > ?", cursor))
		if err != nil {
			return nil, err
		}
		if n := len(batch); n > 0 && (batch[n-1] == nil || batch[n-1].GetID() == cursor) {
			return nil, fmt.Errorf("IPC catalog cursor did not advance")
		}
		rows = append(rows, batch...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

// ListGBRestoreCandidates 保留历史空类型，具体协议由恢复流程判定。
func ListGBRestoreCandidates(ctx context.Context, store DeviceStorer) ([]*Device, error) {
	return allProtocolRows(ctx, store, orm.Where("type != ?", TypeOnvif))
}

// ListStoredChannels 为注册恢复和目录快照准备同一设备的全部持久化通道。
func ListStoredChannels(ctx context.Context, store ChannelStorer, deviceID string) ([]*Channel, error) {
	return allProtocolRows(ctx, store, orm.Where("device_id = ?", deviceID))
}

func (g Adapter) GetDeviceByDeviceID(gbDeviceID string) (*Device, error) {
	return g.GetDeviceByDeviceIDContext(context.Background(), gbDeviceID)
}

// GetDeviceByDeviceIDContext 查询设备，不存在时自动建档，并允许调用方取消数据库操作。
func (g Adapter) GetDeviceByDeviceIDContext(ctx context.Context, gbDeviceID string) (*Device, error) {
	return g.GetOrCreateGBDevice(ctx, gbDeviceID, DefaultGBStreamMode)
}

// GetOrCreateGBDevice 仅在首次创建时采用协商后的默认模式，重读已有档案时保留原配置。
func (g Adapter) GetOrCreateGBDevice(ctx context.Context, gbDeviceID string, defaultMode int8) (*Device, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	store := g.store.Device()
	byCode := orm.Where("device_id=?", gbDeviceID)
	dev := new(Device)
	err := store.Get(ctx, dev, byCode)
	if orm.IsErrRecordNotFound(err) {
		dev.init(g.uni.UniqueID(bz.IDPrefixGB), gbDeviceID)
		dev.StreamMode = defaultMode
		err = store.Create(ctx, dev)
		if orm.IsDuplicatedKey(err) {
			// 并发首次注册只重读一次。用空模型，避免把本次申请的主键带入查询。
			dev = new(Device)
			err = store.Get(ctx, dev, byCode)
		}
	}
	if err != nil {
		return nil, err
	}
	return dev, nil
}

func (g Adapter) Logout(deviceID string, changeFn func(*Device)) error {
	return g.UpdateContext(context.Background(), deviceID, changeFn)
}

func (g Adapter) Edit(deviceID string, changeFn func(*Device)) error {
	return g.UpdateContext(context.Background(), deviceID, changeFn)
}

// UpdateContext 更新设备，并允许调用方取消数据库操作。
func (g Adapter) UpdateContext(ctx context.Context, deviceID string, changeFn func(*Device)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return g.store.Device().Update(ctx, new(Device), func(row *Device) error { changeFn(row); return nil }, orm.Where("device_id=?", deviceID))
}

func (g Adapter) Update(deviceID string, changeFn func(*Device)) error {
	return g.UpdateContext(context.Background(), deviceID, changeFn)
}

// SameONVIFSource 判断取流期间通道是否仍指向同一设备、Profile 和媒体节点。
func (ch *Channel) SameONVIFSource(other *Channel) bool {
	return ch.GetType() == TypeOnvif && other.GetType() == TypeOnvif && ch.ID == other.ID &&
		ch.DID == other.DID && ch.ChannelID == other.ChannelID && ch.Config.MediaServerID == other.Config.MediaServerID
}

// 在更新事务内重新校验，改绑前发起的请求不能覆盖新节点的播放状态。
func setONVIFPlaying(ctx context.Context, store Storer, source *Channel, playing bool) error {
	err := store.Channel().Update(ctx, new(Channel), func(row *Channel) error {
		if !row.SameONVIFSource(source) {
			return gorm.ErrRecordNotFound
		}
		row.IsPlaying = playing
		return nil
	}, orm.Where("id=?", source.ID))
	if orm.IsErrRecordNotFound(err) {
		return nil
	}
	return err
}

// MatchesStream 核对推拉流归属。主键回退查询不能替代应用和流名校验。
func (ch *Channel) MatchesStream(node, app, stream string) bool {
	return ch != nil && bz.IsStreamType(ch.GetType()) && ch.App == app && ch.Stream == stream &&
		sms.ResolveMediaServerID(ch.Config.MediaServerID) == sms.ResolveMediaServerID(node)
}

// UpdateStreamState 在同一事务内核对回调前的来源并更新状态，忽略已删除或改绑的通道。
func (c Core) UpdateStreamState(ctx context.Context, source *Channel, change func(*Channel)) error {
	err := c.store.Channel().Update(ctx, new(Channel), func(row *Channel) error {
		if row.ID != source.ID || row.GetType() != source.GetType() || !row.MatchesStream(source.Config.MediaServerID, source.App, source.Stream) {
			return gorm.ErrRecordNotFound
		}
		change(row)
		return nil
	}, orm.Where("id=?", source.ID))
	if orm.IsErrRecordNotFound(err) {
		return nil
	}
	return err
}

// 缺流重试也会触发 on_play。以事务内的推流状态为准，RTSP 仍允许先点播再拉流。
func (ch *Channel) setPlaying(playing bool) {
	ch.IsPlaying = playing && (ch.GetType() != TypeRTMP || ch.IsOnline)
}

// UpdateStreamPlaying 仅更新原通道，未命中应用和流名时不能再按同名流写入。
func (c Core) UpdateStreamPlaying(ctx context.Context, source *Channel, stream string, playing bool) error {
	if source == nil {
		// 兼容仅记录流名的国标通道。未匹配应用的推拉流不能通过此路径更新。
		candidate, err := c.GetChannelByStream(ctx, stream)
		if err != nil || candidate.GetType() != TypeGB28181 {
			return nil
		}
		source = candidate
	}
	switch source.GetType() {
	case TypeOnvif:
		return setONVIFPlaying(ctx, c.store, source, playing)
	case TypeRTMP, TypeRTSP:
		if source.Stream != stream {
			return nil
		}
		return c.UpdateStreamState(ctx, source, func(row *Channel) { row.setPlaying(playing) })
	}
	return c.store.Channel().Update(ctx, new(Channel), func(row *Channel) error {
		if row.GetType() != source.GetType() {
			return gorm.ErrRecordNotFound
		}
		row.IsPlaying = playing
		return nil
	}, orm.Where("id=?", source.ID))
}

func (g Adapter) UpdateONVIFPlaying(ctx context.Context, source *Channel, playing bool) error {
	return setONVIFPlaying(ctx, g.store, source, playing)
}

func (g Adapter) markPlaying(ctx context.Context, filter orm.QueryOption, playing bool) error {
	return g.store.Channel().Update(ctx, new(Channel), func(row *Channel) error { row.IsPlaying = playing; return nil }, filter)
}
func (g Adapter) EditPlayingByID(ctx context.Context, id string, playing bool) error {
	return g.markPlaying(ctx, orm.Where("id=?", id), playing)
}

func (g Adapter) UpdatePlayingByID(ctx context.Context, id string, playing bool) error {
	return g.EditPlayingByID(ctx, id, playing)
}

func (g Adapter) EditPlaying(ctx context.Context, deviceID, channelID string, playing bool) error {
	return g.markPlaying(ctx, orm.Where("device_id = ? AND channel_id = ?", deviceID, channelID), playing)
}

func (g Adapter) UpdatePlaying(ctx context.Context, deviceID, channelID string, playing bool) error {
	return g.EditPlaying(ctx, deviceID, channelID, playing)
}

// SaveChannels 保存通道列表（增量更新 + 删除多余通道）
//
// 策略说明：
// 1. 批量查询现有通道（减少数据库查询）
// 2. 对比更新：存在则更新，不存在则新增
// 3. 删除多余：不在上报列表中的通道标记为离线或删除
// 4. 使用事务保证数据一致性
func (g Adapter) SaveChannels(channels []*Channel) error {
	if len(channels) <= 0 {
		return nil
	}
	return g.SaveChannelSnapshot(context.Background(), channels[0].DeviceID, channels)
}

// SaveChannelSnapshot 原子保存设备上报的完整通道快照；空列表表示设备当前没有通道。
func (g Adapter) SaveChannelSnapshot(ctx context.Context, deviceID string, channels []*Channel) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if g.store == nil {
		return fmt.Errorf("save channel snapshot: store is unavailable")
	}
	if deviceID == "" {
		return fmt.Errorf("save channel snapshot: device ID is empty")
	}
	seen := make(map[string]struct{}, len(channels))
	for index, channel := range channels {
		if channel == nil {
			return fmt.Errorf("save channel snapshot: channel %d is nil", index)
		}
		if channel.DeviceID != deviceID {
			return fmt.Errorf("save channel snapshot: channel %q belongs to device %q, want %q", channel.ChannelID, channel.DeviceID, deviceID)
		}
		if channel.ChannelID == "" {
			return fmt.Errorf("save channel snapshot: channel %d ID is empty", index)
		}
		if _, ok := seen[channel.ChannelID]; ok {
			return fmt.Errorf("save channel snapshot: duplicate channel ID %q", channel.ChannelID)
		}
		seen[channel.ChannelID] = struct{}{}
	}

	type stagedChannelID struct {
		channel   *Channel
		id        string
		did       string
		generated bool
	}
	// 唯一 ID 存储使用独立连接；先在事务外为新增通道预留 ID，避免 SQLite 等数据库发生自锁。
	preexistingChannels, err := ListStoredChannels(ctx, g.store.Channel(), deviceID)
	if err != nil {
		return fmt.Errorf("prepare channel snapshot for device %q: %w", deviceID, err)
	}
	preexistingMap := make(map[string]struct{}, len(preexistingChannels))
	for _, channel := range preexistingChannels {
		preexistingMap[channel.ChannelID] = struct{}{}
	}
	preparedNew := make(map[string]stagedChannelID, len(channels))
	for _, channel := range channels {
		if _, ok := preexistingMap[channel.ChannelID]; ok {
			continue
		}
		id := channel.ID
		generated := id == ""
		if generated {
			id = GenerateChannelID(channel, g.uni)
			if id == "" || id == "unknown" {
				for _, prepared := range preparedNew {
					if prepared.generated {
						_ = g.uni.UndoUniqueID(prepared.id)
					}
				}
				return fmt.Errorf("generate ID for channel %q", channel.ChannelID)
			}
		}
		preparedNew[channel.ChannelID] = stagedChannelID{
			channel: channel, id: id, generated: generated,
		}
	}
	cleanupGeneratedIDs := func(used map[string]struct{}) {
		for channelID, staged := range preparedNew {
			if !staged.generated {
				continue
			}
			if used != nil {
				if _, ok := used[channelID]; ok {
					continue
				}
			}
			_ = g.uni.UndoUniqueID(staged.id)
		}
	}
	stagedIDs := make([]stagedChannelID, 0, len(channels))
	usedPreparedIDs := make(map[string]struct{}, len(preparedNew))
	err = g.store.Channel().Session(ctx, func(tx *gorm.DB) error {
		var device Device
		if err := tx.WithContext(ctx).
			Where("device_id = ? OR id = ?", deviceID, deviceID).
			First(&device).Error; err != nil {
			return fmt.Errorf("load device %q: %w", deviceID, err)
		}

		var existingChannels []*Channel
		if err := tx.WithContext(ctx).
			Where("device_id = ?", deviceID).
			Find(&existingChannels).Error; err != nil {
			return fmt.Errorf("list channels for device %q: %w", deviceID, err)
		}
		// 只记录本次未上报的持久化主键，避免把整个目录放入一条 NOT IN 查询。
		existingMap := make(map[string]*Channel, len(existingChannels))
		var missingIDs []string
		for _, channel := range existingChannels {
			if _, reported := seen[channel.ChannelID]; !reported {
				missingIDs = append(missingIDs, channel.ID)
				continue
			}
			existingMap[channel.ChannelID] = channel
		}

		for _, reported := range channels {
			if existing, ok := existingMap[reported.ChannelID]; ok {
				// 只覆盖设备上报字段，保留用户配置和其他扩展属性。
				// 通道明确离线时已不存在可继续恢复的媒体会话，必须同时清除播放状态；
				// 在线通道继续保留当前播放状态，避免目录刷新中断正常直播。
				existing.Name = reported.Name
				existing.IsOnline = reported.IsOnline
				if !reported.IsOnline {
					existing.IsPlaying = false
				}
				existing.PTZType = reported.PTZType
				existing.Ext.Manufacturer = reported.Ext.Manufacturer
				existing.Ext.Firmware = reported.Ext.Firmware
				existing.Ext.GBVersion = reported.Ext.GBVersion
				existing.Ext.Model = reported.Ext.Model
				existing.Ext.GBCatalog = reported.Ext.GBCatalog
				if err := tx.WithContext(ctx).
					Model(existing).
					Select("name", "is_online", "is_playing", "ptztype", "ext").
					Updates(existing).Error; err != nil {
					return fmt.Errorf("update channel %q: %w", reported.ChannelID, err)
				}
				continue
			}

			prepared, ok := preparedNew[reported.ChannelID]
			if !ok {
				return fmt.Errorf("channel %q disappeared while preparing snapshot", reported.ChannelID)
			}
			created := *reported
			created.ID = prepared.id
			created.DID = device.ID
			if err := tx.WithContext(ctx).Create(&created).Error; err != nil {
				return fmt.Errorf("create channel %q: %w", reported.ChannelID, err)
			}
			usedPreparedIDs[reported.ChannelID] = struct{}{}
			stagedIDs = append(stagedIDs, stagedChannelID{
				channel: reported, id: created.ID, did: created.DID, generated: prepared.generated,
			})
		}

		// 每批同时限定设备和通道，任一批失败都回滚整个快照。
		const offlineBatchSize = 500
		for ids := range slices.Chunk(missingIDs, offlineBatchSize) {
			if err := tx.WithContext(ctx).Model(new(Channel)).
				Where("device_id = ? AND id IN ?", deviceID, ids).
				Updates(map[string]any{"is_online": false, "is_playing": false}).Error; err != nil {
				return fmt.Errorf("mark missing channels offline for device %q: %w", deviceID, err)
			}
		}
		if err := tx.WithContext(ctx).
			Model(new(Device)).
			Where("id = ?", device.ID).
			UpdateColumn("channels", len(channels)).Error; err != nil {
			return fmt.Errorf("update channel count for device %q: %w", deviceID, err)
		}
		return nil
	})
	if err != nil {
		cleanupGeneratedIDs(nil)
		return fmt.Errorf("save channel snapshot for device %q: %w", deviceID, err)
	}
	cleanupGeneratedIDs(usedPreparedIDs)
	for _, staged := range stagedIDs {
		staged.channel.ID = staged.id
		staged.channel.DID = staged.did
	}
	return nil
}

func (g Adapter) FindDevices(ctx context.Context) ([]*Device, error) { return g.ListDevices(ctx) }

// 协议层直接返回存储错误，交由调用方决定重试或停止。
func protocolRow[T any](ctx context.Context, get func(context.Context, *T, ...orm.QueryOption) error, id string) (*T, error) {
	row := new(T)
	if err := get(ctx, row, orm.Where("id=?", id)); err != nil {
		return nil, err
	}
	return row, nil
}
func (g Adapter) GetChannel(ctx context.Context, id string) (*Channel, error) {
	return protocolRow(ctx, g.store.Channel().Get, id)
}
func (g Adapter) GetDevice(ctx context.Context, id string) (*Device, error) {
	return protocolRow(ctx, g.store.Device().Get, id)
}
