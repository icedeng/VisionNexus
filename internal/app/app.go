package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/icedeng/VisionNexus/internal/conf"
	"github.com/icedeng/VisionNexus/internal/core/ipc"
	"github.com/icedeng/VisionNexus/internal/data"
	"github.com/ixugo/goddd/domain/version/versionapi"
	"github.com/ixugo/goddd/pkg/logger"
	"github.com/ixugo/goddd/pkg/server"
	"github.com/ixugo/goddd/pkg/system"
)

func Run(bc *conf.Bootstrap) {
	if err := conf.SecureRuntimeSecrets(bc); err != nil {
		panic(fmt.Errorf("secure runtime secrets: %w", err))
	}
	applyRecordingDefaults(&bc.Server.Recording)

	switch bc.Server.Recording.DefaultMode {
	case "ai":
		bc.Server.Recording.DefaultMode = "always"
	case "", "always", "none":
		if bc.Server.Recording.DefaultMode == "" {
			bc.Server.Recording.DefaultMode = "none"
		}
	default:
		slog.Warn("invalid recording default mode, fallback to none", "mode", bc.Server.Recording.DefaultMode)
		bc.Server.Recording.DefaultMode = "none"
	}
	ipc.SetDefaultRecordMode(bc.Server.Recording.DefaultMode)

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(signalCtx)
	defer cancel()

	// 以可执行文件所在目录为工作目录，防止以服务方式运行时，工作目录切换到其它位置
	bin, _ := os.Executable()
	if err := os.Chdir(filepath.Dir(bin)); err != nil {
		slog.Error("change work dir fail", "err", err)
	}

	log, clean := SetupLog(bc)
	defer clean()

	if useLocalMediaServer() {
		mediaServerPath := filepath.Join(system.Getwd(), "MediaServer")
		if _, err := os.Stat(mediaServerPath); err == nil {
			if err := ensureZLMSecret(filepath.Join(bc.ConfigDir, "zlm.ini"), bc.Media.Secret); err != nil {
				panic(fmt.Errorf("initialize zlm secret: %w", err))
			}
		}
	}
	go setupZLM(ctx, bc.ConfigDir, bc.Media.Secret)

	versionapi.DBVersion = data.SchemaVersion
	versionapi.DBRemark = data.SchemaRemark

	handler, cleanUp, err := wireApp(ctx, bc, log)
	if err != nil {
		if errors.Is(err, context.Canceled) && signalCtx.Err() != nil {
			slog.Info("程序构建已取消")
			return
		}
		slog.Error("程序构建失败", "err", err)
		panic(err)
	}
	defer cleanUp()
	if closer, ok := handler.(interface{ Close() error }); ok {
		defer closer.Close()
	}

	httpConfig := bc.Server.HTTP
	timeout := httpConfig.Timeout.Duration()
	svc := server.New(handler, server.Port(strconv.Itoa(httpConfig.Port)), server.ReadTimeout(timeout), server.WriteTimeout(timeout))
	var uploadFailure <-chan error
	if port := bc.Media.GBSnapshotListenPort; port > 0 {
		endpoint, ok := handler.(interface{ SnapshotUploadHandler() http.Handler })
		if !ok || endpoint.SnapshotUploadHandler() == nil {
			panic("抓拍上传路由未初始化")
		}
		listener, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err != nil {
			panic(fmt.Errorf("监听抓拍上传端口: %w", err))
		}
		upload := server.New(endpoint.SnapshotUploadHandler(), server.Listener(listener), server.ReadTimeout(time.Minute), server.WriteTimeout(time.Minute))
		uploadFailure = upload.Notify()
		go upload.Start()
		defer upload.Shutdown()
		slog.Info("抓拍上传服务已启动", "port", port)
	}
	go svc.Start()
	fmt.Println("服务启动成功 port:", httpConfig.Port)
	select {
	case failure := <-uploadFailure:
		slog.Error("抓拍上传服务退出", "err", failure)
	case failure := <-svc.Notify():
		system.ErrPrintf("err: %s\n", failure.Error())
		slog.Error("<-server.Notify()", "err", failure)
	case <-signalCtx.Done():
		slog.Info("shutdown signal received")
	}
	cancel()
	if shutdownErr := svc.Shutdown(); shutdownErr != nil {
		slog.Error("server.Shutdown()", "err", shutdownErr)
	}
}

func applyRecordingDefaults(r *conf.ServerRecording) {
	defaults := conf.DefaultConfig().Server.Recording
	if r.SegmentSeconds <= 0 {
		r.SegmentSeconds = defaults.SegmentSeconds
	}
	if r.StorageDir == "" {
		r.StorageDir = defaults.StorageDir
	}
	if r.RetainDays <= 0 {
		r.RetainDays = defaults.RetainDays
	}
	if r.DiskUsageThreshold <= 0 {
		r.DiskUsageThreshold = defaults.DiskUsageThreshold
	}
}

func SetupLog(bc *conf.Bootstrap) (*slog.Logger, func()) {
	cfg := bc.Log
	files := logger.FileConfig{Dir: filepath.Join(bc.ConfigDir, cfg.Dir), MaxSize: cfg.MaxSize, MaxAge: cfg.MaxDays, RotationTime: cfg.RotationTime.Duration()}
	_ = os.MkdirAll(files.Dir, 0755)
	return logger.SetupSlog(logger.Config{Level: cfg.Level, Debug: bc.Debug, FileConfig: files})
}

func isContainerEnv() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	for _, source := range []struct {
		path    string
		markers []string
	}{
		{"/proc/1/cgroup", []string{"docker", "kubepods", "containerd", "lxc", "podman"}},
		{"/proc/self/mountinfo", []string{"/docker/", "/containerd/", "/kubepods/", "/podman/"}},
	} {
		content, err := os.ReadFile(source.path)
		if err != nil {
			continue
		}
		text := string(content)
		for _, marker := range source.markers {
			if strings.Contains(text, marker) {
				return true
			}
		}
	}
	return false
}
func useLocalMediaServer() bool { return os.Getenv("NVR_STREAM") == "ZLM" || isContainerEnv() }

func setupZLM(ctx context.Context, dir, secret string) {
	if !useLocalMediaServer() {
		slog.Info("未在容器环境中运行，跳过启动 zlm")
		return
	}
	root := system.Getwd()
	binary := filepath.Join(root, "MediaServer")
	if _, err := os.Stat(binary); os.IsNotExist(err) {
		slog.Info("MediaServer 文件不存在", "path", binary)
		return
	}
	ini := filepath.Join(dir, "zlm.ini")
	if err := ensureZLMSecret(ini, secret); err != nil {
		slog.Error("写入 ZLM 媒体密钥失败", "err", err)
		return
	}
	for ctx.Err() == nil {
		slog.Info("MediaServer 启动中...")
		child := exec.CommandContext(ctx, "./MediaServer", "-s", "default.pem", "-c", ini, "-l", "3")
		child.Dir, child.Stdout, child.Stderr = root, os.Stdout, os.Stderr
		child.Env = os.Environ()
		if err := child.Run(); err != nil {
			slog.Error("zlm 运行失败", "err", err)
		} else {
			slog.Info("MediaServer 退出，将重新启动")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func ensureZLMSecret(path, secret string) error {
	if strings.TrimSpace(secret) == "" {
		return fmt.Errorf("media secret is empty")
	}
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text := string(content)
	secretLine := "secret=" + secret
	sectionPattern := regexp.MustCompile(`^\s*\[([^]]+)]\s*$`)
	prefixedSecretPattern := regexp.MustCompile(`(?i)^\s*api\.secret\s*=`)
	secretPattern := regexp.MustCompile(`(?i)^\s*secret\s*=`)
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	apiSection := -1
	inAPI := false
	updated := false
	for i, line := range lines {
		if prefixedSecretPattern.MatchString(line) {
			lines[i] = "api.secret=" + secret
			updated = true
			break
		}
		if match := sectionPattern.FindStringSubmatch(line); len(match) == 2 {
			inAPI = strings.EqualFold(strings.TrimSpace(match[1]), "api")
			if inAPI {
				apiSection = i
			}
			continue
		}
		if inAPI && secretPattern.MatchString(line) {
			lines[i] = secretLine
			updated = true
			break
		}
	}
	if !updated && apiSection >= 0 {
		lines = append(lines[:apiSection+1], append([]string{secretLine}, lines[apiSection+1:]...)...)
		updated = true
	}
	if !updated {
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, "[api]", secretLine, "")
	}
	text = strings.Join(lines, "\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}
