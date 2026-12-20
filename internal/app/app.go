// Package app 提供守护进程入口，供根 main.go 与单文件客户端共用。
package app

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"pcldaemon/internal/api"
	"pcldaemon/internal/daemon"
)

// RunDaemon 启动实例管理器与 HTTP 服务，阻塞直到 ctx 取消或服务退出。
// addr 为空默认 127.0.0.1:8787，cfgPath 为 config.json 路径。
func RunDaemon(ctx context.Context, addr, cfgPath string) error {
	mgr, err := daemon.New(cfgPath)
	if err != nil {
		return err
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-sigCtx.Done()
		log.Println("收到退出信号，停止服务器实例…")
		_ = mgr.Stop()
	}()

	srv := api.New(mgr, addr)
	log.Printf("PCL 守护进程启动: http://%s", addr)
	return srv.Listen(sigCtx)
}