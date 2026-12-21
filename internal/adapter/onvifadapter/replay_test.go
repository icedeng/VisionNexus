package onvifadapter

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"os/exec"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/conn"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/pion/rtp"
)

// 使用本地合成画面检查 PLAY 的 UTC 时段和 MP4 输出，不依赖实际录像或摄像头。
func TestReplayUTCAndMP4(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("未安装 FFmpeg")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sample, err := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "color=size=160x90:rate=5", "-frames:v", "5", "-c:v", "libx264", "-tune", "zerolatency", "-f", "h264", "pipe:1").Output()
	if err != nil {
		t.Skip("FFmpeg 无 libx264 测试源")
	}
	var nals h264.AnnexB
	if err = nals.Unmarshal(sample); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	uri := "rtsp://" + l.Addr().String() + "/card"
	played := make(chan base.Header, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sock, err := l.Accept()
		if err != nil {
			return
		}
		defer sock.Close()
		sock.SetDeadline(time.Now().Add(8 * time.Second))
		c := conn.NewConn(bufio.NewReader(sock), sock)
		for {
			req, err := c.ReadRequest()
			if err != nil {
				return
			}
			r := &base.Response{StatusCode: 200, Header: base.Header{"CSeq": req.Header["CSeq"]}}
			switch req.Method {
			case base.Options:
				r.Header["Public"] = base.HeaderValue{"OPTIONS, DESCRIBE, SETUP, PLAY, TEARDOWN"}
			case base.Describe:
				r.Header["Content-Type"] = base.HeaderValue{"application/sdp"}
				r.Body = []byte("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=Archive\r\nt=0 0\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1\r\na=control:trackID=1\r\n")
			case base.Setup:
				r.Header["Transport"] = base.HeaderValue{"RTP/AVP/TCP;unicast;interleaved=0-1"}
				r.Header["Session"] = base.HeaderValue{"101"}
			case base.Play:
				played <- req.Header
				r.Header["Session"] = base.HeaderValue{"101"}
			case base.Teardown:
				_ = c.WriteResponse(r)
				return
			}
			if c.WriteResponse(r) != nil {
				return
			}
			if req.Method != base.Play {
				continue
			}
			time.Sleep(50 * time.Millisecond)
			var ts uint32
			for i, n := range nals {
				typ := n[0] & 31
				marker := typ == 1 || typ == 5
				packet := rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(123 + i), Timestamp: ts, SSRC: 1234, PayloadType: 96, Marker: marker}, Payload: n}
				payload, _ := packet.Marshal()
				if c.WriteInterleavedFrame(&base.InterleavedFrame{Channel: 0, Payload: payload}, make([]byte, len(payload)+4)) != nil {
					return
				}
				if marker {
					ts += 18000
					time.Sleep(200 * time.Millisecond)
				}
			}
		}
	}()
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var out bytes.Buffer
	err = replayVideo(ctx, uri, start, start.Add(time.Second), &out)
	l.Close()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	select {
	case hdr := <-played:
		if len(hdr["Range"]) != 1 || hdr["Range"][0] != "clock=20260102T030405Z-20260102T030406Z" || len(hdr["Require"]) != 1 || hdr["Require"][0] != "onvif-replay" {
			t.Fatal(hdr)
		}
	default:
		t.Fatal("未请求录像")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-i", "pipe:0", "-frames:v", "1", "-f", "rawvideo", "pipe:1")
	cmd.Stdin = &out
	image, err := cmd.Output()
	if err != nil || len(image) == 0 {
		t.Fatal("MP4 不能解码", err)
	}
}
