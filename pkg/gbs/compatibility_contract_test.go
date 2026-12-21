package gbs

import (
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/pkg/gbs/m"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestCompatibilityMediaCalls(t *testing.T) {
	old := config
	defer func() { config = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/index/api/getMediaList?secret=example&stream=42&app=rtp&schema=rtsp&vhost=test":
			fmt.Fprint(w, `{"code":0,"data":[{"stream":"42","tracks":[{"codec_type":0,"codec_id":1,"width":640}]}]}`)
		case "/index/api/getRtpInfo?secret=example&stream_id=42":
			fmt.Fprint(w, `{"code":0,"exist":true}`)
		case "/index/api/startRecord?app=rtp&stream=42":
			fmt.Fprint(w, `{"code":"0"}`)
		case "/index/api/stopRecord?app=rtp&stream=42":
			fmt.Fprint(w, `{"code":-1}`)
		case "/index/api/close_streams?secret=example&stream=42":
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Errorf("unexpected media call %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	config = &m.Config{Media: m.MediaServer{RESTFUL: srv.URL, Secret: "example", HTTP: "http://media.example"}}
	result := zlmGetMediaList(zlmGetMediaListReq{streamID: "42", schema: "rtsp", app: "rtp", vhost: "test"})
	if len(result.Data) != 1 || len(result.Data[0].Tracks) != 1 || result.Data[0].Tracks[0].Width != 640 || !zlmGetMediaInfo("42").Exist {
		t.Fatalf("media response: %+v", result)
	}
	zlmCloseStream("42")
	var list = apiRecordList{items: make(map[string]*apiRecordItem)}
	args := url.Values{"stream": {"42"}, "app": {"rtp"}}
	item := list.Start("42", args)
	if found, ok := list.Get("42"); !ok || found != item || len(item.id) != 32 {
		t.Fatal("record index")
	}
	if code, _ := item.Start(); code != m.StatusSysERR {
		t.Fatal("accepted invalid duration")
	}
	if err := zlmStartRecord(args); err != nil {
		t.Fatal(err)
	}
	if code, _ := item.Stop(); code != m.StatusSysERR {
		t.Fatal("stop failure lost")
	}
	list.Stop("42")
	if _, ok := list.Get("42"); ok {
		t.Fatal("stale index")
	}
	event := notifyRecordStop("clip.mp4", url.Values{"source": {"a", "b"}})
	encoded, _ := json.Marshal(event)
	if string(encoded) != `{"method":"records.stop","data":{"source":"a","url":"http://media.example/clip.mp4"}}` {
		t.Fatalf("notification: %s", encoded)
	}
}

func TestCompatibilityPaginationAndErrors(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/?limit=x&skip=-2", nil)
	c.Set("msgid", "q")
	if m.GetLimit(c) != 20 || m.GetSort(c) != "-addtime" || m.GetSkip(c) != -2 {
		t.Fatal("paging defaults")
	}
	m.JsonResponse(c, m.StatusParamsERR, fmt.Errorf("missing"))
	if w.Code != 400 || w.Body.String() != `{"data":"missing","msgid":"q","code":"1002"}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestCompatibilityDeviceFields(t *testing.T) {
	u, err := sip.ParseURI("sip:01@edge")
	if err != nil {
		t.Fatal(err)
	}
	req := sip.NewRequest("", sip.MethodRegister, u, "SIP/2.0", nil, nil)
	for _, line := range []string{"From: <sip:01@edge>;tag=abc", "Via: SIP/2.0/TCP [::1]:5070;RPort=50;received=192.0.2.4", "Expires: 3600"} {
		fields, e := sip.ParseHeader(line)
		if e != nil {
			t.Fatal(e)
		}
		req.AppendHeader(fields[0])
	}
	req.SetSource(&net.TCPAddr{IP: net.IPv4(192, 0, 2, 4), Port: 50})
	d, ok := parserDevicesFromReqeust(req)
	if !ok || d.DeviceID != "01" || d.Region != "edge" || d.Host != "::1" || d.Port != "5070" || d.Rport != "50" || d.RAddr != "192.0.2.4" || d.Expire != "3600" || d.Source != "192.0.2.4:50" {
		t.Fatal("incorrect registration fields")
	}
	if transDeviceStatus("OFFILE") != "OFF" || transDeviceStatus("ONLINE") != "ON" || transDeviceStatus("other") != "other" || ssrc2stream("0000000255") != "000000FF" {
		t.Fatal("status or stream ID")
	}
}
