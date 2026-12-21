package main

import (
	"context"
	"embed"
	"flag"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"

	"pcldaemon/internal/app"
)

//go:embed embed/webview2-installer.exe
var webview2FS embed.FS

const serverURL = "http://127.0.0.1:8787"

// daemonMode 为 -daemon 时，本程序作为守护进程运行（不打开窗口），
// 供单文件场景下客户端拉起自身使用。serverAddr 供 -daemon 模式监听地址。
var (
	daemonMode = flag.Bool("daemon", false, "以守护进程模式运行（不打开窗口）")
	serverAddr = flag.String("addr", "127.0.0.1:8787", "守护进程监听地址")
)

// setDPIAware 把进程标记为 Per-Monitor DPI Aware。
// 必须在任何窗口/WebView2 创建前调用；go-webview2 不做这个设置，缺了它会
// 导致高 DPI 下 WebView2 内容被系统位图拉伸而发糊。
// 失败（老系统不支持该 API）就忽略，退回系统默认缩放。
func setDPIAware() {
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("SetProcessDpiAwarenessContext")
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4（作为指针即 0xFFFFFFFFFFFFFFFC）。
	proc.Call(^uintptr(3))
}

func main() {
	// 必须在创建任何窗口之前调用：go-webview2 内部不设置 DPI awareness，
	// 进程默认被系统当成 DPI Unaware，WebView2 按 96 DPI 渲染再被系统位图
	// 拉伸，高 DPI 缩放下窗口内容发糊。
	setDPIAware()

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

	// 保证 WebView2 Runtime 在：缺失则释放内嵌安装包并静默安装。
	ensureWebView2()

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

// hasWebView2 检查系统是否已装 WebView2 Runtime。
// 用官方 GetAvailableCoreWebView2BrowserVersionString（go-webview2 封装），
// 返回非空版本号即已安装。比文件探测可靠——运行时可能装在不标准路径，
// 文件探测会误判为未安装（本机实测注册表有 148 但三个探测目录都不存在）。
func hasWebView2() bool {
	ver, err := webviewloader.GetInstalledVersion()
	if err != nil {
		log.Printf("检测 WebView2 Runtime 版本失败: %v", err)
		return false
	}
	log.Printf("WebView2 Runtime 版本: %s", ver)
	return ver != ""
}

// ensureWebView2 确保 WebView2 Runtime 存在；缺失则释放内嵌安装包并静默安装。
func ensureWebView2() {
	if hasWebView2() {
		return
	}
	log.Println("未检测到 WebView2 Runtime，尝试静默安装…")
	data, err := webview2FS.ReadFile("embed/webview2-installer.exe")
	if err != nil {
		log.Printf("读取内嵌安装包失败: %v（请手动安装 WebView2 Runtime）", err)
		return
	}
	tmp := filepath.Join(os.TempDir(), "webview2-runtime-installer.exe")
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		log.Printf("释放 WebView2 安装包失败: %v（请手动安装 WebView2 Runtime）", err)
		return
	}
	defer os.Remove(tmp)
	cmd := exec.Command(tmp, "/silent", "/install")
	if err := cmd.Run(); err != nil {
		log.Printf("WebView2 静默安装失败: %v（请手动安装）", err)
		return
	}
	log.Println("WebView2 Runtime 安装完成")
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
