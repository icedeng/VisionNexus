package gbs

import (
	"context"
	"errors"
	"github.com/icedeng/VisionNexus/internal/core/sms"
	"github.com/icedeng/VisionNexus/pkg/gbs/sip"
	"github.com/icedeng/VisionNexus/pkg/zlm"
	"github.com/ixugo/goddd/pkg/conc"
	"strings"
	"testing"
	"time"
)

func TestPlayMediaConfirmationAndReplacement(t *testing.T) {
	media := &fakeRTPMediaService{mediaItems: []zlm.MediaItem{}}
	g := &GB28181API{streams: &conc.Map[string, *Streams]{}, sms: media}
	s := &Streams{StreamID: "test", mediaServer: &sms.MediaServer{ID: "node"}}
	g.streams.Store("play:test", s)
	check := func(want error) {
		t.Helper()
		err := g.waitPlayMedia(context.Background(), "play:test", s, 20*time.Millisecond)
		if !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
	}
	check(errPlayMediaTimeout)
	media.mediaErr = errors.New("node offline")
	check(media.mediaErr)
	media.mediaErr = nil
	media.mediaItems = nil
	check(nil)
	s.playReady.Store(true)
	if err := g.OnMediaStreamChanged(context.Background(), MediaStreamEvent{StreamID: s.StreamID, MediaServerID: "node", Reason: "stream_unregistered"}); err != nil || s.Stop {
		t.Fatal("late unregister stopped live stream", err)
	}
	g.markMediaStreamStopped(s, "remote_bye", true)
	check(errPlayEnded)
	if ok, _ := g.commitChannelStreamStart(context.Background(), "play:test", s); ok {
		t.Fatal("stopped stream published")
	}
	newer := &Streams{StreamID: s.StreamID}
	g.streams.Store("play:test", newer)
	g.endMissingPlay("play:test", s, "media_server_restarted")
	if current, _ := g.streams.Load("play:test"); current != newer || newer.Stop {
		t.Fatal("replacement stopped")
	}
}
func TestChannelBYERequiresRegisteredParentAndMatchingDialog(t *testing.T) {
	conn := newFlowConnection()
	memory := newFlowMemory(gb10DeviceID)
	d := memory.runtime
	d.source = conn.remote
	api := &GB28181API{streams: &conc.Map[string, *Streams]{}, svr: &Server{memoryStorer: memory}}
	remote := mustFlowAddress(t, "sip:"+gb10ChannelID+"@remote.example")
	local := mustFlowAddress(t, "sip:"+gb10PlatformID+"@local.example")
	id := sip.CallID("test-channel-bye")
	invite := sip.NewRequest("", sip.MethodInvite, remote.URI, sip.DefaultSipVersion, sip.NewHeaderBuilder().SetFrom(local).SetTo(remote).SetMethod(sip.MethodInvite).SetCallID(&id).Build(), nil)
	resp := sip.NewResponseFromRequest("", invite, 200, "OK", nil)
	resp.SetSource(conn.remote)
	stream := &Streams{DeviceID: gb10DeviceID, ChannelID: gb10ChannelID, CallID: string(id), Resp: resp}
	api.streams.Store("play:test", stream)
	send := func(want string) {
		t.Helper()
		req := sip.NewRequest("", sip.MethodBYE, local.URI, sip.DefaultSipVersion, sip.NewHeaderBuilder().SetFrom(remote).SetTo(local).SetMethod(sip.MethodBYE).SetCallID(&id).Build(), nil)
		req.SetConnection(conn)
		req.SetSource(conn.remote)
		req.SetDestination(conn.local)
		applyOutboundDialogTags(t, req, resp)
		api.sipByeGeneric(&sip.Context{Request: req, Tx: sip.NewTransaction("bye"+want, conn), DeviceID: gb10ChannelID, Source: conn.remote})
		select {
		case msg := <-conn.writes:
			if !strings.Contains(string(msg), "SIP/2.0 "+want) {
				t.Fatalf("wanted %s got %s", want, msg)
			}
		case <-time.After(time.Second):
			t.Fatal("no BYE response")
		}
	}
	send("481")
	if stream.Stop {
		t.Fatal("unbound channel ended dialog")
	}
	d.Channels.Store(gb10ChannelID, &Channel{ChannelID: gb10ChannelID, device: d})
	send("200")
	if !stream.Stop || api.streams.Len() != 0 {
		t.Fatal("remote BYE left active stream")
	}
}
