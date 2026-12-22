package api

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/core/event"
	"github.com/icedeng/VisionNexus/internal/core/event/store/eventdb"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/internal/onvifwire"
	"github.com/icedeng/VisionNexus/internal/transport"
	"github.com/ixugo/goddd/domain/uniqueid"
	"github.com/ixugo/goddd/pkg/web"
	"gorm.io/gorm"
)

func TestONVIFMonitorRecovery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	defer pool.Close()
	var subscriptions, pulls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		env, err := onvifwire.Parse(raw)
		if err != nil || env.Operation() == nil {
			w.WriteHeader(400)
			return
		}
		op := env.Operation().Tag
		var body string
		switch op {
		case "GetCapabilities":
			body = `<Capabilities><Media><XAddr>http://camera/media</XAddr></Media><Events><XAddr>http://camera/events</XAddr></Events></Capabilities>`
		case "GetDeviceInformation":
			body = `<Manufacturer>Simulation</Manufacturer>`
		case "GetProfiles":
			body = `<Profiles token="main"><Name>Main</Name><VideoSourceConfiguration><SourceToken>s1</SourceToken></VideoSourceConfiguration></Profiles>`
		case "CreatePullPointSubscription":
			subscriptions.Add(1)
			body = `<SubscriptionReference><Address>/subscription</Address></SubscriptionReference>`
		case "PullMessages":
			if pulls.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			for _, op := range []string{"Initialized", "Changed", "Changed"} {
				body += `<NotificationMessage><Topic>Motion</Topic><Message><Message UtcTime="2026-12-21T10:00:00Z" PropertyOperation="` + op + `"><Source><SimpleItem Name="VideoSourceToken" Value="s1"/></Source><Data><SimpleItem Name="IsMotion" Value="true"/></Data></Message></Message></NotificationMessage>`
			}
		case "Unsubscribe", "Renew":
		default:
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, "<Envelope><Body><%sResponse>%s</%sResponse></Body></Envelope>", op, body, op)
	}))
	defer srv.Close()
	store := ipcdb.NewDB(db).AutoMigrate(true)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	n, _ := strconv.Atoi(port)
	d := ipc.Device{ID: "onvif_sim", DeviceID: "onvif_sim", IP: host, Port: n, Type: ipc.TypeOnvif, IsOnline: true}
	if err := db.AutoMigrate(&event.ONVIFSubscription{}, &event.Event{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&d).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ipc.Channel{ID: "pr123", DID: d.ID, ChannelID: "main", DeviceID: d.ID, Type: ipc.TypeOnvif}).Error; err != nil {
		t.Fatal(err)
	}
	a := onvifadapter.NewAdapterContext(t.Context(), ipc.NewAdapter(store, uniqueid.Core{}), sms.Core{})
	defer a.Close()
	if err := a.InitDevice(t.Context(), &d); err != nil {
		t.Fatal(err)
	}
	core := event.NewCore(eventdb.NewDB(db), nil)
	uc := &Usecase{DB: db, GB28181API: IPCAPI{ipc: ipc.NewCore(store, uniqueid.Core{}, map[string]ipc.Protocoler{ipc.TypeOnvif: a})}, EventAPI: EventAPI{eventCore: core}}
	r := gin.New()
	registerONVIFEvents(r.Group("/:id"), uc)
	set := func(enabled bool) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("PUT", "/onvif_sim/event-monitor", strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, enabled))))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	set(true)
	var sub event.ONVIFSubscription
	if err := db.Take(&sub).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); uc.runONVIFEvents(ctx) }()
	defer func() { cancel(); <-done }()
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		if state, _ := uc.monitor.states.Load(sub.Generation); state == "connected" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if subscriptions.Load() < 2 || pulls.Load() < 2 {
		t.Fatalf("未在 503 后重订阅 %d/%d", subscriptions.Load(), pulls.Load())
	}
	var events []event.Event
	if err := db.Find(&events).Error; err != nil || len(events) != 1 || events[0].CID != "pr123" || !strings.Contains(events[0].Zones, "Changed") {
		t.Fatalf("事件映射或去重失败 %v %+v", err, events)
	}
	set(false)
	if err := uc.saveONVIFEvent(t.Context(), sub, onvifadapter.Event{Topic: "late", Operation: "Changed"}, nil); err == nil {
		t.Fatal("关闭订阅后仍接受迟到消息")
	}
	stamp := time.Now().Unix()
	for range 2 {
		if err := saveTransportAlarm(t.Context(), core, transport.Position{SIM: "013000000012", Alarm: "00000001", NewAlarm: 1, PositionAt: stamp, ReceivedAt: stamp}); err != nil {
			t.Fatal(err)
		}
	}
	for source, expected := range map[string]int64{"onvif": 1, "transport": 1, "alarm": 2, "ai": 0} {
		_, total, err := core.ListEvents(t.Context(), &event.FindEventInput{Source: source, PagerFilter: web.PagerFilter{Page: 1, Size: 10}})
		if err != nil || total != expected {
			t.Fatalf("来源 %s 预期 %d 实际 %d %v", source, expected, total, err)
		}
	}
}
