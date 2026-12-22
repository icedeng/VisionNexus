package transport

import (
	"bufio"
	"context"
	"encoding/hex"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/gorm"
)

// 只在回环地址创建模拟终端。默认快速覆盖重连，显式设置时长后持续发送并周期断开。
func TestTerminalTrackRecovery(t *testing.T) {
	duration := time.Duration(0)
	if v := os.Getenv("VN_TEST_TRACK_DURATION"); v != "" {
		var err error
		duration, err = time.ParseDuration(v)
		if err != nil || duration <= 0 {
			t.Fatal("无效的模拟时长")
		}
	}
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	s, err := New(db, conf.Transport{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const sim = "013000000073"
	auth := []byte("test-only")
	if err := db.Create(&Terminal{SIM: sim, Serial: "car01", Digest: digest(auth)}).Error; err != nil {
		t.Fatal(err)
	}
	var count atomic.Int64
	// 首次投递模拟事件库短时不可用，之后必须从持久队列补回。
	var interrupted atomic.Bool
	s.StartHistory(func(ctx context.Context, p Position) error {
		if interrupted.CompareAndSwap(false, true) {
			return ErrDB
		}
		count.Add(1)
		return nil
	})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.wg.Go(func() { s.serve(l, false) })
	defer l.Close()
	started := time.Now()
	base := started.Add(-time.Hour).Truncate(time.Second)
	var client net.Conn
	defer func() {
		if client != nil {
			client.Close()
		}
	}()
	var r *bufio.Reader
	var seq uint16
	send := func(kind uint16, body []byte) {
		t.Helper()
		seq++
		client.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := client.Write(message{kind, seq, sim, body}.encode()); err != nil {
			t.Fatal(err)
		}
		m, err := readMessage(r)
		if err != nil || m.kind != 0x8001 || len(m.body) != 5 || m.body[4] != 0 || be.Uint16(m.body) != seq || be.Uint16(m.body[2:]) != kind {
			t.Fatalf("响应错误 %04x %v", kind, err)
		}
	}
	n, connections := 0, 0
	for n < 12 || time.Since(started) < duration {
		if n%10 == 0 {
			if client != nil {
				client.Close()
			}
			client, err = net.DialTimeout("tcp4", l.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			connections++
			r = bufio.NewReader(client)
			send(0x102, auth)
		}
		send(2, nil)
		pos := make([]byte, 28)
		pos[7] = 3
		if n%5 < 3 {
			pos[3] = 1
		}
		be.PutUint32(pos[8:], uint32(30000000+n))
		be.PutUint32(pos[12:], 104000000)
		stamp, _ := hex.DecodeString(base.Add(time.Duration(n) * time.Second).In(time.FixedZone("CST", 8*3600)).Format("060102150405"))
		copy(pos[22:], stamp)
		send(0x200, pos)
		send(0x200, pos)
		n++
		if duration > 0 {
			time.Sleep(250 * time.Millisecond)
		}
	}
	for until := time.Now().Add(3 * time.Second); count.Load() < int64((n+4)/5) && time.Now().Before(until); {
		time.Sleep(10 * time.Millisecond)
	}
	rows, truncated, err := s.Track(t.Context(), sim, base.Unix(), base.Unix()+int64(n))
	if err != nil || len(rows) != min(n, 5000) || truncated != (n > 5000) || count.Load() != int64((n+4)/5) || rows[0].Latitude != 30 {
		t.Fatalf("轨迹 %d/%d，报警 %d，%v", len(rows), n, count.Load(), err)
	}
	if _, _, err := s.Track(t.Context(), sim, 1, 8*86400); err == nil {
		t.Fatal("接受过长轨迹查询")
	}
	t.Logf("持续 %s，连接 %d 次，位置上报 %d 次，去重后 %d 点，报警 %d 次", time.Since(started), connections, n*2, n, count.Load())
}
