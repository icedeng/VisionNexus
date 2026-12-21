package sms

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/icedeng/VisionNexus/pkg/zlm"
	"github.com/ixugo/goddd/pkg/orm"
)

type heartbeatProbe struct {
	nodeManagerTestDriver
	attempts atomic.Int32
}

func (p *heartbeatProbe) Ping(context.Context, *MediaServer) error {
	if p.attempts.Add(1) == 1 {
		return errors.New("offline")
	}
	return nil
}

func TestKeepaliveRefreshAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := NewNodeManager(&nodeManagerTestStore{})
		defer manager.Close()
		driver := &heartbeatProbe{}
		manager.RegisterDriver("test", driver)
		start := time.Now()
		manager.cacheServers.Store("local", &WarpMediaServer{Config: &MediaServer{ID: "local", Type: "test"}, IsOnline: true, LastUpdatedAt: start})
		manager.cacheServers.Store("empty", &WarpMediaServer{LastUpdatedAt: start})
		for _, delay := range []time.Duration{time.Second, 25 * time.Second} {
			time.Sleep(delay)
			for _, id := range []string{"local", "empty", "unknown"} {
				manager.Keepalive(id)
			}
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		state, _ := manager.cacheServers.Load("local")
		online, last, _ := state.status()
		if !online || last.Sub(start) != 26*time.Second || driver.attempts.Load() != 0 || manager.IsOnline("empty") || manager.IsOnline("unknown") {
			t.Fatal("心跳没有按节点续期")
		}
		time.Sleep(26 * time.Second)
		synctest.Wait()
		if manager.IsOnline("local") || driver.attempts.Load() != 1 {
			t.Fatal("过期后探测失败应离线")
		}

		time.Sleep(3 * time.Second)
		synctest.Wait()
		manager.Close()
		if !manager.IsOnline("local") || driver.attempts.Load() != 2 || driver.connects != 1 || driver.setups != 1 {
			t.Fatal("恢复后必须重新下发配置")
		}
	})
}

type nodeManagerTestStore struct {
	updateErr error
}

func (s *nodeManagerTestStore) MediaServer() MediaServerStorer {
	return nodeManagerTestMediaStore{updateErr: s.updateErr}
}

type nodeManagerTestMediaStore struct {
	updateErr error
}

func (s nodeManagerTestMediaStore) List(context.Context, *[]*MediaServer, orm.Pager, ...orm.QueryOption) (int64, error) {
	return 0, nil
}

func (s nodeManagerTestMediaStore) Get(context.Context, *MediaServer, ...orm.QueryOption) error {
	return nil
}

func (s nodeManagerTestMediaStore) Create(context.Context, *MediaServer) error {
	return nil
}

func (s nodeManagerTestMediaStore) Update(_ context.Context, model *MediaServer, changeFn func(*MediaServer), _ ...orm.QueryOption) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	changeFn(model)
	return nil
}

func (s nodeManagerTestMediaStore) Delete(context.Context, *MediaServer, ...orm.QueryOption) error {
	return nil
}

type nodeManagerTestDriver struct {
	Driver
	connectErr error
	setupErr   error
	pingErr    error
	connects   int
	setups     int
	pings      int
	closeCtx   context.Context
	stopCtx    context.Context
	openCtx    context.Context
	talkCtx    context.Context
	infoCtx    context.Context
}

func (d *nodeManagerTestDriver) Protocol() string { return "test" }

func (d *nodeManagerTestDriver) Connect(context.Context, *MediaServer) error {
	d.connects++
	return d.connectErr
}

func (d *nodeManagerTestDriver) Setup(context.Context, *MediaServer, string) error {
	d.setups++
	return d.setupErr
}

func (d *nodeManagerTestDriver) Ping(context.Context, *MediaServer) error {
	d.pings++
	return d.pingErr
}

func (d *nodeManagerTestDriver) CloseRTPServer(ctx context.Context, _ *MediaServer, _ *zlm.CloseRTPServerRequest) (*zlm.CloseRTPServerResponse, error) {
	d.closeCtx = ctx
	return &zlm.CloseRTPServerResponse{Hit: 1}, nil
}

func (d *nodeManagerTestDriver) StopSendRTP(ctx context.Context, _ *MediaServer, _ *zlm.StopSendRTPRequest) (*zlm.StopSendRTPResponse, error) {
	d.stopCtx = ctx
	return &zlm.StopSendRTPResponse{}, nil
}

func (d *nodeManagerTestDriver) OpenRTPServer(ctx context.Context, _ *MediaServer, _ *zlm.OpenRTPServerRequest) (*zlm.OpenRTPServerResponse, error) {
	d.openCtx = ctx
	return &zlm.OpenRTPServerResponse{Port: 30000}, nil
}

func (d *nodeManagerTestDriver) StartSendRTPTalk(ctx context.Context, _ *MediaServer, _ *zlm.StartSendRTPTalkRequest) (*zlm.StartSendRTPResponse, error) {
	d.talkCtx = ctx
	return &zlm.StartSendRTPResponse{LocalPort: 30000}, nil
}

func (d *nodeManagerTestDriver) GetMediaInfo(ctx context.Context, _ *MediaServer, _, _ string) ([]zlm.MediaItem, error) {
	d.infoCtx = ctx
	return []zlm.MediaItem{{}}, nil
}

func TestNodeManagerRTPStopOperationsPropagateContext(t *testing.T) {
	type contextKey struct{}
	ctx := context.WithValue(t.Context(), contextKey{}, "cleanup")
	nm := NewNodeManager(&nodeManagerTestStore{})
	defer nm.Close()
	driver := &nodeManagerTestDriver{}
	nm.RegisterDriver("test", driver)
	server := &MediaServer{Type: "test"}

	if _, err := nm.CloseRTPServerContext(ctx, server, zlm.CloseRTPServerRequest{StreamID: "stream-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := nm.StopSendRTPContext(ctx, server, zlm.StopSendRTPRequest{Stream: "stream-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := nm.OpenRTPServerContext(ctx, server, zlm.OpenRTPServerRequest{StreamID: "stream-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := nm.StartSendRTPTalkContext(ctx, server, zlm.StartSendRTPTalkRequest{Stream: "stream-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := nm.GetMediaInfoContext(ctx, server, "live", "stream-1"); err != nil {
		t.Fatal(err)
	}
	if got := driver.closeCtx.Value(contextKey{}); got != "cleanup" {
		t.Fatalf("CloseRTPServer context marker = %v", got)
	}
	if got := driver.stopCtx.Value(contextKey{}); got != "cleanup" {
		t.Fatalf("StopSendRTP context marker = %v", got)
	}
	if got := driver.openCtx.Value(contextKey{}); got != "cleanup" {
		t.Fatalf("OpenRTPServer context marker = %v", got)
	}
	if got := driver.talkCtx.Value(contextKey{}); got != "cleanup" {
		t.Fatalf("StartSendRTPTalk context marker = %v", got)
	}
	if got := driver.infoCtx.Value(contextKey{}); got != "cleanup" {
		t.Fatalf("GetMediaInfo context marker = %v", got)
	}
}

func TestNodeManagerConnectionPublishesOnlineOnlyAfterFullSetup(t *testing.T) {
	nm := NewNodeManager(&nodeManagerTestStore{})
	defer nm.Close()
	driver := &nodeManagerTestDriver{}
	nm.RegisterDriver("test", driver)
	server := &MediaServer{ID: "test", Type: "test", HookIP: "127.0.0.1"}

	if err := nm.connection(server, 8080); err != nil {
		t.Fatal(err)
	}
	if !nm.IsOnline(server.ID) || driver.connects != 1 || driver.setups != 1 {
		t.Fatalf("connection state: online=%v connects=%d setups=%d", nm.IsOnline(server.ID), driver.connects, driver.setups)
	}
	nm.Close()
}

func TestNodeManagerConnectionFailureStaysOffline(t *testing.T) {
	tests := []struct {
		name       string
		connectErr error
		setupErr   error
		updateErr  error
	}{
		{name: "connect", connectErr: errors.New("connect failed")},
		{name: "setup", setupErr: errors.New("setup failed")},
		{name: "persist", updateErr: errors.New("db unavailable")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nm := NewNodeManager(&nodeManagerTestStore{updateErr: test.updateErr})
			defer nm.Close()
			driver := &nodeManagerTestDriver{connectErr: test.connectErr, setupErr: test.setupErr}
			nm.RegisterDriver("test", driver)
			server := &MediaServer{ID: "test", Type: "test", HookIP: "127.0.0.1"}

			if err := nm.connection(server, 8080); err == nil {
				t.Fatal("connection error = nil")
			}
			if nm.IsOnline(server.ID) {
				t.Fatal("failed connection reported online")
			}
		})
	}
}

func TestNodeManagerReconnectReappliesSetup(t *testing.T) {
	nm := NewNodeManager(&nodeManagerTestStore{})
	defer nm.Close()
	nm.serverPort.Store(8080)
	driver := &nodeManagerTestDriver{}
	nm.RegisterDriver("test", driver)
	server := &MediaServer{ID: "test", Type: "test", HookIP: "127.0.0.1"}
	state := &WarpMediaServer{Config: server}
	nm.cacheServers.Store(server.ID, state)

	nm.checkMediaServer(state)
	if !nm.IsOnline(server.ID) || driver.pings != 1 || driver.connects != 1 || driver.setups != 1 {
		t.Fatalf("reconnect state: online=%v pings=%d connects=%d setups=%d", nm.IsOnline(server.ID), driver.pings, driver.connects, driver.setups)
	}
}

var _ Driver = (*nodeManagerTestDriver)(nil)
