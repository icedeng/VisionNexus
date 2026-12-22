package gbs

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/icedeng/VisionNexus/pkg/gbs/m"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

func TestCompatibilityLoadSYSInfoPreservesConfiguredDevice(t *testing.T) {
	before, previous := m.MConfig, config
	t.Cleanup(func() { m.MConfig, config = before, previous })
	m.MConfig = nil
	LoadSYSInfo()
	if err := recordCommand(legacyConfig(), "stopRecord", ""); err == nil {
		t.Fatal("未配置媒体服务时停止录像应返回错误")
	}
	info := &m.SysInfo{LID: "local"}
	m.MConfig = &m.Config{GB28181: info, Media: m.MediaServer{RTP: "rtp://127.0.0.1:10000"}}
	LoadSYSInfo()
	if m.DefaultInfo() != info || info.MediaServerRtpPort != 10000 || !info.MediaServerRtpIP.IsLoopback() {
		t.Fatal("旧版配置加载未保留设备或媒体地址")
	}
	const id = "compat-reload"
	_activeDevices.Store(id, Devices{DeviceID: id})
	StreamList.Response.Store(id, &Streams{ChannelID: id})
	StreamList.Succ.Store(id, id)
	item := RecordList.Start(id, nil)
	t.Cleanup(func() {
		_activeDevices.Delete(id)
		StreamList.Response.Delete(id)
		StreamList.Succ.Delete(id)
		RecordList.Stop(id)
	})
	m.MConfig.Media.RTP = "rtp://["
	LoadSYSInfo()
	if info.MediaServerRtpPort != 10000 || !info.MediaServerRtpIP.IsLoopback() {
		t.Fatal("错误地址覆盖了有效配置")
	}
	if dev, ok := _activeDevices.Get(id); !ok || dev.DeviceID != id {
		t.Fatal("重载丢失活动设备")
	}
	if found, ok := RecordList.Get(id); !ok || found != item {
		t.Fatal("重载丢失录制索引")
	}
	if _, ok := StreamList.Response.Load(id); !ok {
		t.Fatal("重载丢失播放索引")
	}
	if _, ok := StreamList.Succ.Load(id); !ok {
		t.Fatal("重载丢失直播索引")
	}
	SipStopPlay(id)
	if _, ok := StreamList.Succ.Load(id); ok {
		t.Fatal("重载后停止播放未清理直播索引")
	}
}

func TestCompatibilitySipStopPlayBeforeInit(t *testing.T) {
	oldList, oldConfig := StreamList, config
	t.Cleanup(func() { StreamList, config = oldList, oldConfig })
	StreamList, config = streamsList{}, nil
	SipStopPlay("missing")
	StreamList.Response = new(sync.Map)
	for _, value := range []any{42, (*Streams)(nil), &Streams{ChannelID: "ch"}} {
		StreamList.Response.Store("test", value)
		SipStopPlay("test")
	}
	if _, exists := StreamList.Response.Load("test"); exists {
		t.Fatal("缺少直播索引时未清理有效的播放记录")
	}
}

func TestCompatibilityMediaCalls(t *testing.T) {
	old := config
	defer func() { config = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/index/api/getMediaList?secret=example&stream=42&app=rtp&schema=rtsp&vhost=test":
			fmt.Fprint(w, `{"code":0,"data":[{"stream":"42","tracks":[{"codec_type":0,"codec_id":1,"width":640}]}]}`)
		case "/index/api/getRtpInfo?secret=example&stream_id=42%2B%26":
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
	if len(result.Data) != 1 || len(result.Data[0].Tracks) != 1 || result.Data[0].Tracks[0].Width != 640 || !zlmGetMediaInfo("42+&").Exist {
		t.Fatalf("media response: %+v", result)
	}
	zlmCloseStream("42")
	var list apiRecordList
	args := url.Values{"stream": {"42"}, "app": {"rtp"}}
	item := list.Start("42", args)
	if found, ok := list.Get("42"); !ok || found != item || len(item.id) != 32 {
		t.Fatal("record index")
	}
	if code, _ := item.Start(); code != m.StatusSysERR {
		t.Fatal("accepted invalid duration")
	}
	if err := recordCommand(legacyConfig(), "startRecord", args.Encode()); err != nil {
		t.Fatal(err)
	}
	if code, _ := item.Stop(); code != m.StatusSysERR {
		t.Fatal("stop failure lost")
	}
	item.Resp("first")
	item.Resp("duplicate")
	if !item.received || item.location != "first" {
		t.Fatal("重复回调覆盖了首次结果")
	}
	item.watch(0)
	if item.stopped || item.notified {
		t.Fatal("停止失败不能生成完成通知")
	}
	list.Stop("42")
	select {
	case <-item.clos:
	default:
		t.Fatal("移除录像索引未通知等待协程")
	}
	if _, ok := list.Get("42"); ok {
		t.Fatal("stale index")
	}
	event := notifyRecordStop(legacyConfig(), "clip.mp4", url.Values{"source": {"a", "b"}})
	encoded, _ := json.Marshal(event)
	if string(encoded) != `{"method":"records.stop","data":{"source":"a","url":"http://media.example/clip.mp4"}}` {
		t.Fatalf("notification: %s", encoded)
	}
}

func TestCompatibilityRecordCompletion(t *testing.T) {
	before, previous := m.MConfig, config
	t.Cleanup(func() { m.MConfig, config = before, previous })
	var list apiRecordList
	notifications := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index/api/startRecord":
			fmt.Fprint(w, `{"code":0}`)
		case "/index/api/stopRecord":
			if r.URL.Query().Get("stream") == "early" {
				item, ok := list.Get("early")
				if !ok {
					t.Error("录制索引丢失")
					return
				}
				item.Resp("early.mp4")
				list.Stop("early")
			}
			fmt.Fprint(w, `{"code":0}`)
		case "/notify":
			var event struct{ Data map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
				t.Error(err)
			}
			notifications <- event.Data["url"]
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	m.MConfig = &m.Config{
		Record: m.RecordCfg{Recordmax: 1}, Media: m.MediaServer{RESTFUL: srv.URL, HTTP: "https://media.example"},
		NotifyMap: map[string]string{NotifyMethodRecordStop: srv.URL + "/notify"},
	}
	LoadSYSInfo()
	args := url.Values{"stream": {"early"}}
	early := list.Start("early", args)
	if status, err := early.Start(); status != m.StatusSucc {
		t.Fatal(err)
	}
	args.Set("stream", "late")
	late := list.Start("late", args)
	late.watch(0)
	m.MConfig.NotifyMap[NotifyMethodRecordStop] = ""
	m.MConfig.Media.RESTFUL = ""
	LoadSYSInfo()
	late.Resp("late.mp4")
	late.Resp("duplicate.mp4")
	list.Stop("late")
	want := map[string]bool{"https://media.example/early.mp4": true, "https://media.example/late.mp4": true}
	for len(want) > 0 {
		select {
		case got := <-notifications:
			if !want[got] {
				t.Fatalf("重复或错误的录像通知 %q", got)
			}
			delete(want, got)
		case <-time.After(5 * time.Second):
			t.Fatalf("缺少录像通知 %v", want)
		}
	}
	early.Resp("duplicate.mp4")
	if early.location != "early.mp4" || late.location != "late.mp4" {
		t.Fatal("重复回调覆盖了已投递的路径")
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
