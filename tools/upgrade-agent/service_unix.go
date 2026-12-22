//go:build unix

package main

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func runApplication(string) error { return errors.New("原生应用请使用 systemd 或 launchd") }
func runService(fn func(context.Context) error) error {
	syscall.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return fn(ctx)
}
func listenAgent(state string) (net.Listener, error) {
	socket := filepath.Join(state, "socket", "agent.sock")
	if st, err := os.Lstat(socket); err == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("套接字路径被非套接字占用")
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
