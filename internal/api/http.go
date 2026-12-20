// Package api 提供 HTTP 接口与 SSE 日志流，静态资源由 embed 内嵌。
package api

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pcldaemon/internal/daemon"
)

//go:embed web
var webFS embed.FS

// Server 组装路由并监听。
type Server struct {
	mgr   *daemon.Manager
	mux   *http.ServeMux
	srv   *http.Server
	addr  string
	token string
}

// New 创建 HTTP 服务。addr 为空默认 127.0.0.1:8787。
func New(mgr *daemon.Manager, addr string) *Server {
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	tok, err := genToken()
	if err != nil {
		log.Fatalf("生成鉴权 token 失败: %v", err)
	}
	s := &Server{mgr: mgr, addr: addr, mux: http.NewServeMux(), token: tok}
	s.mux.HandleFunc("/api/status", s.handleStatus)
	s.mux.HandleFunc("/api/start", s.handleStart)
	s.mux.HandleFunc("/api/stop", s.handleStop)
	s.mux.HandleFunc("/api/logs", s.handleLogs)
	s.mux.HandleFunc("/api/command", s.handleCommand)
	s.mux.HandleFunc("/api/config", s.handleConfig)
	s.mux.HandleFunc("/api/properties", s.handleProperties)
	s.mux.HandleFunc("/api/instances", s.handleInstances)
	s.mux.HandleFunc("/api/versions", s.handleVersions)
	s.mux.HandleFunc("/api/download", s.handleDownload)
	s.mux.HandleFunc("/api/mods/search", s.handleModsSearch)
	s.mux.HandleFunc("/api/mods/list", s.handleModsList)
	s.mux.HandleFunc("/api/mods/install", s.handleModsInstall)
	s.mux.HandleFunc("/api/mods/toggle", s.handleModsToggle)
	s.mux.HandleFunc("/api/mods/remove", s.handleModsRemove)
	s.mux.HandleFunc("/api/mods/versions", s.handleModsVersions)

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("embed 静态资源失败: %v", err)
	}
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		b, err := fs.ReadFile(sub, p)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentTypeFor(p))
		if strings.HasSuffix(p, ".html") {
			w.Header().Set("Cache-Control", "no-store")
			b = []byte(strings.ReplaceAll(string(b), "__AUTH_TOKEN__", s.token))
		}
		_, _ = w.Write(b)
	})
	return s
}

// Listen 阻塞监听，收到 ctx 取消时优雅关闭。
func (s *Server) Listen(ctx context.Context) error {
	s.srv = &http.Server{Addr: s.addr, Handler: s.auth(s.mux)}
	errCh := make(chan error, 1)
	go func() { errCh <- s.srv.ListenAndServe() }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return s.srv.Shutdown(shctx)
	}
}

// auth 校验所有 /api/* 请求的鉴权 token（header 或 query），静态资源放行。
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			tok := r.Header.Get("X-Auth-Token")
			if tok == "" {
				tok = r.URL.Query().Get("token")
			}
			if tok != s.token {
				s.writeJSON(w, http.StatusUnauthorized, map[string]string{"ok": "false", "error": "未授权"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// genToken 生成 32 位十六进制鉴权 token。
func genToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// contentTypeFor 按扩展名返回 Content-Type。
func contentTypeFor(p string) string {
	switch filepath.Ext(p) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	default:
		if ct := mime.TypeByExtension(filepath.Ext(p)); ct != "" {
			return ct
		}
		return "application/octet-stream"
	}
}

func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

type statusResp struct {
	Status       string        `json:"status"`
	Pid          int           `json:"pid"`
	Config       daemon.Config `json:"config"`
	DownloadBusy bool          `json:"downloadBusy"`
	DownloadText string        `json:"downloadText,omitempty"`
	ModBusy      bool          `json:"modBusy"`
	ModText      string        `json:"modText,omitempty"`
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	busy, text := s.mgr.DownloadStatus()
	modBusy, modText := s.mgr.ModDownloadStatus()
	s.writeJSON(w, http.StatusOK, statusResp{
		Status:       string(s.mgr.Status()),
		Pid:          s.mgr.Pid(),
		Config:       s.mgr.Config(),
		DownloadBusy: busy,
		DownloadText: text,
		ModBusy:      modBusy,
		ModText:      modText,
	})
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if err := s.mgr.Start(context.Background()); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if err := s.mgr.Stop(); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

// handleCommand 接收控制台命令并转发给服务器 stdin。
func (s *Server) handleCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
		return
	}
	if err := s.mgr.SendCommand(body.Command); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

// handleConfig：GET 返回当前配置；POST 校验并写回 config.json（仅停止状态）。
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.writeJSON(w, http.StatusOK, s.mgr.Config())
	case http.MethodPost:
		var cfg daemon.Config
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
			return
		}
		if err := s.mgr.SaveConfig(cfg); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	default:
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleProperties：GET 读取 server.properties；POST 写回。
func (s *Server) handleProperties(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		props, err := s.mgr.Properties()
		if err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "properties": props})
	case http.MethodPost:
		var body struct {
			Properties []daemon.Prop `json:"properties"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
			return
		}
		if err := s.mgr.SaveProperties(body.Properties); err != nil {
			s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
			return
		}
		s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	default:
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// handleInstances 返回实例列表（当前为单实例，来自 config.json）。
type instanceInfo struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Version string `json:"version"`
	Status  string `json:"status"`
	Jar     string `json:"jar"`
}

func (s *Server) handleInstances(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	cfg := s.mgr.Config()
	name := cfg.Name
	if name == "" {
		name = cfg.Jar
	}
	list := []instanceInfo{{
		Name:   name,
		Type:   "",
		Version: "",
		Status: string(s.mgr.Status()),
		Jar:    cfg.Jar,
	}}
	s.writeJSON(w, http.StatusOK, map[string]any{"instances": list})
}

// handleVersions 返回 Minecraft 版本分组列表（官方源 + 国内镜像回退，10 分钟缓存）。
func (s *Server) handleVersions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	groups, err := s.mgr.VersionGroups(ctx)
	if err != nil {
		s.writeJSON(w, http.StatusBadGateway, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "groups": groups})
}

// handleDownload 启动 Vanilla 服务端下载任务（异步，进度见 /api/status 与日志流）。
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		Version    string `json:"version"`
		Name       string `json:"name"`
		AutoStart  bool   `json:"autoStart"`
		AcceptEula bool   `json:"acceptEula"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
		return
	}
	body.Version = strings.TrimSpace(body.Version)
	if body.Version == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "版本号为空"})
		return
	}
	if busy, _ := s.mgr.DownloadStatus(); busy {
		s.writeJSON(w, http.StatusConflict, map[string]string{"ok": "false", "error": "已有下载任务进行中"})
		return
	}
	if s.mgr.Status() != daemon.StatusStopped {
		s.writeJSON(w, http.StatusConflict, map[string]string{"ok": "false", "error": "服务器运行中，请先停止再下载新实例"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	go func() {
		defer cancel()
		s.mgr.DownloadVanilla(ctx, body.Version, strings.TrimSpace(body.Name), body.AutoStart, body.AcceptEula)
	}()
	s.writeJSON(w, http.StatusAccepted, map[string]string{"ok": "true"})
}

// handleModsSearch 搜索 Modrinth 模组。GET /api/mods/search?q=&mc=&index=&limit=&offset=
func (s *Server) handleModsSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	q := r.URL.Query().Get("q")
	if strings.TrimSpace(q) == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "搜索关键词为空"})
		return
	}
	limit := 30
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= 50 {
		limit = n
	}
	offset := 0
	if n, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && n >= 0 {
		offset = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	hits, total, err := s.mgr.SearchMods(ctx, q, r.URL.Query().Get("mc"), r.URL.Query().Get("index"), limit, offset)
	if err != nil {
		s.writeJSON(w, http.StatusBadGateway, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "hits": hits, "total": total})
}

// handleModsVersions 返回指定模组的服务端可用版本列表。GET /api/mods/versions?project_id=
func (s *Server) handleModsVersions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "project_id 为空"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	versions, err := s.mgr.ProjectVersions(ctx, projectID)
	if err != nil {
		s.writeJSON(w, http.StatusBadGateway, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "versions": versions})
}

// handleModsList 返回已装模组列表。GET /api/mods/list
func (s *Server) handleModsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	mods, err := s.mgr.ListMods()
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "mods": mods})
}

// handleModsInstall 安装模组（异步）。POST /api/mods/install {"project_id","version_id"}
func (s *Server) handleModsInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		ProjectID string `json:"project_id"`
		VersionID string `json:"version_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
		return
	}
	body.ProjectID = strings.TrimSpace(body.ProjectID)
	body.VersionID = strings.TrimSpace(body.VersionID)
	if body.ProjectID == "" || body.VersionID == "" {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "project_id / version_id 不能为空"})
		return
	}
	if busy, _ := s.mgr.ModDownloadStatus(); busy {
		s.writeJSON(w, http.StatusConflict, map[string]string{"ok": "false", "error": "已有模组安装任务进行中"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	go func() {
		defer cancel()
		s.mgr.InstallMod(ctx, body.ProjectID, body.VersionID)
	}()
	s.writeJSON(w, http.StatusAccepted, map[string]string{"ok": "true"})
}

// handleModsToggle 启用/禁用模组。POST /api/mods/toggle {"file"}
func (s *Server) handleModsToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		File string `json:"file"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
		return
	}
	enabled, err := s.mgr.ToggleMod(body.File)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": "true", "enabled": enabled})
}

// handleModsRemove 删除模组。POST /api/mods/remove {"file"}
func (s *Server) handleModsRemove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		File string `json:"file"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": "请求格式错误"})
		return
	}
	if err := s.mgr.RemoveMod(body.File); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]string{"ok": "false", "error": err.Error()})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
}

// handleLogs 以 SSE 推送实时日志。先发 history 事件（最近日志），再逐行推送。
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	fmt.Fprintf(w, "event: history\ndata: %q\n\n", s.mgr.Tail())
	fl.Flush()

	ch, cancel := s.mgr.Subscribe()
	defer cancel()

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case line, ok := <-ch:
			if !ok {
				return
			}
			fmt.Fprintf(w, "data: %q\n\n", string(line))
			fl.Flush()
		case <-ping.C:
			fmt.Fprintf(w, ": ping\n\n")
			fl.Flush()
		}
	}
}
