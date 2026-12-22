package gbs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
)

func TestPTZTimedStopUsesRealSIPAfterRequestCancellation(t *testing.T) {
	fixture := newCascadeDownstreamSIPFixture(t, GBVersion10)
	t.Cleanup(func() { fixture.api.beginClose(); fixture.api.lifecycleWG.Wait() })
	ctx, cancel := context.WithCancel(t.Context())
	observed := make(chan cascadeDownstreamSIPObservation, 2)
	go func() {
		for range 2 {
			observeCascadeDownstreamSIP(fixture.peer, GBVersion10, "DeviceControl", func(string) ([]byte, error) { return nil, nil }, observed)
		}
	}()
	_, err := fixture.api.PTZContext(ctx, &PTZInput{DeviceID: gb10DeviceID, ChannelID: testCascadeChannelID, Action: PTZActionRight, Speed: 30, Timeout: 30 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	cancel() // HTTP 结束不应取消安全停止。
	first := awaitCascadeDownstreamSIPObservation(t, observed)
	second := awaitCascadeDownstreamSIPObservation(t, observed)
	for i, observation := range []cascadeDownstreamSIPObservation{first, second} {
		if observation.err != nil {
			t.Fatal(observation.err)
		}
		var request deviceControlRequest
		if err := sip.XMLDecode(cascadeDownstreamSIPBody(observation.request), &request); err != nil {
			t.Fatal(err)
		}
		wantAction := PTZActionRight
		if i == 1 {
			wantAction = PTZActionStop
		}
		want, _ := encodePTZCommand(&PTZInput{Action: wantAction, Speed: 30})
		if request.DeviceID != testCascadeChannelID || request.PTZCmd != want {
			t.Fatalf("command %d = %+v, want %s", i, request, want)
		}
	}
}

func TestPTZNewCommandCancelsOldTimedStop(t *testing.T) {
	fixture := newCascadeDownstreamSIPFixture(t, GBVersion10)
	t.Cleanup(func() { fixture.api.beginClose(); fixture.api.lifecycleWG.Wait() })
	observed := make(chan cascadeDownstreamSIPObservation, 4)
	go func() {
		for range 4 {
			observeCascadeDownstreamSIP(fixture.peer, GBVersion10, "DeviceControl", func(string) ([]byte, error) { return nil, nil }, observed)
		}
	}()
	for _, input := range []PTZInput{
		{Action: PTZActionRight, Timeout: 60 * time.Millisecond},
		{Action: PTZActionLeft, Timeout: 500 * time.Millisecond},
	} {
		input.DeviceID, input.ChannelID = gb10DeviceID, testCascadeChannelID
		if _, err := fixture.api.PTZContext(t.Context(), &input); err != nil {
			t.Fatal(err)
		}
		if observation := awaitCascadeDownstreamSIPObservation(t, observed); observation.err != nil {
			t.Fatal(observation.err)
		}
	}
	select {
	case unexpected := <-observed:
		t.Fatalf("old timer stopped a newer movement: %+v", unexpected)
	case <-time.After(110 * time.Millisecond):
	}
	stop := awaitCascadeDownstreamSIPObservation(t, observed)
	if stop.err != nil || !strings.Contains(string(cascadeDownstreamSIPBody(stop.request)), "A50F0100000000B5") {
		t.Fatalf("new timer did not send stop: %+v", stop)
	}
}

func TestDeviceControlResponseRejectsInvalidEnvelopeBeforeWait(t *testing.T) {
	memory := newFlowMemory(gb10DeviceID)
	memory.runtime.Channels.Store(gb10ChannelID, &Channel{ChannelID: gb10ChannelID, device: memory.runtime})
	api := &GB28181API{svr: &Server{memoryStorer: memory}}
	pending := &pendingDeviceControl{wait: make(chan *deviceControlResponse, 1), targetID: gb10ChannelID}
	api.pendingDeviceControl.Store(gb10DeviceID+":61", pending)
	tests := []struct {
		name string
		body string
	}{
		{name: "wrong root", body: `<Notify><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Notify>`},
		{name: "wrong command", body: `<Response><CmdType>DeviceConfig</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Response>`},
		{name: "non-positive SN", body: `<Response><CmdType>DeviceControl</CmdType><SN>0</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Response>`},
		{name: "invalid result", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>SUCCESS</Result></Response>`},
		{name: "unknown target", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>34020000001320000009</DeviceID><Result>OK</Result></Response>`},
		{name: "other owned target", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10DeviceID + `</DeviceID><Result>OK</Result></Response>`},
		{name: "duplicate result", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>ERROR</Result><Result>OK</Result></Response>`},
		{name: "unknown field", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result><VendorField>value</VendorField></Response>`},
		{name: "out of order", body: `<Response><CmdType>DeviceControl</CmdType><DeviceID>` + gb10ChannelID + `</DeviceID><SN>61</SN><Result>OK</Result></Response>`},
		{name: "nested result", body: `<Response><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result><Value>OK</Value></Result></Response>`},
		{name: "root attribute", body: `<Response vendor="x"><CmdType>DeviceControl</CmdType><SN>61</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Response>`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "device-control-invalid-"+test.name, []byte(test.body), api.sipMessageDeviceControl)
			if !strings.Contains(response, "SIP/2.0 400") {
				t.Fatalf("invalid DeviceControl response = %s", response)
			}
		})
	}
	select {
	case result := <-pending.wait:
		t.Fatalf("invalid DeviceControl resolved pending request: %+v", result)
	default:
	}
}

func TestDeviceControlResponseWithoutPendingIsAcknowledged(t *testing.T) {
	memory := newFlowMemory(gb10DeviceID)
	memory.runtime.Channels.Store(gb10ChannelID, &Channel{ChannelID: gb10ChannelID, device: memory.runtime})
	api := &GB28181API{svr: &Server{memoryStorer: memory}}
	body := `<Response><CmdType>DeviceControl</CmdType><SN>62</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Response>`
	response := runFlowHandler(t, newFlowConnection(), api, sip.MethodMessage, "device-control-late-response", []byte(body), api.sipMessageDeviceControl)
	if !strings.Contains(response, "SIP/2.0 200") {
		t.Fatalf("late DeviceControl response = %s", response)
	}
	if countSyncMap(&api.pendingDeviceControl) != 0 {
		t.Fatal("late DeviceControl response created pending state")
	}
}

func TestDeviceControlResponseCompletesOnlyAfterSuccessfulSIPOK(t *testing.T) {
	tests := []struct {
		name     string
		writeErr error
		complete bool
	}{
		{name: "success", complete: true},
		{name: "write failure", writeErr: errors.New("write failed")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			memory := newFlowMemory(gb10DeviceID)
			memory.runtime.Channels.Store(gb10ChannelID, &Channel{ChannelID: gb10ChannelID, device: memory.runtime})
			api := &GB28181API{svr: &Server{memoryStorer: memory}}
			pending := &pendingDeviceControl{wait: make(chan *deviceControlResponse, 1), targetID: gb10ChannelID}
			api.pendingDeviceControl.Store(gb10DeviceID+":63", pending)
			body := []byte(`<Response><CmdType>DeviceControl</CmdType><SN>63</SN><DeviceID>` + gb10ChannelID + `</DeviceID><Result>OK</Result></Response>`)
			conn, done := startBlockingFlowHandler(t, api, sip.MethodMessage, "device-control-commit-"+test.name, body, api.sipMessageDeviceControl, test.writeErr)
			completedBeforeSIP := false
			select {
			case <-pending.wait:
				completedBeforeSIP = true
			default:
			}
			finishBlockingFlowHandler(t, conn, done)
			if completedBeforeSIP {
				t.Fatal("DeviceControl response completed before SIP 200 was written")
			}
			completed := false
			select {
			case <-pending.wait:
				completed = true
			default:
			}
			if completed != test.complete {
				t.Fatalf("DeviceControl completed = %v, want %v", completed, test.complete)
			}
		})
	}
}

func TestDeviceControlRequestUsesStandardExtraInfoElement(t *testing.T) {
	body, err := sip.XMLEncode(deviceControlRequest{
		CmdType:   ptzCmdTypeDeviceControl,
		SN:        1,
		DeviceID:  gb10ChannelID,
		PTZCmd:    "A50F0100000000B5",
		ExtraInfo: "vendor",
	})
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, "<ExtraInfo>vendor</ExtraInfo>") || strings.Contains(text, "<ExtralInfo>") {
		t.Fatalf("DeviceControl ExtraInfo element = %s", text)
	}
}

func TestPTZMotionVersionMatrix(t *testing.T) {
	// 按附录 A 表 A.4、A.5 独立列出速度 40 的完整指令，避免用被测编码器生成期望值。
	tests := []struct {
		action PTZAction
		want   string
	}{
		{PTZActionUp, "A50F01082828F0FD"},
		{PTZActionDown, "A50F01042828F0F9"},
		{PTZActionLeft, "A50F01022828F0F7"},
		{PTZActionRight, "A50F01012828F0F6"},
		{PTZActionLeftUp, "A50F010A2828F0FF"},
		{PTZActionLeftDown, "A50F01062828F0FB"},
		{PTZActionRightUp, "A50F01092828F0FE"},
		{PTZActionRightDown, "A50F01052828F0FA"},
		{PTZActionZoomIn, "A50F01102828F005"},
		{PTZActionZoomOut, "A50F01202828F015"},
		{PTZActionStop, "A50F0100000000B5"},
	}
	for _, version := range []GBProtocolVersion{GBVersion10, GBVersion11, GBVersion20, GBVersion30} {
		t.Run(version.StandardName(), func(t *testing.T) {
			fixture := newCascadeDownstreamSIPFixture(t, version)
			for _, tc := range tests {
				t.Run(string(tc.action), func(t *testing.T) {
					observed := make(chan cascadeDownstreamSIPObservation, 1)
					go observeCascadeDownstreamSIP(fixture.peer, version, "DeviceControl", func(string) ([]byte, error) { return nil, nil }, observed)
					_, err := fixture.api.PTZContext(t.Context(), &PTZInput{
						DeviceID: gb10DeviceID, ChannelID: testCascadeChannelID, Action: tc.action, Speed: 40,
					})
					if err != nil {
						t.Fatal(err)
					}
					frame := awaitCascadeDownstreamSIPObservation(t, observed)
					if frame.err != nil {
						t.Fatal(frame.err)
					}
					if got := annexGTestSIPHeader(frame.request, "X-GB-Ver"); got != string(version) {
						t.Fatalf("X-GB-Ver = %q, want %q", got, version)
					}
					var req deviceControlRequest
					if err := sip.XMLDecode(cascadeDownstreamSIPBody(frame.request), &req); err != nil {
						t.Fatal(err)
					}
					if req.PTZCmd != tc.want {
						t.Fatalf("PTZCmd = %s, want %s", req.PTZCmd, tc.want)
					}
				})
			}
		})
	}
}

func TestNormalizeZoomSpeed(t *testing.T) {
	tests := []struct {
		name  string
		speed uint8
		want  uint8
	}{
		{name: "stop remains zero", speed: 0, want: 0},
		{name: "protocol range unchanged", speed: 8, want: 8},
		{name: "large api speed clamps to four bit max", speed: 40, want: 15},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeZoomSpeed(tt.speed); got != tt.want {
				t.Fatalf("normalizeZoomSpeed(%d) = %d, want %d", tt.speed, got, tt.want)
			}
		})
	}
}

func TestOpenPlatformSafetyStopPackets(t *testing.T) {
	for _, tc := range []struct {
		action PTZAction
		code   byte
	}{{"fi_stop", 0x40}, {"cruise_stop", 0x88}, {"scan_stop", 0x89}, {PTZActionStop, 0}} {
		raw, e := encodePTZCommand(&PTZInput{Action: tc.action, Group: 17, Speed: 80})
		if e != nil {
			t.Fatal(e)
		}
		cmd, e := parsePTZCommand(raw)
		if e != nil || cmd[3] != tc.code || cmd[4] != 0 || cmd[5] != 0 || cmd[6] != 0 {
			t.Fatal("unsafe stop command", tc.action, raw, e)
		}
	}
}
