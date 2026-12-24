package gbs

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/ixugo/goddd/pkg/conc"
	"github.com/ixugo/goddd/pkg/orm"
)

// 使用同一个 SQLite 设备表完成自动建档、REGISTER 更新和后续重读。
type registrationDBMemory struct {
	*registerHandlerTestMemory
	store ipc.DeviceStorer
}

func (m *registrationDBMemory) ChangeContext(ctx context.Context, id string, save func(*ipc.Device) error, publish func(*Device)) error {
	var d ipc.Device
	if err := m.store.Update(ctx, &d, save, orm.Where("device_id = ?", id)); err != nil {
		return err
	}
	if publish != nil {
		publish(m.runtime)
	}
	return nil
}

func TestRegisterRTPMode(t *testing.T) {
	for _, tc := range []struct {
		name, header, version string
		mode                  int8
	}{
		{"2011", "1.0", "1.0", 0}, {"2014", "1.1", "1.1", 0},
		{"2016", "2.0", "2.0", 0}, {"2022", "3.0", "3.0", 0},
		{"no_header", "", "1.0", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, memory, _ := newRegisterHandlerTestAPI(t, false)
			store := api.core.Store().Device()
			memory.runtime = nil
			api.svr.memoryStorer = &registrationDBMemory{memory, store}
			register := func(header, version string, mode int8) {
				t.Helper()
				conn := newFlowConnection()
				ctx := newRegisterHandlerTestContext(t, conn, fmt.Sprintf("rtp-%d", memory.loadOrStoreCalls), 3600)
				ctx.Request.SetConnection(&registerTransportConnection{flowConnection: conn, transport: "TCP"})
				setRegisterHandlerTestVersion(ctx, header)
				api.handlerRegister(ctx)
				assertRegisterHandlerResponse(t, conn, "SIP/2.0 200 OK")
				var d ipc.Device
				if err := store.Get(t.Context(), &d, orm.Where("device_id = ?", gb10DeviceID)); err != nil {
					t.Fatal(err)
				}
				if d.StreamMode != mode || d.Transport != "tcp" || d.Ext.GBEffectiveVersion != version || memory.runtime.GBVersion() != version {
					t.Fatalf("header %q: SIP=%s mode=%d db=%s runtime=%s; want tcp/%d/%s", header, d.Transport, d.StreamMode, d.Ext.GBEffectiveVersion, memory.runtime.GBVersion(), mode, version)
				}
			}
			register(tc.header, tc.version, tc.mode)
			if tc.version != "3.0" {
				return
			}
			register("", "3.0", 0)
			register("1.0", "1.0", 0)
			register("3.0", "3.0", 0)
			if err := store.Update(t.Context(), &ipc.Device{}, func(d *ipc.Device) error {
				d.StreamMode = 2
				d.Ext.GBManualVersion = "2.0"
				return nil
			}, orm.Where("device_id = ?", gb10DeviceID)); err != nil {
				t.Fatal(err)
			}
			register("1.0", "2.0", 2)
			register("", "2.0", 2)
		})
	}
}

func TestLegacyRTPModeOnSIPTCP(t *testing.T) {
	for _, mode := range []string{historyModePlay, historyModePlayback, historyModeDownload, voiceModeTalk} {
		t.Run(mode, func(t *testing.T) {
			fixture := newCascadeDownstreamSIPFixture(t, GBVersion10)
			api := fixture.api
			adapter, _, ch := newCascadeMediaCore(t)
			media := &fakeRTPMediaService{openPort: 30000, talkPort: 30002}
			api.core, api.sms, api.streams = adapter, media, &conc.Map[string, *Streams]{}
			ms := &sms.MediaServer{ID: "local", Type: sms.ProtocolZLMediaKit, SDPIP: "192.0.2.20"}
			observed := make(chan error, 1)
			go func() {
				_ = fixture.peer.SetDeadline(time.Now().Add(3 * time.Second))
				reader := bufio.NewReader(fixture.peer)
				invite, err := readAnnexGTestSIPFrame(reader)
				if err != nil {
					observed <- err
					return
				}
				mediaLine := "video 9000 RTP/AVP 96\r\na=sendonly\r\na=rtpmap:96 PS/90000"
				if mode == voiceModeTalk {
					mediaLine = "audio 9000 RTP/AVP 8\r\na=sendrecv\r\na=rtpmap:8 PCMA/8000"
				}
				ssrc := directTCPSDPLineValue([]byte(invite), "y")
				body := "v=0\r\no=" + gb10DeviceID + " 0 0 IN IP4 192.0.2.30\r\ns=" + mode + "\r\nc=IN IP4 192.0.2.30\r\nt=0 0\r\nm=" + mediaLine + "\r\ny=" + ssrc + "\r\n"
				if _, err = io.WriteString(fixture.peer, directTCPTestResponse(invite, body, "Application/SDP")); err == nil {
					_, err = readAnnexGTestSIPFrame(reader)
				}
				if err == nil && mode == voiceModeTalk {
					err = api.startTalkRTPForMediaServer(ch.ID, ms.ID)
				}
				if !strings.Contains(invite, "SIP/2.0/TCP") || !strings.Contains(invite, " 30000 RTP/AVP ") || strings.Contains(invite, "TCP/RTP/AVP") || strings.Contains(invite, "a=setup:") {
					err = fmt.Errorf("expected UDP media over TCP signaling, got %s", invite)
				}
				observed <- err
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			var err error
			switch mode {
			case historyModePlay:
				err = api.PlayContext(ctx, &PlayInput{Channel: ch, SMS: ms, StreamMode: 1})
			case voiceModeTalk:
				err = api.StartVoice(ctx, &VoiceInput{Channel: ch, SMS: ms, StreamMode: 2, Mode: mode, SourceStream: "test-mic"})
			default:
				err = api.StartHistory(ctx, &HistoryInput{Channel: ch, SMS: ms, StreamMode: 2, Mode: mode, StartAt: time.Unix(1700000000, 0), EndAt: time.Unix(1700000060, 0)})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if media.opened.TCPMode != 0 || media.opened.TCPRTCP {
				t.Fatalf("wrong ZLM transport: %+v", media.opened)
			}
		})
	}
}

type rtpGateProbe struct {
	ExternalMediaPort
	mode int8
}

func (p *rtpGateProbe) CheckNewBusiness(_ context.Context, _ string, mode int8, _ string) (bool, error) {
	p.mode = mode
	return true, nil
}

func TestCheckLiveTransportBeforeGateway(t *testing.T) {
	api, memory := newVersionGateAPI(GBVersion11)
	api.svr.gb = api
	probe := &rtpGateProbe{}
	api.svr.SetExternalMediaPort(probe)
	for _, version := range []GBProtocolVersion{GBVersion10, GBVersion11, GBVersion20, GBVersion30} {
		memory.device.setGBVersion(version)
		for _, mode := range []int8{0, 1, 2} {
			probe.mode = -1
			if err := api.svr.CheckLiveTransport(t.Context(), gb10DeviceID, mode); err != nil {
				t.Fatal(err)
			}
			want := mode
			if version == GBVersion10 || version == GBVersion11 {
				want = 0
			}
			if probe.mode != want {
				t.Fatalf("%s mode %d: gateway got %d, want %d", version, mode, probe.mode, want)
			}
		}
	}
}
