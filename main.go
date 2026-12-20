// PCL 服务器面板 —— 守护进程入口（命令行模式）
// 单文件客户端 pclclient.exe 双击时会用自身 -daemon 拉起同一套逻辑。
// 用法:  ./pcldaemon 或  go run .
package main

import (
	"context"
	"flag"
	"log"

	"pcldaemon/internal/app"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8787", "监听地址，如 127.0.0.1:8787")
	cfgPath := flag.String("config", "config.json", "配置文件路径")
	flag.Parse()

	if err := app.RunDaemon(context.Background(), *addr, *cfgPath); err != nil {
		log.Fatalf("守护进程退出: %v", err)
	}
}