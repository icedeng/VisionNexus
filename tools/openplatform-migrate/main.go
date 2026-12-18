// openplatform-migrate 迁移开放平台表结构或重新加密密钥，不启动设备及回调服务。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	op "github.com/icedeng/VisionNexus/internal/core/openplatform"
	"github.com/icedeng/VisionNexus/internal/data"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	rewrap := flag.Bool("rewrap", false, "使用当前主密钥重加密全部应用和回调密钥；加载完整新旧密钥环")
	flag.Parse()
	dial, e := data.MaintenanceDialector(true)
	if e != nil {
		fatal(e.Error())
	}
	db, e := gorm.Open(dial, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), DisableAutomaticPing: true})
	if e != nil {
		fatal("连接数据库失败，请检查DSN")
	}
	sqlDB, e := db.DB()
	if e != nil {
		fatal("打开数据库失败")
	}
	defer sqlDB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db = db.WithContext(ctx)
	if !db.Migrator().HasTable("devices") {
		fatal("目标不是已初始化的VisionNexus数据库")
	}
	if e = op.Migrate(db); e != nil {
		fatal("开放平台表迁移失败，请检查数据库权限与结构")
	}
	if *rewrap {
		cfg, e := op.ConfigFromEnv(os.TempDir())
		if e != nil || !cfg.Enabled {
			fatal("重加密需要启用配置及完整新旧密钥环")
		}
		s := &op.Service{DB: db, Config: cfg}
		n, e := s.Rewrap()
		if e != nil {
			fatal("重加密失败，事务已回滚；检查密钥环并保留旧版本")
		}
		fmt.Printf("已迁移开放平台表，验证并重加密 %d 组密钥\n", n)
	} else {
		fmt.Println("已迁移开放平台表；请配置独立密钥环后启用服务")
	}
}
func fatal(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }
