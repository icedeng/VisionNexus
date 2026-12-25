// 独立宿主机升级服务。探测和登记只接受本机命令行参数。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func main() {
	root := flag.String("root", "/srv/visionnexus", "部署根目录")
	discover := flag.Bool("discover", false, "只读探测并输出候选部署清单")
	register := flag.String("register", "", "确认部署与演练完毕，登记探测结果的 SHA-256")
	initChannel := flag.String("init-channel", "", "生产新装时初始化官方更新源，stable 或 beta")
	resolve := flag.String("resolve", "", "核实服务、数据库和媒体正常后解除安装禁用，填写恢复依据")
	actor := flag.String("actor", "", "解除人")
	application := flag.Bool("app-service", false, "Windows SCM 原生应用服务包装")
	var d upgrader.Deployment
	flag.StringVar(&d.Mode, "mode", "", "quick、standalone、production 或 native")
	flag.StringVar(&d.Project, "project", "", "实际 Compose 项目名")
	flag.StringVar(&d.Service, "service", "visionnexus", "应用服务名")
	flag.StringVar(&d.Postgres, "postgres", "postgres", "数据库服务名")
	flag.BoolVar(&d.HostPostgres, "host-postgres", false, "独立三服务使用宿主机 PostgreSQL")
	flag.StringVar(&d.Media, "media", "zlm", "媒体服务名")
	flag.StringVar(&d.HealthURL, "health", "http://127.0.0.1:15123/health", "应用本地健康地址")
	flag.Parse()
	if !filepath.IsAbs(*root) {
		log.Fatal("必须指定绝对部署目录")
	}
	*root = filepath.Clean(*root)
	if *application {
		if err := runApplication(*root); err != nil {
			log.Fatal(err)
		}
		return
	}
	if d.Mode == "" {
		b, _ := os.ReadFile(filepath.Join(*root, ".mode"))
		d.Mode = strings.TrimSpace(string(b))
	}
	if d.Project == "" {
		d.Project = "visionnexus-" + d.Mode
		if d.Mode == "production" {
			d.Project = "visionnexus-v1"
		}
	}
	if d.Mode == "native" {
		d.Project = ""
		if runtime.GOOS == "windows" {
			d.Service = "VisionNexus"
		}
	}
	if d.Mode == "native" || d.Mode == "quick" {
		d.Postgres = ""
		d.Media = ""
	}
	state := filepath.Join(*root, "upgrader")
	if *initChannel != "" {
		if d.Mode != "production" || *discover || *register != "" || *resolve != "" {
			log.Fatal("初始化更新源仅适用于独立的生产新装步骤")
		}
		if err := initChannelPolicy(*root, *initChannel); err != nil {
			log.Fatal(err)
		}
		return
	}
	lock := filepath.Join(state, "release.lock")
	if *root == "/srv/visionnexus" {
		lock = "/run/lock/visionnexus-v1-release.lock"
	}
	agent := &upgrader.Agent{Root: *root, StateDir: state, LockPath: lock, HealthURL: d.HealthURL}
	if *discover || *register != "" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if *discover {
			found, id, err := agent.Discover(ctx, d)
			if err != nil {
				log.Fatal(err)
			}
			b, err := json.MarshalIndent(found, "", "  ")
			if err != nil {
				log.Fatal(err)
			}
			fmt.Printf("%s\n待确认摘要 %s\n", b, id)
			return
		}
		if err := agent.Register(ctx, d, *register); err != nil {
			log.Fatal(err)
		}
		fmt.Println("部署已登记，重启升级代理后生效")
		return
	}
	serve := func(ctx context.Context) error {
		key, err := upgrader.ReadPublicKey(filepath.Join(state, "release-public.pem"))
		if err != nil {
			return err
		}
		agent.PublicKey = key
		instance, err := upgrader.ExclusiveLock(filepath.Join(state, "agent.lock"))
		if err != nil {
			return errors.New("升级服务已运行或无法取得实例锁")
		}
		defer instance.Close()
		if err := agent.Init(); err != nil {
			return err
		}
		if *resolve != "" {
			return agent.Resolve(*actor, *resolve)
		}
		listener, err := listenAgent(state)
		if err != nil {
			return err
		}
		defer listener.Close()
		server := &http.Server{Handler: agent, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 20 * time.Minute, WriteTimeout: 20 * time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
		go agent.Schedule(ctx)
		go agent.ComponentWorker(ctx)
		go func() {
			<-ctx.Done()
			wait, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			_ = server.Shutdown(wait)
		}()
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
	if err := runService(serve); err != nil {
		log.Fatal(err)
	}
}

// 复用管理端的策略校验与审计，只允许为全新配置目录建立首份策略。
func initChannelPolicy(root, channel string) error {
	p := upgrader.DefaultPolicy()
	p.Storage = &upgrader.StoragePolicy{BackupKeep: 3, PackageKeep: 3, ImageKeep: 2, HistoryKeep: 100}
	p.BackupKeep = p.Storage.BackupKeep
	p.Source, p.Channel = "official", channel
	if err := p.Validate(); err != nil {
		return err
	}
	if err := os.Setenv("VISIONNEXUS_UPDATE_KEY", filepath.Join(root, "upgrader", "release-public.pem")); err != nil {
		return err
	}
	config := filepath.Join(root, "data", "configs")
	if err := os.Mkdir(filepath.Join(config, "upgrade-center"), 0700); err != nil {
		return fmt.Errorf("无法独占创建升级配置目录，已有站点禁止覆盖，%w", err)
	}
	center := upgrader.NewCenter(config, "", nil)
	return center.SetPolicy(context.Background(), p, "installer")
}
