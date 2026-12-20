package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jchv/go-webview2"

	"pcldaemon/internal/app"
)

const serverURL = "http://127.0.0.1:8787"

// daemonMode 为 -daemon 时，本程序作为守护进程运行（不打开窗口），
// 供单文件场景下客户端拉起自身使用。serverAddr 供 -daemon 模式监听地址。
var (
	daemonMode = flag.Bool("daemon", false, "以守护进程模式运行（不打开窗口）")
	serverAddr = flag.String("addr", "127.0.0.1:8787", "守护进程监听地址")
)

func main() {
	flag.Parse()

	if *daemonMode {
		// GUI 双击没有控制台，-daemon 的日志落到 exe 目录的 daemon.log，方便排查。
		if f, err := os.OpenFile(exeDirFile("daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
		if err := app.RunDaemon(context.Background(), *serverAddr, exeDirConfig()); err != nil {
			log.Fatalf("守护进程退出: %v", err)
		}
		return
	}

	// 保证守护进程在跑：没起就自动拉起自身 -daemon，然后等页面就绪。
	ensureDaemon()

	// WebView2 数据目录放在程序目录下的 .webview-data。
	// 不用默认目录 %AppData%\pclclient.exe（会被上次崩溃残留的
	// msedgewebview2.exe 锁住，导致 CreateCoreWebView2Controller
	// 返回 0x800700AA / ERROR_BUSY），也不用 %TEMP%（实测写入被拒）。
	dataDir, err := webviewDataDir()
	if err != nil {
		log.Fatalf("准备 WebView2 数据目录失败: %v", err)
	}

	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     false,
		AutoFocus: true,
		DataPath:  dataDir,
		WindowOptions: webview2.WindowOptions{
			Title:  "PCL Server",
			Width:  1280,
			Height: 800,
			Center: true,
		},
	})
	if w == nil {
		log.Fatalln("无法加载 WebView2，请确认已安装 WebView2 Runtime。")
	}
	defer w.Destroy()

	w.Navigate(serverURL)
	w.Run()
}

// exeDirFile 返回程序目录下的指定文件名绝对路径；定位失败返回原名。
func exeDirFile(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return name
	}
	return filepath.Join(filepath.Dir(exe), name)
}

// exeDirConfig 返回程序目录下的 config.json 绝对路径。
func exeDirConfig() string {
	return exeDirFile("config.json")
}

// ensureDaemon 保证守护进程在跑：8787 端口没在听就拉起自身 -daemon
// （独立后台进程，不随客户端退出），并等它就绪。
func ensureDaemon() {
	if portOpen("127.0.0.1:8787") {
		return
	}

	exe, err := os.Executable()
	if err != nil {
		log.Printf("定位程序目录失败: %v", err)
		return
	}
	cmd := exec.Command(exe, "-daemon")
	cmd.Dir = filepath.Dir(exe)
	// DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP：独立后台进程，不随客户端退出。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: 0x08000000 | 0x00000200,
	}
	if err := cmd.Start(); err != nil {
		log.Printf("启动守护进程失败: %v", err)
		return
	}

	// 等端口就绪，最多 20 秒（每 100ms 探一次）。
	for i := 0; i < 200; i++ {
		if portOpen("127.0.0.1:8787") {
			log.Printf("守护进程已就绪")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	log.Printf("守护进程启动较慢，页面可能稍后可用")
}

func portOpen(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// webviewDataDir 返回程序目录下的 .webview-data 路径，不存在就建。
func webviewDataDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(filepath.Dir(exe), ".webview-data")
	return dir, os.MkdirAll(dir, 0o755)
}