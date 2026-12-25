package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/wire"
	aghost "github.com/icedeng/VisionNexus/extensions/accessgateway/integration/visionnexus"
	agplatform "github.com/icedeng/VisionNexus/extensions/accessgateway/platform"
	"github.com/icedeng/VisionNexus/internal/adapter/gbadapter"
	"github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/adapter/rtmpadapter"
	"github.com/icedeng/VisionNexus/internal/adapter/rtspadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/capture"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipccache"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/metadata/metadataapi"
	"github.com/icedeng/VisionNexus/internal/core/recording"
	"github.com/icedeng/VisionNexus/internal/core/recording/adapter"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/icedeng/VisionNexus/internal/push"
	"github.com/icedeng/VisionNexus/internal/upgrader"
	"github.com/icedeng/VisionNexus/pkg/gbs"
	"github.com/icedeng/VisionNexus/plugin/stat"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/domain/uniqueid/store/uniqueiddb"
	"github.com/ixugo/goddd/domain/version/versionapi"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/system"
	"gorm.io/gorm"
)

var (
	ProviderVersionSet = wire.NewSet(data.NewVersionCore)
	ProviderSet        = wire.NewSet(
		wire.Struct(new(Usecase), "*"),
		NewHTTPHandler,
		versionapi.New,
		NewSMSCore, NewSmsAPI,
		NewWebHookAPI,
		NewUniqueID,
		gbs.NewServerWithStoresContext,
		NewIPCStoreWithGateway, NewGBAdapter,
		NewAccessGatewayHost, NewAccessGatewayModule,
		NewIPCCoreWithProtocols,
		NewIPCAPI,
		NewConfigAPI,
		NewUserAPI,
		NewNotifier, NewEventCoreWithNotifier, NewEventAPI,
		// Recording: Store -> SMSProvider(adapter) -> IPCProvider(adapter) -> PlayProvider(adapter) -> Core -> API
		NewRecordingStore, NewSMSProviderAdapter, NewIPCProviderAdapter, NewPlayProviderAdapter,
		NewRecordingCore, NewRecordingAPI,
		metadataapi.NewMetadataCore, metadataapi.NewMetadataAPI,
	)
)

type Usecase struct {
	sightInventory sightInventory
	upgrade        *upgrader.Center
	upgradeUntil   atomic.Int64
	monitor        onvifMonitor
	AccessGateway  *agplatform.Module
	Conf           *conf.Bootstrap
	DB             *gorm.DB
	Version        versionapi.API
	SMSAPI         SmsAPI
	WebHookAPI     WebHookAPI
	UniqueID       uniqueid.Core
	GB28181API     IPCAPI
	ConfigAPI      ConfigAPI

	AccessGatewayHost *aghost.Host
	SipServer         *gbs.Server
	UserAPI           UserAPI

	EventAPI EventAPI

	RecordingAPI RecordingAPI
	MetadataAPI  metadataapi.MetadataAPI
}

// NewHTTPHandler 生成Gin框架路由内容
func NewHTTPHandler(uc *Usecase) http.Handler {
	sightcore := prepareSightCore(uc)
	uc.sightInventory.store = sightcore.store
	settings := &uc.Conf.Server
	if len(settings.HTTP.JwtSecret) == 0 {
		settings.HTTP.JwtSecret = orm.GenerateRandomString(32)
	}
	if !settings.Debug {
		gin.SetMode(gin.ReleaseMode)
	}
	g := gin.New()

	registerPProf(g, uc)

	uc.GB28181API.captures = capture.New(uc.DB, filepath.Join(uc.Conf.ConfigDir, "cover", "captures"))
	snapshot := uc.GB28181API.captureSettings()
	snapshot.applyScheduling(uc.GB28181API.captures)
	setupRouter(g, uc) // 设置路由处理函数
	closeTransport := mountTransport(g, uc)
	// 将 SIP 层 GB 报警上报桥接到事件中心，统一落库到 events 表。
	setupGBAlarmBridge(uc)
	setupEventEvidence(uc)
	handler := setupOpenPlatform(g, uc)
	sightcore.mount(g)
	if uc.AccessGateway != nil {
		mountAccessGateway(g, uc)
		handler = &accessGatewayHandler{Handler: handler, module: uc.AccessGateway}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var workers sync.WaitGroup
		workers.Go(func() { uc.upgrade.Run(ctx) })
		workers.Go(func() { stat.LoadTopContext(ctx, system.Getwd()) })
		workers.Go(func() { sampleGoroutines(ctx) })
		workers.Go(func() { uc.runONVIFEvents(ctx) })
		workers.Add(1)
		go func() { defer workers.Done(); sightcore.Run(ctx) }()
		workers.Add(1)
		go func() { defer workers.Done(); uc.GB28181API.captures.Run(ctx, uc.GB28181API.runCapture) }()
		if w := uc.EventAPI.eventCore.Workflow(); w != nil {
			workers.Add(1)
			go func() { defer workers.Done(); w.RunEvidenceWorkers(ctx) }()
		}
		workers.Go(func() { <-ctx.Done(); closeTransport() })
		workers.Wait()
	}()
	h := &captureHandler{Handler: uc.withUpgradeGate(handler), cancel: cancel, done: done}
	if uc.Conf.Media.GBSnapshotListenPort > 0 {
		h.upload = uc.GB28181API.snapshotUploadHandler()
	}
	return h
}

// setupGBAlarmBridge 注册 GB 报警回调，并把报警转成标准事件记录。
func setupGBAlarmBridge(uc *Usecase) {
	if uc == nil || uc.SipServer == nil {
		return
	}

	uc.SipServer.SetDurableAlarmHandler(func(ctx context.Context, in *gbs.AlarmEvent) error {
		dev, err := uc.GB28181API.ipc.GetDeviceByDeviceID(ctx, in.DeviceID)
		if err != nil {
			return err
		}
		in.InternalDeviceID = dev.ID
		if len(in.ChannelID) == 20 && in.ChannelID != in.DeviceID {
			ch, err := uc.GB28181API.ipc.GetChannelByDeviceChannelID(ctx, in.DeviceID, in.ChannelID)
			if err != nil {
				return err
			}
			in.InternalChannelID = ch.ID
		}
		return nil
	}, func(ctx context.Context, in *gbs.AlarmEvent) error {
		// 使用接纳时冻结的内部身份，设备离线或同国标编码重建不改变历史归属。
		started := orm.Now()
		if t, ok := in.ParseTime(); ok {
			// 使用设备上报时间；解析失败时退化为服务端当前时间。
			started = orm.Time{Time: t}
		}

		label := "gb_alarm"
		if in.AlarmMethod != "" {
			// 按报警方式细分标签，如 gb_alarm_4。
			label = "gb_alarm_" + in.AlarmMethod
		}

		// 原始报警内容序列化到 zones 字段，便于审计和回溯。
		zones, err := json.Marshal(in)
		if err != nil {
			return err
		}
		var sourceKey *string
		if key := strings.TrimSpace(in.DeliveryID); key != "" {
			sourceKey = &key
		}
		input := &event.AddEventInput{
			DID:       in.InternalDeviceID,
			CID:       in.InternalChannelID,
			StartedAt: started,
			EndedAt:   orm.Time{Time: started.Time.Add(1 * time.Second)},
			Label:     label,
			Score:     1,
			Zones:     string(zones),
			Model:     "GB28181",
			SourceKey: sourceKey,
		}
		if _, validTime := in.ParseTime(); validTime {
			_, err = uc.EventAPI.eventCore.CreateAlarmAndNotify(ctx, input, event.AlarmIdentity{
				DeviceCode: in.DeviceID, ChannelCode: in.ChannelID, Method: in.AlarmMethod, Type: in.AlarmType,
				Priority: in.AlarmPriority, EventType: in.EventType, Description: in.AlarmDescription,
				Longitude: in.Longitude, Latitude: in.Latitude,
			})
		} else {
			// 无有效设备时间时只按既有投递键去重，避免把无关报警按接收时间误合并。
			_, err = uc.EventAPI.eventCore.CreateEventAndNotify(ctx, input)
		}
		if err != nil {
			slog.Warn("alarm: save event failed", "deviceID", in.DeviceID, "channelID", in.ChannelID, "err", err)
			return err
		}
		return nil
	})
}

// NewUniqueID 唯一 id 生成器
func NewUniqueID(db *gorm.DB) uniqueid.Core {
	return uniqueid.NewCore(uniqueiddb.NewDB(db), 5)
}

func NewIPCStore(db *gorm.DB, cfg *conf.Bootstrap) ipc.Storer {
	historyCfg := ipc.DeviceHistoryConfig{}
	if cfg != nil {
		historyCfg = ipc.DeviceHistoryConfig{MaxRecords: cfg.Sip.DeviceHistory.MaxRecords, MaxDays: cfg.Sip.DeviceHistory.MaxDays}
	}
	return ipccache.NewCache(ipcdb.NewDBWithHistory(db, historyCfg))
}

func NewGBAdapter(store ipc.Storer, uni uniqueid.Core) ipc.Adapter { return ipc.NewAdapter(store, uni) }

// IPCBundle 包含 ipc.Core 和 Protocols，用于解决循环依赖
type IPCBundle struct {
	Core      ipc.Core
	Protocols map[string]ipc.Protocoler
}

// NewIPCCoreWithProtocols 创建 IPC Core 和 Protocols
// 先用临时 Core 构建 protocols（adapter 仅存引用，运行时才调用方法），再创建含 protocols 的最终 Core
func NewIPCCoreWithProtocols(ctx context.Context, store ipc.Storer, uni uniqueid.Core, adapter ipc.Adapter, smsCore sms.Core, gbsServer *gbs.Server, conf *conf.Bootstrap) IPCBundle {
	// 推拉流只需要存储能力，避免在构造协议实例时反向依赖最终 Core。
	streams := ipc.NewCore(store, uni, nil)
	drivers := map[string]ipc.Protocoler{
		ipc.TypeOnvif:   onvifadapter.NewAdapterContext(ctx, adapter, smsCore),
		ipc.TypeRTSP:    rtspadapter.NewAdapter(streams, smsCore),
		ipc.TypeRTMP:    rtmpadapter.NewAdapter(streams, conf),
		ipc.TypeGB28181: gbadapter.NewAdapter(adapter, gbsServer, smsCore),
	}
	return IPCBundle{Protocols: drivers, Core: ipc.NewCore(store, uni, drivers)}
}

func NewSMSProviderAdapter(core sms.Core) recording.SMSProvider { return adapter.NewSMSAdapter(core) }
func NewIPCProviderAdapter(bundle IPCBundle) recording.IPCProvider {
	return adapter.NewIPCAdapter(bundle.Core)
}
func NewPlayProviderAdapter(core sms.Core) recording.PlayProvider {
	return adapter.NewPlayAdapter(core)
}

// NewNotifier 创建 webhook 推送器及清理器，Targets 为空时返回真正的 nil 接口。
func NewNotifier(conf *conf.Bootstrap) (event.Dispatcher, func()) {
	cfg := conf.Server.Webhook
	if len(cfg.Targets) == 0 {
		return nil, func() {}
	}
	notifier := push.NewNotifier(cfg.Targets, cfg.MaxRetry, cfg.BufferSize)
	return notifier, notifier.Close
}

// NewEventCoreWithNotifier 在 NewEventCore 基础上注入 webhook 推送器
// notifier 为 nil 时，CreateEventAndNotify 只入库不推送
func NewEventCoreWithNotifier(conf *conf.Bootstrap, db *gorm.DB, notifier event.Dispatcher) (event.Core, func()) {
	return NewEventCore(db, conf, notifier)
}
