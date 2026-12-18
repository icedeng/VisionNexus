package conf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEventRetentionUpgrade(t *testing.T) {
	for _, tc := range []struct {
		extra string
		want  int
	}{{"", 45}, {"[Server.Event]\nRetainDays = 0", 0}, {"[Server.Event]\nRetainDays = 30", 30}} {
		cfg := DefaultConfig()
		path := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(path, []byte("[Server.AI]\nRetainDays = 45\nDisabled = true\n"+tc.extra), 0600); err != nil {
			t.Fatal(err)
		}
		if err := SetupConfig(&cfg, path); err != nil {
			t.Fatal(err)
		}
		if cfg.Server.Event.RetainDays != tc.want {
			t.Fatalf("got %d, want %d", cfg.Server.Event.RetainDays, tc.want)
		}
	}
}
