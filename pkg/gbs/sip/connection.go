package sip

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"
)

// Packet 保存单次收包的读游标、报文边界和回送路径。
type Packet struct {
	reader     *bufio.Reader
	raddr      net.Addr
	bodylength int
	conn       Connection
}

func newPacket(data []byte, remote net.Addr, conn Connection) Packet {
	slog.Debug("receive new packet,from:", "raddr", addrString(remote), "data", string(data))
	logTraffic("in", conn.Network(), remote, conn.LocalAddr(), data)
	packet := Packet{conn: conn, raddr: remote, bodylength: getBodyLength(data)}
	packet.reader = bufio.NewReader(bytes.NewReader(data))
	return packet
}

func (p *Packet) nextLine() (string, error) {
	line, err := p.reader.ReadString('\n')
	if err != nil {
		return "", err
	}
	if body, ok := strings.CutSuffix(line, "\r\n"); ok {
		line = body
	}
	return strings.TrimSuffix(line, "\n"), nil
}

func (p *Packet) getBody() ([]byte, error) {
	size := p.bodylength
	switch {
	case size <= 0:
		return []byte{}, nil
	case size > maxSIPBodyBytes:
		return nil, fmt.Errorf("SIP body exceeds %d bytes", maxSIPBodyBytes)
	}
	data := make([]byte, size)
	n, err := io.ReadFull(p.reader, data)
	if err != nil {
		return data[:n], fmt.Errorf("read SIP body: got %d of %d bytes: %w", n, size, err)
	}
	return data, nil
}

// Connection 同时支持传输层的流接口与携带地址的报文接口。
type Connection interface {
	net.Conn
	Network() string
	ReadFrom([]byte) (int, net.Addr, error)
	WriteTo([]byte, net.Addr) (int, error)
}

type signalingTransportConnection interface {
	SignalingTransport() string
}

// 地址、截止时间和读取直接交给底层套接字。所有流式写入须通过写锁。
type connection struct {
	net.Conn
	writeGate chan struct{}
	logKey    string
	packet    bool
	transport string
}

func newConnectionWriteGate() chan struct{} {
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	return gate
}

func NewUDPConnection(socket net.Conn) Connection {
	return &connection{Conn: socket, packet: true, transport: "UDP", logKey: "udp ", writeGate: newConnectionWriteGate()}
}
func NewTCPConnection(socket net.Conn) Connection {
	return &connection{Conn: socket, transport: "TCP", logKey: "tcp ", writeGate: newConnectionWriteGate()}
}

// NewTLSConnection 包装 SIP/TLS 流连接，同时保留底层 Network() 的 TCP 套接字语义。
func NewTLSConnection(baseConn net.Conn) Connection {
	conn := NewTCPConnection(baseConn).(*connection)
	conn.logKey = "tls "
	conn.transport = "TLS"
	return conn
}

// SignalingTransport 返回连接实际承载的 SIP 传输类型。
func SignalingTransport(conn Connection) string {
	if conn == nil {
		return ""
	}
	if value, ok := conn.(signalingTransportConnection); ok {
		return strings.ToUpper(strings.TrimSpace(value.SignalingTransport()))
	}
	network := strings.ToLower(strings.TrimSpace(conn.Network()))
	switch {
	case strings.HasPrefix(network, "tls"):
		return "TLS"
	case strings.HasPrefix(network, "tcp"):
		return "TCP"
	case strings.HasPrefix(network, "udp"):
		return "UDP"
	default:
		return strings.ToUpper(network)
	}
}

func (conn *connection) SignalingTransport() string { return conn.transport }

func (conn *connection) ReadFrom(dst []byte) (int, net.Addr, error) {
	socket, ok := conn.Conn.(net.PacketConn)
	if !conn.packet || !ok {
		return 0, nil, fmt.Errorf("%sconnection does not support packet reads", conn.logKey)
	}
	return socket.ReadFrom(dst)
}

func (conn *connection) Write(data []byte) (int, error) {
	if !conn.packet {
		if err := conn.lockWrite(context.Background()); err != nil {
			return 0, err
		}
		defer conn.unlockWrite()
	}
	return conn.Conn.Write(data)
}

func (conn *connection) WriteTo(data []byte, remote net.Addr) (int, error) {
	if !conn.packet {
		return conn.Write(data)
	}
	return conn.writeToLocked(data, remote)
}

func (conn *connection) lockWrite(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-conn.writeGate:
		return nil
	}
}

func (conn *connection) unlockWrite() {
	conn.writeGate <- struct{}{}
}

func (conn *connection) writeToLocked(data []byte, remote net.Addr) (int, error) {
	if !conn.packet {
		return conn.Conn.Write(data)
	}
	socket, ok := conn.Conn.(net.PacketConn)
	if !ok {
		return 0, fmt.Errorf("%sconnection does not support packet writes", conn.logKey)
	}
	return socket.WriteTo(data, remote)
}

func (conn *connection) writeToContext(ctx context.Context, buf []byte, raddr net.Addr) (num int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if conn.packet {
		return conn.writeToLocked(buf, raddr)
	}
	if err := conn.lockWrite(ctx); err != nil {
		return 0, err
	}
	defer conn.unlockWrite()

	deadline := time.Time{}
	if value, ok := ctx.Deadline(); ok {
		deadline = value
	}
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	interruptDone := make(chan struct{})
	stopInterrupt := context.AfterFunc(ctx, func() {
		_ = conn.SetWriteDeadline(time.Now())
		close(interruptDone)
	})
	num, writeErr := conn.writeToLocked(buf, raddr)
	if !stopInterrupt() {
		<-interruptDone
	}
	clearErr := conn.SetWriteDeadline(time.Time{})
	// 对端可能在完整接收请求并回送最终响应后立即关闭连接。此时写入已经成功，
	// 清理已关闭连接的 deadline 失败不应把已送达请求改判为发送失败。
	if writeErr == nil && (errors.Is(clearErr, net.ErrClosed) || errors.Is(clearErr, io.ErrClosedPipe)) {
		clearErr = nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return num, errors.Join(ctxErr, writeErr, clearErr)
	}
	var timeoutErr net.Error
	if !deadline.IsZero() && !time.Now().Before(deadline) && errors.As(writeErr, &timeoutErr) && timeoutErr.Timeout() {
		return num, errors.Join(context.DeadlineExceeded, writeErr, clearErr)
	}
	return num, errors.Join(writeErr, clearErr)
}

func (conn *connection) Close() error {
	local, remote := conn.LocalAddr(), conn.RemoteAddr()
	if err := conn.Conn.Close(); err != nil {
		return NewError(err, conn.logKey, "close", addrString(local), addrString(remote))
	}
	return nil
}

func (conn *connection) Network() string {
	addr := conn.LocalAddr()
	if addr == nil {
		return ""
	}
	return addr.Network()
}
