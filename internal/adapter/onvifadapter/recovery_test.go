package onvifadapter

import (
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

	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
	"github.com/ixugo/goddd/pkg/orm"
)

// 仅关闭测试进程内模拟摄像头的 TCP 连接，不改变宿主机或其他容器的网络。
func TestONVIFDisconnectAndRecovery(t *testing.T) {
	a, db, d, _ := testAdapter(t)
	a.connectFn = nil
	var disconnected atomic.Bool
	var profiles atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if disconnected.Load() {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		env, err := wire.Parse(b)
		if err != nil || env.Operation() == nil {
			w.WriteHeader(400)
			return
		}
		op := env.Operation().Tag
		var data string
		switch op {
		case "GetCapabilities":
			data = "<Capabilities><Media><XAddr>http://camera/media</XAddr></Media></Capabilities>"
		case "GetDeviceInformation":
			data = "<Manufacturer>Test</Manufacturer>"
		case "GetProfiles":
			profiles.Add(1)
			data = `<Profiles token="main"><Name>Main</Name></Profiles>`
		case "GetStreamUri":
			data = `<MediaUri><Uri>rtsp://localhost/live</Uri></MediaUri>`
		default:
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, "<Envelope><Body><%sResponse>%s</%sResponse></Body></Envelope>", op, data, op)
	}))
	defer srv.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	d.IP = host
	d.Port, _ = strconv.Atoi(port)
	if err := db.Save(d).Error; err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	a.sendHeartbeat(ctx, d.ID)
	assertOnline(t, db, d.ID, true)
	runtime, _ := a.devices.Load(d.ID)
	if runtime.Device == nil {
		t.Fatal("未连接")
	}
	disconnected.Store(true)
	runtime.KeepaliveAt = orm.Time{Time: time.Now().Add(-heartbeatTimeout - time.Second)}
	a.sendHeartbeat(ctx, d.ID)
	assertOnline(t, db, d.ID, false)
	if runtime.Device != nil {
		t.Fatal("离线连接未失效")
	}
	disconnected.Store(false)
	a.sendHeartbeat(ctx, d.ID)
	assertOnline(t, db, d.ID, true)
	if profiles.Load() != 2 {
		t.Fatal("未重新同步目录")
	}
	if _, err := a.streamURILocked(ctx, d.ID, "main"); err != nil {
		t.Fatal(err)
	}
}
