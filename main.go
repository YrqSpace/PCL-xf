// PCL 服务器面板 —— 守护进程入口
// 用法:  ./pcldaemon 或  go run .
// 默认监听 http://127.0.0.1:8787 （可用 -addr 覆盖）
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"pcldaemon/internal/api"
	"pcldaemon/internal/daemon"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "监听地址，如 127.0.0.1:8787")
	cfgPath := flag.String("config", "config.json", "配置文件路径")
	flag.Parse()

	mgr, err := daemon.New(*cfgPath)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := api.New(mgr, *addr)
	go func() {
		<-ctx.Done()
		log.Println("收到退出信号，停止服务器实例…")
		_ = mgr.Stop()
	}()

	log.Printf("PCL 守护进程启动: http://%s", *addr)
	if err := srv.Listen(ctx); err != nil {
		log.Fatalf("服务退出: %v", err)
	}
}
