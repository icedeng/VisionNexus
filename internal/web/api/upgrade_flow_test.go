//go:build unix

package api

import (
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
)

func TestZLMFlowAgentCapability(t *testing.T) {
	t.Setenv("VISIONNEXUS_DEPLOYMENT", "production")
	t.Setenv("VISIONNEXUS_SCHEMA_GUARD", "0.0.41")
	socket := filepath.Join(t.TempDir(), "s")
	t.Setenv("VISIONNEXUS_UPGRADER_SOCKET", socket)
	if !preserveZLMFlow() {
		t.Fatal("未连接代理时不应修改流量配置")
	}
	for _, supported := range []bool{false, true} {
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"agent_version":"v2.0.0","managed_zlm_flow":%t}`, supported)
		})}
		go srv.Serve(listener)
		preserve := preserveZLMFlow()
		srv.Close()
		if preserve == supported {
			t.Fatalf("代理能力判断错误 %v", supported)
		}
	}
}
