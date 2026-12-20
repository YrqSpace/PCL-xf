// Package api 提供 HTTP 接口与 SSE 日志流，静态资源由 embed 内嵌。
package api

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"pcldaemon/internal/daemon"
)

//go:embed web
var webFS embed.FS

// Server 组装路由并监听。
type Server struct {
	mgr  *daemon.Manager
	mux  *http.ServeMux
	srv  *http.Server
	addr string
}

// New 创建 HTTP 服务。addr 为空默认 127.0.0.1:8787。
func New(mgr *daemon.Manager, addr string) *Server {
	if addr == "" {
		addr = "127.0.0.1:8787"
	}
	s := &Server{mgr: mgr, addr: addr, mux: http.NewServeMux()}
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

	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		log.Fatalf("embed 静态资源失败: %v", err)
	}
	s.mux.Handle("/", http.FileServer(http.FS(sub)))
	return s
}

// Listen 阻塞监听，收到 ctx 取消时优雅关闭。
func (s *Server) Listen(ctx context.Context) error {
	s.srv = &http.Server{Addr: s.addr, Handler: s.mux}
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
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	busy, text := s.mgr.DownloadStatus()
	s.writeJSON(w, http.StatusOK, statusResp{
		Status:       string(s.mgr.Status()),
		Pid:          s.mgr.Pid(),
		Config:       s.mgr.Config(),
		DownloadBusy: busy,
		DownloadText: text,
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
		Version   string `json:"version"`
		Name      string `json:"name"`
		AutoStart bool   `json:"autoStart"`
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
		s.mgr.DownloadVanilla(ctx, body.Version, strings.TrimSpace(body.Name), body.AutoStart)
	}()
	s.writeJSON(w, http.StatusAccepted, map[string]string{"ok": "true"})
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
