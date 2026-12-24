package sms

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/pkg/zlm"
	"github.com/ixugo/goddd/pkg/conc"
	"github.com/ixugo/goddd/pkg/orm"
	"github.com/ixugo/goddd/pkg/web"
)

const KeepaliveInterval = 2 * 15 * time.Second

type WarpMediaServer struct {
	mu            sync.RWMutex
	IsOnline      bool
	LastUpdatedAt time.Time
	Config        *MediaServer
}

func (m *WarpMediaServer) status() (bool, time.Time, *MediaServer) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.IsOnline, m.LastUpdatedAt, m.Config
}

func (m *WarpMediaServer) update(isOnline bool, lastUpdatedAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.IsOnline = isOnline
	if !lastUpdatedAt.IsZero() {
		m.LastUpdatedAt = lastUpdatedAt
	}
}

func (m *WarpMediaServer) touch(lastUpdatedAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.LastUpdatedAt = lastUpdatedAt
}

type NodeManager struct {
	storer Storer

	drivers       map[string]Driver
	cacheServers  conc.Map[string, *WarpMediaServer]
	idleDeadlines conc.Map[idleStreamKey, time.Time]
	quit          chan struct{}
	connectionMu  sync.Mutex
	managementMu  sync.RWMutex
	closeOnce     sync.Once
	wg            sync.WaitGroup
	serverPort    atomic.Int64
}

func NewNodeManager(storer Storer) *NodeManager {
	manager := &NodeManager{storer: storer, quit: make(chan struct{}, 1), drivers: map[string]Driver{
		ProtocolZLMediaKit: NewZLMDriver(), ProtocolLalmax: NewLalmaxDriver(),
	}}
	manager.wg.Go(manager.tickCheck)
	return manager
}

func (n *NodeManager) RegisterDriver(name string, driver Driver) {
	n.drivers[name] = driver
}

func (n *NodeManager) getDriver(name string) (Driver, error) {
	if name == "" {
		name = ProtocolZLMediaKit
	}
	if driver, exists := n.drivers[name]; exists {
		return driver, nil
	}
	return nil, fmt.Errorf("driver [%s] not found", name)
}

func (n *NodeManager) Close() {
	if n == nil {
		return
	}
	n.closeOnce.Do(func() {
		close(n.quit)
		n.wg.Wait()
	})
}

// tickCheck 定时检查服务是否离线
func (n *NodeManager) tickCheck() {
	poll := time.NewTicker(3 * time.Second)
	defer poll.Stop()
	inspect := func(_ string, state *WarpMediaServer) bool { n.checkMediaServer(state); return true }
	for {
		select {
		case now := <-poll.C:
			n.idleDeadlines.Range(func(key idleStreamKey, deadline time.Time) bool {
				if !deadline.After(now) {
					n.idleDeadlines.CompareAndDelete(key, deadline)
				}
				return true
			})
			n.cacheServers.Range(inspect)
		case <-n.quit:
			return
		}
	}
}

func (n *NodeManager) checkMediaServer(ms *WarpMediaServer) {
	if ms == nil {
		return
	}
	isOnline, lastUpdatedAt, config := ms.status()
	if isOnline && !lastUpdatedAt.IsZero() && time.Since(lastUpdatedAt) < KeepaliveInterval {
		return
	}
	if config == nil {
		ms.update(false, time.Time{})
		return
	}

	driver, err := n.getDriver(config.Type)
	if err != nil {
		ms.update(false, time.Time{})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err = driver.Ping(ctx, config)
	cancel()
	if err != nil {
		ms.update(false, time.Time{})
		return
	}

	// 节点可能已经重启并丢失动态 Hook 配置，恢复时必须执行完整连接流程。
	if err := n.connection(config, int(n.serverPort.Load())); err != nil {
		slog.Error("Reconnect media server failed", "id", config.ID, "err", err)
		ms.update(false, time.Time{})
	}
}

var (
	sectionPattern  = regexp.MustCompile(`^\s*\[([^]]+)]\s*$`)
	prefixedPattern = regexp.MustCompile(`(?i)^\s*api\.secret\s*=\s*([^\s#;]+)\s*$`)
	secretPattern   = regexp.MustCompile(`(?i)^\s*secret\s*=\s*([^\s#;]+)\s*$`)
)

// 读取 config.ini 文件，通过正则表达式，获取 secret 的值
func getSecret(configDir string) (string, error) {
	for _, file := range []string{"zlm.ini", "config.ini"} {
		content, err := os.ReadFile(filepath.Join(configDir, file))
		if err != nil {
			continue
		}
		inAPI := false
		for _, line := range strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n") {
			if matches := prefixedPattern.FindStringSubmatch(line); len(matches) == 2 {
				return matches[1], nil
			}
			if matches := sectionPattern.FindStringSubmatch(line); len(matches) == 2 {
				inAPI = strings.EqualFold(strings.TrimSpace(matches[1]), "api")
				continue
			}
			if inAPI {
				if matches := secretPattern.FindStringSubmatch(line); len(matches) == 2 {
					return matches[1], nil
				}
			}
		}
	}
	return "", fmt.Errorf("未找到 ZLM 媒体密钥")
}

// 容器启动时配置文件可能尚未写入，只在两次读取之间等待。
func setupSecret(bc *conf.Bootstrap) {
	if bc.Media.Secret != "" {
		return
	}
	for attempt := range 6 {
		if attempt > 0 {
			time.Sleep(200 * time.Millisecond)
		}
		secret, err := getSecret(bc.ConfigDir)
		if err == nil {
			if conf.IsRevokedSecret(secret) {
				slog.Error("ZLM 配置仍使用已泄露的历史密钥，请设置 VISIONNEXUS_MEDIA_SECRET 并同步更新媒体服务")
				return
			}
			slog.Info("发现 ZLM 配置并加载媒体密钥")
			bc.Media.Secret = secret
			return
		}
	}
	slog.Warn("未发现 zlm 配置，请通过 VISIONNEXUS_MEDIA_SECRET 或配置文件提供媒体密钥")
}

func (n *NodeManager) Run(bc *conf.Bootstrap, serverPort int) error {
	ctx := context.Background()
	n.serverPort.Store(int64(serverPort))
	setupSecret(bc)
	if bc.Media.Secret == "" {
		return fmt.Errorf("media secret is required; set VISIONNEXUS_MEDIA_SECRET or provide zlm.ini/config.ini")
	}
	cfg := bc.Media
	if driver, ok := n.drivers[ProtocolZLMediaKit].(*ZLMDriver); ok {
		if bc.LegacyAPI.Enabled {
			driver.legacy.Store(&bc.LegacyAPI)
		}
		driver.noneReaderDelaySeconds.Store(int64(cfg.StreamNoneReaderDelaySeconds))
	}
	if err := n.syncDefaultNode(ctx, bc); err != nil {
		return err
	}

	mediaServers, _, err := n.listMediaServers(ctx, &FindMediaServerInput{
		PagerFilter: web.NewPagerFilterMaxSize(),
	})
	if err != nil {
		return err
	}

	for _, node := range mediaServers {
		if node.Disabled {
			continue
		}
		n.wg.Go(func() {
			if err := n.connection(node, serverPort); err != nil {
				slog.Error("Connect media server failed", "id", node.ID, "err", err)
			}
		})
	}
	return nil
}

// 启动配置只接管连接参数，停用状态和录像路径等管理字段由数据库维护。
func (n *NodeManager) syncDefaultNode(ctx context.Context, bc *conf.Bootstrap) error {
	media := bc.Media
	publish := PublishSettings{RTMPPublishHost: media.RTMPPublishHost, RTMPPublishPort: media.RTMPPublishPort, RTMPSPublishEnabled: media.RTMPSPublishEnabled, RTMPSPublishPort: media.RTMPSPublishPort}
	if err := publish.normalize(); err != nil {
		return fmt.Errorf("默认节点推流配置错误: %w", err)
	}
	protocol := media.Type
	if protocol == "" {
		protocol = ProtocolZLMediaKit
	}
	apply := func(node *MediaServer) {
		node.ID, node.Type = DefaultMediaServerID, protocol
		node.PublishSettings = publish
		node.IP, node.HookIP, node.SDPIP = media.IP, media.WebHookIP, media.SDPIP
		node.Secret, node.Ports.HTTP = media.Secret, media.HTTPPort
		node.RTPPortRange, node.Status = media.RTPPortRange, false
	}
	node := new(MediaServer)
	err := n.storer.MediaServer().Update(ctx, node, apply, orm.Where("id=?", DefaultMediaServerID))
	if err == nil || !orm.IsErrRecordNotFound(err) {
		return err
	}
	apply(node)
	return n.storer.MediaServer().Create(ctx, node)
}

func (server *MediaServer) webhookURL(port int) (string, error) {
	host := net.JoinHostPort(server.HookIP, strconv.Itoa(port))
	endpoint, err := url.Parse("http://" + host + "/webhook")
	if err != nil {
		return "", fmt.Errorf("build media webhook URL: %w", err)
	}
	params := endpoint.Query()
	params.Set("media_server_id", server.ID)
	params.Set("secret", server.Secret)
	endpoint.RawQuery = params.Encode()
	return endpoint.String(), nil
}

// 驱动可以在连接阶段补齐端口。回调和后续配置使用同一份节点快照。
func (n *NodeManager) configureNode(ctx context.Context, server *MediaServer, port int) error {
	driver, err := n.getDriver(server.Type)
	if err != nil {
		slog.Error("获取驱动失败", "type", server.Type, "err", err)
		return err
	}
	log := slog.With("id", server.ID, "type", server.Type)
	log.Info("MediaServer 连接中...")
	if err = driver.Connect(ctx, server); err != nil {
		log.Error("MediaServer 连接失败", "err", err)
		return err
	}
	log.Info("MediaServer 连接成功")
	log.Info("MediaServer 配置设置...")
	hook, err := server.webhookURL(port)
	if err != nil {
		return err
	}
	if err = driver.Setup(ctx, server, hook); err != nil {
		log.Error("MediaServer 配置设置失败", "err", err)
	}
	return err
}

func (n *NodeManager) connection(server *MediaServer, serverPort int) error {
	if server == nil {
		return fmt.Errorf("media server is required")
	}
	n.connectionMu.Lock()
	defer n.connectionMu.Unlock()

	// 重新读取持久状态，旧心跳检查不能复活已停用、删除或更新的节点。
	var current MediaServer
	if err := n.storer.MediaServer().Get(context.Background(), &current, orm.Where("id=?", server.ID)); err != nil {
		return err
	}
	fresh := *server
	if current.ID != "" {
		fresh = current
	}
	server = &fresh
	if server.Disabled {
		n.cacheServers.Delete(server.ID)
		return nil
	}
	initial := *server
	state := &WarpMediaServer{Config: &initial}
	n.cacheServers.Store(server.ID, state)

	ctx := context.Background()
	if err := n.configureNode(ctx, server, serverPort); err != nil {
		return err
	}

	// 只有连接和动态配置都成功后，才持久化并发布在线状态。
	if err := n.storer.MediaServer().Update(ctx, &MediaServer{}, func(b *MediaServer) {
		b.Ports = server.Ports
		b.HookAliveInterval = server.HookAliveInterval
		b.Status = server.Status
	}, orm.Where("id=?", server.ID)); err != nil {
		return fmt.Errorf("save media server: %w", err)
	}
	state.mu.Lock()
	state.Config = server
	state.IsOnline = true
	state.LastUpdatedAt = time.Now()
	state.mu.Unlock()

	return nil
}

func (n *NodeManager) Keepalive(serverID string) {
	value, ok := n.cacheServers.Load(serverID)
	if !ok {
		return
	}
	value.touch(time.Now())
}

func (n *NodeManager) IsOnline(serverID string) bool {
	value, ok := n.cacheServers.Load(serverID)
	if !ok {
		return false
	}
	isOnline, _, _ := value.status()
	return isOnline
}

func (n *NodeManager) listMediaServers(ctx context.Context, in *FindMediaServerInput) ([]*MediaServer, int64, error) {
	return readMediaPage(ctx, n.storer, in)
}

type mediaRequest[In, Out any] func(Driver, context.Context, *MediaServer, *In) (Out, error)

// 连接或释放已有资源时，允许调用已停用节点的驱动。
func dispatchMedia[In, Out any](ctx context.Context, n *NodeManager, server *MediaServer, in *In, send mediaRequest[In, Out]) (Out, error) {
	driver, err := n.getDriver(server.Type)
	if err != nil {
		var zero Out
		return zero, err
	}
	return send(driver, ctx, server, in)
}

// 创建资源前重读节点状态，并持有分配读锁直到驱动返回。
func startMediaOperation[In, Out any](ctx context.Context, n *NodeManager, server *MediaServer, in *In, send mediaRequest[In, Out]) (Out, error) {
	release, err := n.beginMediaOperation(ctx, server)
	if err != nil {
		var zero Out
		return zero, err
	}
	defer release()
	return dispatchMedia(ctx, n, server, in, send)
}

// OpenRTPServer 开启RTP服务器
func (n *NodeManager) OpenRTPServer(server *MediaServer, in zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error) {
	return n.OpenRTPServerContext(context.Background(), server, in)
}

func (n *NodeManager) OpenRTPServerContext(ctx context.Context, server *MediaServer, in zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error) {
	return startMediaOperation(ctx, n, server, &in, Driver.OpenRTPServer)
}

// ConnectRTPServer 连接设备在 SDP 应答中提供的主动 TCP RTP 端点。
func (n *NodeManager) ConnectRTPServer(server *MediaServer, in zlm.ConnectRTPServerRequest) (*zlm.ConnectRTPServerResponse, error) {
	return n.ConnectRTPServerContext(context.Background(), server, in)
}

func (n *NodeManager) ConnectRTPServerContext(ctx context.Context, server *MediaServer, in zlm.ConnectRTPServerRequest) (*zlm.ConnectRTPServerResponse, error) {
	return dispatchMedia(ctx, n, server, &in, Driver.ConnectRTPServer)
}

// CloseRTPServer 关闭RTP服务器
func (n *NodeManager) CloseRTPServer(server *MediaServer, in zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error) {
	return n.CloseRTPServerContext(context.Background(), server, in)
}

func (n *NodeManager) CloseRTPServerContext(ctx context.Context, server *MediaServer, in zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error) {
	return dispatchMedia(ctx, n, server, &in, Driver.CloseRTPServer)
}

// StartSendRTP 从媒体服务器中的已有流启动 RTP 发送。
func (n *NodeManager) StartSendRTP(server *MediaServer, in zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error) {
	return n.StartSendRTPContext(context.Background(), server, in)
}

func (n *NodeManager) StartSendRTPContext(ctx context.Context, server *MediaServer, in zlm.StartSendRTPRequest) (*zlm.StartSendRTPResponse, error) {
	return startMediaOperation(ctx, n, server, &in, Driver.StartSendRTP)
}

// StartSendRTPTalk 复用设备 RTP 接收链路发送双向对讲音频。
func (n *NodeManager) StartSendRTPTalk(server *MediaServer, in zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	return n.StartSendRTPTalkContext(context.Background(), server, in)
}

func (n *NodeManager) StartSendRTPTalkContext(ctx context.Context, server *MediaServer, in zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	return startMediaOperation(ctx, n, server, &in, Driver.StartSendRTPTalk)
}

// StopSendRTP 停止媒体服务器中的 RTP 发送任务。
func (n *NodeManager) StopSendRTP(server *MediaServer, in zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	return n.StopSendRTPContext(context.Background(), server, in)
}

func (n *NodeManager) StopSendRTPContext(ctx context.Context, server *MediaServer, in zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	return dispatchMedia(ctx, n, server, &in, Driver.StopSendRTP)
}

// CloseStreams 关闭指定流
func (n *NodeManager) CloseStreams(server *MediaServer, in zlm.CloseStreamsRequest) (*zlm.CloseStreamsResponse, error) {
	return dispatchMedia(context.Background(), n, server, &in, Driver.CloseStreams)
}

// CreateStreamProxy 添加流代理
func (n *NodeManager) CreateStreamProxy(server *MediaServer, in AddStreamProxyRequest) (*zlm.AddStreamProxyResponse, error) {
	return startMediaOperation(context.Background(), n, server, &in, Driver.AddStreamProxy)
}

func (n *NodeManager) GetSnapshot(server *MediaServer, in GetSnapRequest) ([]byte, error) {
	return startMediaOperation(context.Background(), n, server, &in, Driver.GetSnapshot)
}

func (n *NodeManager) GetStreamLiveAddr(server *MediaServer, httpPrefix, host, app, stream, token string) StreamLiveAddr {
	driver, err := n.getDriver(server.Type)
	if err != nil {
		return StreamLiveAddr{Label: err.Error()}
	}
	return driver.GetStreamLiveAddr(context.Background(), server, httpPrefix, host, app, stream, token)
}

// GetMediaInfo 获取指定流的详细音视频轨道信息
func (n *NodeManager) GetMediaInfo(server *MediaServer, app, stream string) ([]zlm.MediaItem, error) {
	return n.GetMediaInfoContext(context.Background(), server, app, stream)
}

func (n *NodeManager) GetMediaInfoContext(ctx context.Context, server *MediaServer, app, stream string) ([]zlm.MediaItem, error) {
	driver, err := n.getDriver(server.Type)
	if err != nil {
		return nil, err
	}
	return driver.GetMediaInfo(ctx, server, app, stream)
}

// StartRecord 开始录制指定流
func (n *NodeManager) StartRecord(server *MediaServer, in zlm.StartRecordRequest) (*zlm.StartRecordResponse, error) {
	return startMediaOperation(context.Background(), n, server, &in, Driver.StartRecord)
}

// StopRecord 停止录制指定流
func (n *NodeManager) StopRecord(server *MediaServer, in zlm.StopRecordRequest) (*zlm.StopRecordResponse, error) {
	res, err := dispatchMedia(context.Background(), n, server, &in, Driver.StopRecord)
	if err == nil && res != nil && res.Code == zlm.Success && res.Result && in.Type == 1 && (server.Type == "" || server.Type == ProtocolZLMediaKit) {
		n.ObserveStreamIdle(server.ID, in.Vhost, in.App, in.Stream, true)
	}
	return res, err
}

// GetMediaList 批量获取所有在线流列表（含录制状态）
func (n *NodeManager) GetMediaList(server *MediaServer) (*zlm.GetMediaListResponse, error) {
	return n.GetMediaListContext(context.Background(), server)
}

// GetMediaListContext 按调用方的取消信号查询节点，不影响其他节点的状态。
func (n *NodeManager) GetMediaListContext(ctx context.Context, server *MediaServer) (*zlm.GetMediaListResponse, error) {
	driver, err := n.getDriver(server.Type)
	if err != nil {
		return nil, err
	}
	return driver.GetMediaList(ctx, server)
}
