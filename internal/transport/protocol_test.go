package transport

import (
	"bufio"
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/icedeng/VisionNexus/internal/conf"
	"gorm.io/gorm"
)

func TestTerminalLifecycle(t *testing.T) {
	for _, sim := range []string{"013000000012", "00000000013000000012"} {
		t.Run(sim, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"))
			if err != nil {
				t.Fatal(err)
			}
			pool, _ := db.DB()
			pool.SetMaxOpenConns(1)
			defer pool.Close()
			s, err := New(db, conf.Transport{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx := t.Context()
			if err = s.Save(ctx, sim, "车辆", "JT001", 2, true, "admin"); err != nil {
				t.Fatal(err)
			}
			link := func() func(uint16, []byte) message {
				client, server := net.Pipe()
				t.Cleanup(func() { client.Close() })
				client.SetDeadline(time.Now().Add(3 * time.Second))
				go func() { defer server.Close(); s.signal(server) }()
				r := bufio.NewReader(client)
				return func(kind uint16, body []byte) message {
					t.Helper()
					_, err := client.Write(message{kind, 0x7e7d, sim, body}.encode())
					if err != nil {
						t.Fatal(err)
					}
					resp, err := readMessage(r)
					if err != nil || resp.sim != sim || be.Uint16(resp.body) != 0x7e7d {
						t.Fatalf("响应无效 %v", err)
					}
					return resp
				}
			}
			if link()(2, nil).body[4] == 0 {
				t.Fatal("未鉴权心跳被接受")
			}
			events, count, err := s.AccessHistory(ctx, sim, "failed", 1, 1)
			if err != nil || count != 1 || len(events) != 1 || events[0].Stage != "session" || events[0].Reason != "未鉴权即发送心跳" {
				t.Fatal("缺少未鉴权心跳的拒绝记录", err)
			}
			start, size := 29, 37
			if len(sim) == 20 {
				start, size = 45, 76
			}
			reg := make([]byte, size)
			copy(reg[start:], "JT002")
			if link()(0x100, reg).body[2] == 0 {
				t.Fatal("错误终端 ID 注册成功")
			}
			copy(reg[start:], "JT001")
			if ack := link()(0x100, reg); len(ack.body) != 3 || ack.body[2] == 0 {
				t.Fatal("未审批就发码")
			}
			pending, err := s.List(ctx)
			if err != nil || len(pending) != 1 || pending[0].Registration == nil || pending[0].Registered {
				t.Fatal("未进入待审批状态", err)
			}
			if err := s.Review(ctx, sim, pending[0].Registration.RequestID, "approve", "admin"); err != nil {
				t.Fatal(err)
			}
			send := link()
			ack := send(0x100, reg)
			if ack.kind != 0x8100 || ack.body[2] != 0 {
				t.Fatal("注册失败")
			}
			auth := ack.body[3:]
			if len(sim) == 20 {
				auth = append(append([]byte{byte(len(auth))}, auth...), make([]byte, 35)...)
			}
			if link()(0x102, []byte("bad")).body[4] == 0 {
				t.Fatal("错误凭据可用")
			}
			if send(0x102, auth).body[4] != 0 || send(2, nil).body[4] != 0 {
				t.Fatal("鉴权或心跳失败")
			}
			if s.Remove(ctx, sim, false, "admin") == nil {
				t.Fatal("不应删除在线终端")
			}
			pos := make([]byte, 28)
			pos[7] = 15
			be.PutUint32(pos[8:], 29500000)
			be.PutUint32(pos[12:], 106500000)
			copy(pos[22:], []byte{0x26, 0x12, 0x21, 0x18, 0, 0})
			if send(0x200, pos).body[4] != 0 {
				t.Fatal("位置上报失败")
			}
			if send(0x200, pos[:27]).body[4] != 2 {
				t.Fatal("接收残缺位置")
			}
			rows, err := s.List(ctx)
			if err != nil || len(rows) != 1 || !rows[0].Online || !rows[0].ACC || rows[0].Latitude != -29.5 || rows[0].Longitude != -106.5 {
				t.Fatal("位置或在线状态错误", err)
			}
			reconnected := link()
			if reconnected(0x102, auth).body[4] != 0 || reconnected(2, nil).body[4] != 0 {
				t.Fatal("重连失败")
			}
			if reconnected(3, nil).body[4] != 0 || link()(0x102, auth).body[4] == 0 {
				t.Fatal("注销后旧凭据仍然可用")
			}
			if err := s.Save(ctx, sim, "换车", "JT002", 0, false, "admin"); err != nil {
				t.Fatal(err)
			}
			rows, err = s.List(ctx)
			if err != nil || rows[0].Positioned || rows[0].PositionAt != 0 || rows[0].LastSeen != 0 || rows[0].Channels != 0 || rows[0].Latitude != 0 {
				t.Fatal("新终端保留了上一台的状态")
			}
			if err := s.Remove(ctx, sim, false, "admin"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestInvalidPackets(t *testing.T) {
	b := message{2, 1, "013000000012", nil}.encode()
	b[3] ^= 1
	for _, p := range [][]byte{b, {0x7e, 0x7d, 3, 0x7e}, {0x7e, 1, 0x7e}} {
		if _, e := readMessage(bufio.NewReader(bytes.NewReader(p))); e == nil {
			t.Fatal("错误帧被接受")
		}
	}
	if _, e := readPacket(bytes.NewReader(make([]byte, 32))); e == nil {
		t.Fatal("错误媒体头被接受")
	}
}
