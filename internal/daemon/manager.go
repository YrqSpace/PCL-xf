// Package daemon 管理 Minecraft 服务器实例的生命周期与日志流。
package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Status 实例运行状态。
type Status string

const (
	StatusStopped  Status = "stopped"
	StatusStarting Status = "starting"
	StatusRunning  Status = "running"
)

// Config 实例运行配置，对应 config.json。
type Config struct {
	Name      string `json:"name"`      // 实例显示名，空则用 jar 名
	JavaPath  string `json:"javaPath"`  // java 可执行文件，空则用 PATH 里的 java
	ServerDir string `json:"serverDir"` // 服务器根目录，空则当前目录
	Jar       string `json:"jar"`       // 服务端 jar，如 server.jar
	JvmArgs   string `json:"jvmArgs"`   // 追加的 JVM 参数，如 "-XX:+UseG1GC"
	MaxRamMB  int    `json:"maxRamMb"`  // 最大内存
	MinRamMB  int    `json:"minRamMb"`  // 初始内存
}

// Prop 是 server.properties 里的一条键值。
type Prop struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Manager 管理单个服务器实例：启停、状态、日志广播。
type Manager struct {
	mu      sync.RWMutex
	cfg     Config
	cfgPath string
	cmd     *exec.Cmd
	stdin   io.Writer
	st      Status
	pid     int

	tail   bytes.Buffer
	tailMu sync.Mutex

	subs   map[chan []byte]bool
	subMu  sync.Mutex

	mfMu       sync.Mutex
	manifest   *mcManifest
	manifestAt time.Time

	dlMu   sync.Mutex
	dlBusy bool
	dlText string

	modMu   sync.Mutex
	modBusy bool
	modText string
}

// New 读取配置并创建 Manager。配置文件不存在时用默认值。
func New(configPath string) (*Manager, error) {
	cfg := Config{MaxRamMB: 2048, MinRamMB: 512, Jar: "server.jar"}
	if configPath == "" {
		configPath = "config.json"
	}
	b, err := os.ReadFile(configPath)
	if err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			// 配置文件损坏（如 0 字节或截断）不应让守护进程整体崩溃：记录后回退默认值。
			log.Printf("警告: 解析 %s 失败，使用默认配置: %v", configPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if cfg.MaxRamMB <= 0 {
		cfg.MaxRamMB = 2048
	}
	if cfg.MinRamMB <= 0 {
		cfg.MinRamMB = 512
	}
	if cfg.Jar == "" {
		cfg.Jar = "server.jar"
	}
	return &Manager{cfg: cfg, cfgPath: configPath, st: StatusStopped, subs: make(map[chan []byte]bool)}, nil
}

// SaveConfig 校验并持久化配置到 config.json。仅允许在停止状态下修改。
func (m *Manager) SaveConfig(cfg Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st != StatusStopped {
		return errors.New("服务器运行中，请先停止再修改配置")
	}
	if cfg.MaxRamMB <= 0 {
		cfg.MaxRamMB = 2048
	}
	if cfg.MinRamMB <= 0 {
		cfg.MinRamMB = 512
	}
	if cfg.Jar == "" {
		cfg.Jar = "server.jar"
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.cfgPath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", m.cfgPath, err)
	}
	if err := os.Rename(tmp, m.cfgPath); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("写入 %s 失败: %w", m.cfgPath, err)
	}
	m.cfg = cfg
	return nil
}

// propertiesPath 返回 server.properties 的完整路径。
func (m *Manager) propertiesPath() string {
	dir := m.cfg.ServerDir
	if dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "server.properties")
}

// Properties 读取 server.properties 为键值列表（跳过注释与空行）。
func (m *Manager) Properties() ([]Prop, error) {
	m.mu.RLock()
	path := m.propertiesPath()
	m.mu.RUnlock()
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("server.properties 不存在（服务器至少成功启动过一次才会生成）")
		}
		return nil, err
	}
	var props []Prop
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "!") {
			continue
		}
		k, v, ok := strings.Cut(t, "=")
		if !ok {
			k, v, ok = strings.Cut(t, ":")
		}
		if !ok {
			continue
		}
		props = append(props, Prop{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
	}
	return props, nil
}

// SaveProperties 把键值列表写回 server.properties（注释行不保留）。
func (m *Manager) SaveProperties(props []Prop) error {
	m.mu.RLock()
	path := m.propertiesPath()
	m.mu.RUnlock()
	var sb strings.Builder
	sb.WriteString("#Minecraft server properties\n")
	for _, p := range props {
		k := strings.TrimSpace(p.Key)
		if k == "" {
			continue
		}
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(p.Value)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return fmt.Errorf("写入 server.properties 失败: %w", err)
	}
	return nil
}

// Status 当前状态。
func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.st
}

// Pid 运行中的进程号，未运行返回 0。
func (m *Manager) Pid() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pid
}

// Config 当前配置。
func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

// Subscribe 订阅日志流。返回接收 channel 与取消函数；取消后应停止使用。
func (m *Manager) Subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 512)
	m.subMu.Lock()
	m.subs[ch] = true
	m.subMu.Unlock()
	cancel := func() {
		m.subMu.Lock()
		if _, ok := m.subs[ch]; ok {
			delete(m.subs, ch)
			close(ch)
		}
		m.subMu.Unlock()
	}
	return ch, cancel
}

// Tail 最近日志文本（最多约 256KB）。
func (m *Manager) Tail() string {
	m.tailMu.Lock()
	defer m.tailMu.Unlock()
	return m.tail.String()
}

// Start 启动服务器进程。
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st == StatusRunning {
		return errors.New("实例已在运行")
	}
	java := m.cfg.JavaPath
	if java == "" {
		java = "java"
	}
	if _, err := exec.LookPath(java); err != nil {
		return fmt.Errorf("找不到 Java 可执行文件: %w", err)
	}
	dir := m.cfg.ServerDir
	if dir == "" {
		dir = "."
	}
	jar := m.cfg.Jar
	if !filepath.IsAbs(jar) {
		jar = filepath.Join(dir, jar)
	}
	if _, err := os.Stat(jar); err != nil {
		return fmt.Errorf("找不到服务端 jar %s: %w", jar, err)
	}
	args := []string{
		fmt.Sprintf("-Xmx%dM", m.cfg.MaxRamMB),
		fmt.Sprintf("-Xms%dM", m.cfg.MinRamMB),
	}
	args = append(args, strings.Fields(m.cfg.JvmArgs)...)
	args = append(args, "-jar", jar, "nogui")
	m.logLine("启动: " + java + " " + strings.Join(args, " "))

	cmd := exec.CommandContext(ctx, java, args...)
	cmd.Dir = dir
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = pw.Close()
		return fmt.Errorf("创建输入管道失败: %w", err)
	}

	m.cmd = cmd
	m.stdin = stdin
	m.st = StatusStarting
	if err := cmd.Start(); err != nil {
		m.st = StatusStopped
		m.cmd = nil
		m.stdin = nil
		_ = pw.Close()
		return fmt.Errorf("启动失败: %w", err)
	}
	m.pid = cmd.Process.Pid
	m.st = StatusRunning
	m.logLine(fmt.Sprintf("[进程已启动 pid=%d]", m.pid))

	go m.readOutput(pr)
	go func() {
		err := cmd.Wait()
		_ = pw.Close()
		if err != nil {
			m.logLine(fmt.Sprintf("[进程异常退出: %v]", err))
		}
		m.mu.Lock()
		if m.st == StatusRunning || m.st == StatusStarting {
			m.st = StatusStopped
		}
		m.pid = 0
		m.cmd = nil
		m.mu.Unlock()
		m.logLine("[进程已退出]")
	}()
	return nil
}

// Stop 停止服务器进程。
func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil || m.st == StatusStopped {
		return errors.New("没有运行中的实例")
	}
	p := m.cmd.Process
	m.cmd = nil
	m.stdin = nil
	m.st = StatusStopped
	m.pid = 0
	if err := p.Kill(); err != nil {
		return fmt.Errorf("停止失败: %w", err)
	}
	m.logLine("[已停止]")
	return nil
}

// SendCommand 向运行中的服务器控制台写入一行命令（自动补换行）。
func (m *Manager) SendCommand(line string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.stdin == nil || m.st != StatusRunning {
		return errors.New("没有运行中的实例")
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return errors.New("命令为空")
	}
	if _, err := io.WriteString(m.stdin, line+"\n"); err != nil {
		return fmt.Errorf("发送失败: %w", err)
	}
	return nil
}

func (m *Manager) readOutput(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		m.logLineBytes(sc.Bytes())
	}
}

func (m *Manager) logLine(s string) { m.logLineBytes([]byte(s)) }

func (m *Manager) logLineBytes(b []byte) {
	data := append([]byte{}, b...)

	m.tailMu.Lock()
	m.tail.Write(data)
	m.tail.WriteByte('\n')
	if m.tail.Len() > 256*1024 {
		n := copy(m.tail.Bytes(), m.tail.Bytes()[128*1024:])
		m.tail.Truncate(n)
	}
	m.tailMu.Unlock()

	m.subMu.Lock()
	for ch := range m.subs {
		select {
		case ch <- data:
		default: // 订阅者太慢就丢，不阻塞
		}
	}
	m.subMu.Unlock()

	if len(data) > 0 {
		log.Printf("[server] %s", strings.TrimSpace(string(data)))
	}
}
