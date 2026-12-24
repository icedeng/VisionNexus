package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"image/jpeg"
	"net"
	"os/exec"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/gorm"
)

const testMediaSIM = "013000000012"

// 信令使用内存管道，TCP/UDP 媒体全部走回环。仅在测试进程内创建终端档案。
func mediaFixture(t *testing.T) (*Service, *session, *bufio.Reader, string) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	svc, err := New(db, conf.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	if err := svc.Save(t.Context(), testMediaSIM, "测试终端", "JT001", 1, true, "admin"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		svc.listeners = append(svc.listeners, l)
	}
	listener := svc.listeners[1]
	svc.cfg.MediaIP = "127.0.0.1"
	svc.cfg.MediaPort = listener.Addr().(*net.TCPAddr).Port
	svc.wg.Go(func() { svc.serve(listener, true) })
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	client.SetDeadline(time.Now().Add(10 * time.Second))
	v := &session{sim: testMediaSIM, ip: svc.cfg.MediaIP, conn: server}
	svc.sessions[testMediaSIM] = v
	return svc, v, bufio.NewReader(client), listener.Addr().String()
}
func TestTerminalCatalog(t *testing.T) {
	svc, v, reader, _ := mediaFixture(t)
	q := MediaRange{Channel: 1, Start: 1797858000, End: 1797858600}
	result := make(chan catalogResult, 1)
	go func() { rows, err := svc.Catalog(t.Context(), v.sim, q); result <- catalogResult{rows, err} }()
	req, err := readMessage(reader)
	if err != nil || req.kind != 0x9205 || len(req.body) != 24 || req.body[21] != 3 {
		t.Fatal(req, err)
	}
	body := be.AppendUint16(nil, req.seq)
	body = be.AppendUint32(body, 1)
	body = append(body, req.body[:13]...)
	body = append(body, make([]byte, 8)...)
	body = append(body, 2, 1, 1)
	body = be.AppendUint32(body, 12345)
	if svc.acceptCatalog(v, body) != 0 {
		t.Fatal("目录被拒绝")
	}
	out := <-result
	if out.err != nil || len(out.rows) != 1 || out.rows[0].MediaRange != q || out.rows[0].Size != 12345 {
		t.Fatal(out)
	}
	if _, err := (&catalogRequest{MediaRange: q}).parse(body[:len(body)-1]); err == nil {
		t.Fatal("接受了残缺目录")
	}
	part := message{kind: 0x1205, seq: 9, sim: v.sim, body: body[10:]}
	if ok, err := v.mergeCatalog(&part, 2, 2); ok || err != nil {
		t.Fatal(ok, err)
	}
	part.body = body[:10]
	if ok, err := v.mergeCatalog(&part, 2, 1); !ok || err != nil || !bytes.Equal(part.body, body) {
		t.Fatal(ok, err)
	}
}
func testPacket(pt, kind byte, n uint16, payload []byte) []byte {
	sim, _ := hex.DecodeString(testMediaSIM)
	data := be.AppendUint16(append([]byte("01cd\x81"), pt), n)
	data = append(data, sim...)
	data = append(data, 1, kind)
	data = append(data, make([]byte, 8)...)
	if kind>>4 != 3 {
		data = append(data, 0, 0, 0, 0)
	}
	return append(be.AppendUint16(data, uint16(len(payload))), payload...)
}
func TestTerminalMediaLoopback(t *testing.T) {
	for _, mode := range []string{"talk", "udp", "replay", "udpVideo"} {
		t.Run(mode, func(t *testing.T) {
			svc, v, reader, addr := mediaFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			in := MediaOptions{MediaRange: MediaRange{Channel: 1}, Audio: true, UDP: mode == "udp" || mode == "udpVideo"}
			var mic chan []byte
			var video []byte
			if mode == "talk" {
				mic = make(chan []byte, 1)
				mic <- make([]byte, 320)
			}
			if mode == "replay" || mode == "udpVideo" {
				if _, err := exec.LookPath("ffmpeg"); err != nil {
					t.Skip("需要 FFmpeg")
				}
				var err error
				video, err = exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=s=96x64:r=10", "-t", "3", "-c:v", "libx264", "-tune", "zerolatency", "-f", "h264", "pipe:1").Output()
				if err != nil {
					t.Fatal(err)
				}
				if mode == "replay" {
					in.Start = 1797858000
					in.End = in.Start + 3
				}
			}
			received := make(chan frame, 1)
			done := make(chan error, 1)
			go func() {
				done <- svc.PlayMedia(ctx, v.sim, in, mic, func(kind byte, data []byte) error {
					select {
					case received <- frame{kind, data}:
					default:
					}
					return nil
				})
			}()
			req, err := readMessage(reader)
			if err != nil {
				t.Fatal(err)
			}
			addressBytes := req.body[1+len(svc.cfg.MediaIP):]
			proto := "tcp4"
			if in.UDP {
				proto = "udp4"
				if be.Uint16(addressBytes) != 0 || int(be.Uint16(addressBytes[2:])) != svc.cfg.MediaPort {
					t.Fatal(addressBytes)
				}
			}
			if mode == "talk" && (req.kind != 0x9101 || addressBytes[5] != 2) {
				t.Fatal(req)
			}
			if mode == "replay" && (req.kind != 0x9201 || len(addressBytes) != 22) {
				t.Fatal(req)
			}
			c, err := net.DialTimeout(proto, addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(6 * time.Second))
			if video != nil {
				for n := uint16(0); len(video) > 0; n++ {
					end := min(len(video), 1024)
					if _, err = c.Write(testPacket(98, 0, n, video[:end])); err != nil {
						t.Fatal(err)
					}
					video = video[end:]
				}
			} else if _, err = c.Write(testPacket(6, 0x30, 1, bytes.Repeat([]byte{0xd5}, 160))); err != nil {
				t.Fatal(err)
			}
			select {
			case f := <-received:
				if mode == "replay" || mode == "udpVideo" {
					img, err := jpeg.Decode(bytes.NewReader(f.data))
					if f.kind != 1 || err != nil || img.Bounds().Dx() != 96 {
						t.Fatal(err)
					}
				} else if f.kind != 2 || len(f.data) != 320 {
					t.Fatal(f.kind, len(f.data))
				}
			case <-ctx.Done():
				t.Fatal("未收到媒体")
			}
			if mode == "talk" {
				pkt, err := readPacket(c)
				if err != nil || pkt.kind != 3 || pkt.pt != 6 || len(pkt.payload) != 160 || pkt.sim != v.sim {
					t.Fatal(pkt, err)
				}
			}
			live := svc.LiveStreams()
			if mode == "talk" || mode == "replay" {
				if len(live) != 0 {
					t.Fatal("对讲和回放不属于实时推流", live)
				}
				cancel()
			} else if len(live) != 1 || live[0].SIM != v.sim || live[0].Channel != 1 || live[0].Transport != "UDP" ||
				svc.StopLiveStream("stale") || !svc.StopLiveStream(live[0].SessionID) || len(svc.LiveStreams()) != 0 {
				t.Fatal("部标实时推流识别或停流失败", live)
			}
			stop, err := readMessage(reader)
			if err != nil || stop.kind != req.kind+1 || (mode == "talk" && stop.body[1] != 4) {
				t.Fatal(stop, err)
			}
			<-done
			svc.mu.Lock()
			defer svc.mu.Unlock()
			if len(svc.previews) > 0 || svc.udp != nil {
				t.Fatal("点播结束后未释放媒体资源")
			}
		})
	}
}
