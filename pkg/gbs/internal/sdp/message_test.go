package sdp

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSessionAndMediaScope(t *testing.T) {
	raw := "v=0\no=cam 3 4 IN IP6 2001:db8::1\ns=Play\nc=IN IP6 2001:db8::2\nt=0 0\na=setup:active\nm=video 5000 TCP/RTP/AVP 96 98\nc=IN IP4 192.0.2.1\na=rtpmap:96 PS/90000\na=rtpmap:98 H264/90000\nm=audio 5002 RTP/AVP 8\na=recvonly\ny=0100012345\nf=v/////a///\n"
	msg, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Medias) != 2 || msg.Connection.IP.String() != "2001:db8::2" || msg.Medias[0].Connection.IP.String() != "192.0.2.1" || msg.Medias[1].Connection.IP != nil || !slices.Equal(msg.Attributes.Values("setup"), []string{"active"}) || !slices.Equal(msg.Medias[0].Attributes.Values("rtpmap"), []string{"96 PS/90000", "98 H264/90000"}) {
		t.Fatal("会话与媒体范围混淆")
	}
	for _, bad := range []string{"a=rtpmap:", "m=video invalid tcp 96", "c=IN IP4 bad", "t=0 0", "invalid"} {
		if _, err = Decode([]byte(raw + bad)); err == nil {
			t.Error(bad)
		}
	}
}
func TestHistoryWire(t *testing.T) {
	video := Media{Description: MediaDescription{Type: "video", Protocol: "tcp", Port: 9, Formats: []string{"96"}}}
	video.AddAttribute("recvonly")
	video.AddAttribute("rtpmap", "96", "PS/90000")
	msg := Message{Origin: Origin{Username: "cam", NetworkType: "IN", AddressType: "IP4", Address: "192.0.2.1"}, Name: "Download", URI: "cam:3", Connection: ConnectionData{"IN", "IP4", net.ParseIP("192.0.2.1")}, Timing: []Timing{{time.Unix(1745234567, 0), time.Unix(1745234599, 0)}}, Medias: []Media{video}, SSRC: "1100012345"}
	want := strings.Join([]string{"v=0", "o=cam 0 0 IN IP4 192.0.2.1", "s=Download", "u=cam:3", "c=IN IP4 192.0.2.1", "t=1745234567 1745234599", "m=video 9 tcp 96", "a=recvonly", "a=rtpmap:96 PS/90000", "y=1100012345", ""}, "\r\n")
	if got := string(msg.Encode()); got != want {
		t.Fatalf("%q", got)
	}
}

func TestIPv6WireWithEmptySSRC(t *testing.T) {
	msg := Message{Origin: Origin{Username: "ch", NetworkType: "IN", AddressType: "IP6", Address: "2001:db8::ab"}, Name: "Playback", Connection: ConnectionData{"IN", "IP6", net.ParseIP("2001:db8::ab")}, Timing: []Timing{{}}}
	want := "v=0\r\no=ch 0 0 IN IP6 2001:db8::ab\r\ns=Playback\r\nc=IN IP6 2001:DB8::AB\r\nt=0 0\r\ny=\r\n"
	if got := string(msg.Encode()); got != want {
		t.Fatalf("%q", got)
	}
}
