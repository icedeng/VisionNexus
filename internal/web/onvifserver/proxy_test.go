package onvifserver

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	cam "github.com/icedeng/VisionNexus/internal/adapter/onvifadapter"
	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/ipc/store/ipcdb"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	wire "github.com/icedeng/VisionNexus/internal/onvifwire"
	"github.com/ixugo/goddd/domain/uniqueid"
	"gorm.io/gorm"
)

func TestExternalClientRecordingAndPTZ(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	actions := make(chan string, 4)
	camera := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		e, err := wire.Parse(b)
		if err != nil || !e.Authenticated("camera", "cam-pass") {
			w.WriteHeader(401)
			return
		}
		op := e.Operation()
		var data string
		switch op.Tag {
		case "GetCapabilities":
			data = `<Capabilities><Media><XAddr>http://camera/media</XAddr></Media><PTZ><XAddr>http://camera/ptz</XAddr></PTZ><Extension><Recording><XAddr>http://camera/recording</XAddr></Recording></Extension></Capabilities>`
		case "GetDeviceInformation":
			data = `<Model>NVR</Model>`
		case "GetProfiles":
			data = `<Profiles token="cameraMain"><Name>Main</Name></Profiles>`
		case "GetRecordings":
			data = `<RecordingItem><RecordingToken>r1</RecordingToken><Configuration><Source><Name>SD card</Name><SourceId>main</SourceId></Source></Configuration></RecordingItem>`
		case "Stop", "ContinuousMove", "GotoPreset":
			actions <- op.Tag + "/" + wire.Text(op, "ProfileToken")
		default:
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, "<Envelope><Body><%sResponse>%s</%sResponse></Body></Envelope>", op.Tag, data, op.Tag)
	}))
	defer camera.Close()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	must(err)
	sql, err := db.DB()
	must(err)
	sql.SetMaxOpenConns(1)
	defer sql.Close()
	store := ipcdb.NewDB(db).AutoMigrate(true)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(camera.URL, "http://"))
	n, _ := strconv.Atoi(port)
	d := ipc.Device{ID: "onvif_1", DeviceID: "onvif_1", Type: ipc.TypeOnvif, IP: host, Port: n, Username: "camera", Password: "cam-pass", IsOnline: true}
	must(db.Create(&d).Error)
	must(db.Create(&ipc.Channel{ID: "cam1", DID: d.ID, DeviceID: d.ID, ChannelID: "cameraMain", Type: ipc.TypeOnvif, IsOnline: true}).Error)
	a := cam.NewAdapterContext(t.Context(), ipc.NewAdapter(store, uniqueid.Core{}), sms.Core{})
	defer a.Close()
	must(a.InitDevice(t.Context(), &d))
	core := ipc.NewCore(store, uniqueid.Core{}, map[string]ipc.Protocoler{ipc.TypeOnvif: a})
	cfg := conf.DefaultConfig()
	cfg.Server.ONVIF = conf.ServerONVIF{Username: "viewer", Password: "external", AllowPTZ: true, AllowRecordings: true}
	provider := NewStreamProvider(core, sms.Core{}, &cfg)
	h := soapHandler(provider, &cfg, "test", "")
	send := func(name string) wire.Envelope {
		env := wire.New()
		env.Sign("viewer", "external")
		op := env.Body.CreateElement(name)
		wire.Field(op, "ProfileToken", "cam1")
		wire.Field(op, "PresetToken", "1")
		op.CreateElement("Velocity").CreateElement("PanTilt").CreateAttr("x", "0.5")
		raw, err := env.Doc.WriteToBytes()
		must(err)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", "/onvif/device_service", bytes.NewReader(raw)))
		if w.Code != 200 {
			t.Fatalf("%s: %d", name, w.Code)
		}
		resp, err := wire.Parse(w.Body.Bytes())
		must(err)
		return resp
	}
	for _, op := range []string{"ContinuousMove", "Stop", "GotoPreset"} {
		send(op)
		select {
		case got := <-actions:
			if got != op+"/cameraMain" {
				t.Fatal(got)
			}
		default:
			t.Fatal("未转发")
		}
	}
	res := send("GetRecordings")
	if wire.Text(res.Operation(), "RecordingItem/Configuration/Source/Name") != "SD card" {
		t.Fatal("未读取录像目录")
	}
}
