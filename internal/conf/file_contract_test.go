package conf

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigReplacement(t *testing.T) {
	file := filepath.Join(t.TempDir(), "server.toml")
	settings := DefaultConfig()
	if err := WriteConfig(settings, file); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteConfig(make(chan int), file); err == nil {
		t.Fatal("编码错误未返回")
	}
	current, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(original, current) {
		t.Fatal("替换失败后原配置变化")
	}
	var restored Bootstrap
	if err := SetupConfig(&restored, file); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 || restored.Server.HTTP.Timeout.Duration() != time.Minute || restored.Data.Database != settings.Data.Database || restored.Log != settings.Log || restored.Server.Recording != settings.Server.Recording {
		t.Fatal("配置往返不一致")
	}
}
