// 独立的代理切换进程。首次授权只能通过宿主机命令行完成。
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/icedeng/VisionNexus/internal/upgrader"
)

func main() {
	root := flag.String("root", "/srv/visionnexus", "已登记的站点根目录")
	register := flag.Bool("register", false, "验证当前代理并登记独立执行器")
	binary := flag.String("binary", "", "Linux 代理程序的实际路径")
	unit := flag.String("unit", "", "已核对的 Linux 代理单元")
	project := flag.String("project", "", "本机独立代理 Compose 项目")
	host := flag.String("host", "", "稳定的主机标识")
	actor := flag.String("actor", "", "允许升级代理的站点管理员用户名")
	resolve := flag.String("resolve-plan", "", "核实人工恢复后的组件计划号")
	reason := flag.String("reason", "", "不含敏感信息的恢复依据")
	flag.Parse()
	if *register && *resolve != "" || (*resolve == "") != (*reason == "") {
		log.Fatal("登记和恢复须分开操作，恢复时须同时提供计划号及依据")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	x, e := upgrader.OpenExecutor(*root)
	if e != nil {
		log.Fatal(e)
	}
	if *resolve != "" {
		wait, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		e = x.ResolvePlan(wait, *resolve, *actor, *reason)
	} else if *register {
		e = x.Register(ctx, *host, *unit, *project, *actor, *binary)
	} else {
		e = x.Run(ctx)
	}
	if e != nil {
		log.Fatal(e)
	}
}
