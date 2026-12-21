package onvifadapter

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// 显式传入预期设备时分别验证组播与定点补充路径，未指定时不访问网络。
func TestDiscoveryAcceptance(t *testing.T) {
	addr := os.Getenv("VN_ONVIF_DISCOVERY_TARGET")
	if addr == "" {
		t.Skip("未指定发现目标")
	}
	a := Adapter{client: &http.Client{Timeout: 3 * time.Second}}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	for _, item := range a.DiscoverList(ctx, nil) {
		if item.Addr == addr {
			t.Log("组播发现成功")
			return
		}
	}
	for _, item := range a.DiscoverList(ctx, []string{addr}) {
		if item.Addr == addr {
			t.Log("组播未发现，定点补充成功")
			return
		}
	}
	t.Fatal("未发现指定设备")
}
