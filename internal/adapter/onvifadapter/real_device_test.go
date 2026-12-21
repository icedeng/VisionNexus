package onvifadapter

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// 仅显式指定测试设备时联网，不在 CI 访问局域网。
func TestONVIFDeviceAcceptance(t *testing.T) {
	addr := os.Getenv("VN_ONVIF_TEST_ADDRESS")
	if addr == "" {
		t.Skip("未提供验收设备")
	}
	b, err := os.ReadFile(os.Getenv("VN_ONVIF_TEST_CREDENTIALS"))
	if err != nil {
		t.Fatal(err)
	}
	pair := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(pair) != 2 {
		t.Fatal("需要两行凭据")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client, err := openCamera(ctx, deviceConfig{addr, pair[0], pair[1]}, &http.Client{Timeout: 4 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	c := client.(*soapCamera)
	c.discoverOptionalServices(ctx)
	rows, err := c.profiles(ctx)
	if err != nil || len(rows) == 0 {
		t.Fatal("读取目录失败", err)
	}
	for _, r := range rows {
		_, err = c.stream(ctx, r.Token)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(r.Role, r.Width, r.Height, r.Codec)
	}
	if os.Getenv("VN_ONVIF_TEST_SILENCE") == "1" {
		t.Run("silent", func(t *testing.T) {
			if err := c.talk(ctx, rows[0].Token, bytes.NewReader(make([]byte, 320*50))); err != nil {
				t.Fatal(err)
			}
		})
	}
	if c.endpoints["tev"] != "" {
		p, err := c.subscribe(ctx, "test")
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		for i := 0; i < 2; i++ {
			events, err := p.Pull(ctx, 16)
			if err != nil {
				t.Fatal(err)
			}
			t.Log("pull", len(events))
			for _, event := range events {
				t.Log(event.Topic, event.Operation)
			}
		}
	}
}
