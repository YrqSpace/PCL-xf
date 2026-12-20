package daemon

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 模组源：Modrinth，免费公开 API，无需 key。
const modrinthAPI = "https://api.modrinth.com"

// ModVersion 一个模组版本的下载项。
// server_side 为 required / optional / unsupported；unsupported 表示该版本不可用于服务端。
type ModVersion struct {
	ID            string   `json:"id"`
	VersionNumber string   `json:"version_number"`
	GameVersions  []string `json:"game_versions"`
	ServerSide    string   `json:"server_side,omitempty"`
	ClientSide    string   `json:"client_side,omitempty"`
	Environment   []string `json:"environment,omitempty"`
	URL           string   `json:"url"`
	Filename      string   `json:"filename"`
	SHA1          string   `json:"sha1,omitempty"`
}

// ModProject 搜索命中的一个模组。
type ModProject struct {
	ID          string       `json:"id"`
	Slug        string       `json:"slug"`
	Title       string       `json:"title"`
	Author      string       `json:"author"`
	Description string       `json:"description"`
	Downloads   int64        `json:"downloads"`
	IconURL     string       `json:"icon_url"`
	Latest      string       `json:"latest_version,omitempty"`
	License     string       `json:"license,omitempty"`
	Versions    []string     `json:"versions"`
	ModVersions []ModVersion `json:"versions_detail,omitempty"`
}

// ModSearchResult 一次搜索结果。
type ModSearchResult struct {
	Hits      []ModProject `json:"hits"`
	Total     int          `json:"total_hits"`
	Offset    int          `json:"offset"`
	TotalHits int          `json:"-"`
}

// ModFile 实例里已装的一个模组文件。
type ModFile struct {
	File    string `json:"file"`
	Enabled bool   `json:"enabled"`
	Size    int64  `json:"size"`
}

// Modrinth 的搜索结果结构。
type mrSearchResp struct {
	Hits []struct {
		ProjectID     string   `json:"project_id"`
		Slug          string   `json:"slug"`
		Title         string   `json:"title"`
		Author        string   `json:"author"`
		Description   string   `json:"description"`
		Downloads     int64    `json:"downloads"`
		IconURL       string   `json:"icon_url"`
		LatestVersion string   `json:"latest_version"`
		License       string   `json:"license"`
		Versions      []string `json:"versions"`
	} `json:"hits"`
	TotalHits int `json:"total_hits"`
	Offset    int `json:"offset"`
}

// Modrinth 的项目详情结构。
type mrProjectResp struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Versions []struct {
		ID            string   `json:"id"`
		VersionNumber string   `json:"version_number"`
		GameVersions  []string `json:"game_versions"`
		ServerSide    string   `json:"server_side"`
		ClientSide    string   `json:"client_side"`
		Environment   []string `json:"environment"`
		PrimaryFile   mrFile   `json:"primary_file"`
		Files []mrFile `json:"files"`
	} `json:"versions"`
}

// mrFile 一个可下载文件，带 sha1 用于校验。
type mrFile struct {
	URL      string `json:"url"`
	Filename string `json:"filename"`
	Hashes   struct {
		SHA1   string `json:"sha1"`
		SHA512 string `json:"sha512"`
	} `json:"hashes"`
}

// cachedProject 项目详情的短期缓存。
type cachedProject struct {
	at   time.Time
	proj *mrProjectResp
}

var (
	modCacheMu sync.Mutex
	modCache   = map[string]cachedProject{}
)

// mrGet 请求 Modrinth API 并解码到 v。
func mrGet(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modrinthAPI+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "pcldaemon/0.1")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("Modrinth 请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Modrinth 返回 HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("解析 Modrinth 响应失败: %w", err)
	}
	return nil
}

// SearchMods 按关键词搜索 Modrinth 上的模组，可按 Minecraft 版本过滤。
// mc 为空则不加版本 facet（搜到的一切模组）。
func (m *Manager) SearchMods(ctx context.Context, query, mc, index string, limit, offset int) ([]ModProject, int, error) {
	q := url.Values{}
	q.Set("query", strings.TrimSpace(query))
	if mc != "" {
		// facets 格式：[[project_type:mod],[versions:1.21.1]]，数组嵌套，必须 JSON 编码。
		facets := [][]string{{"project_type:mod"}}
		for _, v := range strings.Fields(mc) {
			facets = append(facets, []string{"versions:" + v})
		}
		b, _ := json.Marshal(facets)
		q.Set("facets", string(b))
	}
	if index == "" {
		index = "downloads"
	}
	q.Set("index", index)
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	q.Set("limit", fmt.Sprintf("%d", limit))
	if offset < 0 {
		offset = 0
	}
	q.Set("offset", fmt.Sprintf("%d", offset))

	var r mrSearchResp
	if err := mrGet(ctx, "/v2/search?"+q.Encode(), &r); err != nil {
		return nil, 0, err
	}

	hits := make([]ModProject, 0, len(r.Hits))
	for _, h := range r.Hits {
		hits = append(hits, ModProject{
			ID:          h.ProjectID,
			Slug:        h.Slug,
			Title:       h.Title,
			Author:      h.Author,
			Description: h.Description,
			Downloads:   h.Downloads,
			IconURL:     h.IconURL,
			Latest:      h.LatestVersion,
			License:     h.License,
			Versions:    h.Versions,
		})
	}
	return hits, r.TotalHits, nil
}

// ProjectVersions 返回指定模组的版本列表（只保留服务端可用的版本），带 5 分钟缓存。
func (m *Manager) ProjectVersions(ctx context.Context, projectID string) ([]ModVersion, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, fmt.Errorf("模组 ID 为空")
	}

	modCacheMu.Lock()
	if c, ok := modCache[projectID]; ok && time.Since(c.at) < 5*time.Minute {
		modCacheMu.Unlock()
		return filterServerVersions(c.proj), nil
	}
	modCacheMu.Unlock()

	var proj mrProjectResp
	if err := mrGet(ctx, "/v2/project/"+url.PathEscape(projectID), &proj); err != nil {
		return nil, err
	}
	modCacheMu.Lock()
	modCache[projectID] = cachedProject{at: time.Now(), proj: &proj}
	modCacheMu.Unlock()
	return filterServerVersions(&proj), nil
}

// filterServerVersions 过滤服务端不可用的版本，并挑出下载 URL。
// server_side 缺失时（如单版本详情接口）用 environment 兜底：环境含 server 才算服务端可用。
func filterServerVersions(proj *mrProjectResp) []ModVersion {
	var out []ModVersion
	for _, v := range proj.Versions {
		ss := strings.ToLower(v.ServerSide)
		if ss == "" {
			// 兜底：environment 值如 client_and_server / client_only / server_only
			hasServer := false
			for _, e := range v.Environment {
				el := strings.ToLower(e)
				if strings.Contains(el, "server") {
					hasServer = true
					break
				}
			}
			if !hasServer {
				continue
			}
			ss = "required"
		} else if ss == "unsupported" {
			continue
		}
		// 只接受有 .jar 的版本：datapack 类版本的 primary_file 是 .zip，
		// 丢进 mods/ 会被 Minecraft 忽略，直接跳过更干净。
		var fileURL, fname, sha1 string
		found := false
		for _, f := range v.Files {
			if f.URL == "" {
				continue
			}
			if !strings.HasSuffix(strings.ToLower(f.Filename), ".jar") {
				continue
			}
			fileURL, fname, sha1, found = f.URL, f.Filename, f.Hashes.SHA1, true
			break
		}
		if !found && v.PrimaryFile.URL != "" && strings.HasSuffix(strings.ToLower(v.PrimaryFile.Filename), ".jar") {
			fileURL, fname, sha1, found = v.PrimaryFile.URL, v.PrimaryFile.Filename, v.PrimaryFile.Hashes.SHA1, true
		}
		if !found {
			continue
		}
		out = append(out, ModVersion{
			ID:            v.ID,
			VersionNumber: v.VersionNumber,
			GameVersions:  v.GameVersions,
			ServerSide:    ss,
			ClientSide:    v.ClientSide,
			Environment:   v.Environment,
			URL:           fileURL,
			Filename:      fname,
			SHA1:          sha1,
		})
	}
	return out
}

// modsDir 实例的模组目录；enabled 为 true 返回 mods/，false 返回 mods_disabled/。
func (m *Manager) modsDir(enabled bool) string {
	dir := m.Config().ServerDir
	if dir == "" {
		dir = "."
	}
	name := "mods"
	if !enabled {
		name = "mods_disabled"
	}
	return filepath.Join(dir, name)
}

// safeModName 校验并返回模组文件名，拒绝任何路径穿越。
func safeModName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "/\\") {
		return ""
	}
	return base
}

// ListMods 返回实例已装的模组（启用 + 禁用）。
func (m *Manager) ListMods() ([]ModFile, error) {
	enabled, err := os.ReadDir(m.modsDir(true))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	disabled, err := os.ReadDir(m.modsDir(false))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var out []ModFile
	for _, dirs := range []struct {
		entries []os.DirEntry
		on      bool
	}{{enabled, true}, {disabled, false}} {
		for _, e := range dirs.entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			if !strings.HasSuffix(strings.ToLower(name), ".jar") {
				continue
			}
			fi, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, ModFile{File: name, Enabled: dirs.on, Size: fi.Size()})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Enabled != out[j].Enabled {
			return out[i].Enabled
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

// InstallMod 下载并安装指定模组版本到实例的 mods/ 目录。
// 进度与结果写入日志流。调用方应在 goroutine 中运行。
func (m *Manager) InstallMod(ctx context.Context, projectID, versionID string) {
	m.setMod(true, "正在获取模组信息…")
	defer m.setMod(false, "")

	fail := func(format string, a ...any) {
		m.logLine(fmt.Sprintf("[模组安装失败] "+format, a...))
	}

	versions, err := m.ProjectVersions(ctx, projectID)
	if err != nil {
		fail("%v", err)
		return
	}
	var target *ModVersion
	for i := range versions {
		if versions[i].ID == versionID {
			target = &versions[i]
			break
		}
	}
	if target == nil {
		fail("模组 %s 里找不到版本 %s（服务端不可用的版本会被过滤）", projectID, versionID)
		return
	}
	if target.URL == "" {
		fail("版本 %s 没有可下载的文件", target.VersionNumber)
		return
	}

	dstDir := m.modsDir(true)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		fail("创建模组目录失败: %v", err)
		return
	}
	fileName := safeModName(target.Filename)
	if fileName == "" {
		fileName = fmt.Sprintf("%s.jar", sanitizeName(target.VersionNumber))
	}
	dst := filepath.Join(dstDir, fileName)

	m.setMod(true, fmt.Sprintf("正在下载模组 … 0%%"))
	m.logLine(fmt.Sprintf("[模组下载] %s v%s → %s", target.GameVersions, target.VersionNumber, dst))
	if err := downloadWithRetry(ctx, dst, target.URL, func(pct int) {
		m.setMod(true, fmt.Sprintf("正在下载模组 … %d%%", pct))
	}, 3); err != nil {
		fail("%v", err)
		return
	}
	if target.SHA1 != "" {
		sum, err := fileSHA1(dst)
		if err != nil {
			fail("计算 sha1 失败: %v", err)
			return
		}
		if !strings.EqualFold(sum, target.SHA1) {
			_ = os.Remove(dst)
			fail("sha1 校验不匹配（期望 %s，实际 %s），已删除下载文件", target.SHA1, sum)
			return
		}
		m.logLine("[模组下载] sha1 校验通过")
	}
	m.logLine(fmt.Sprintf("[模组已安装] %s（启用中）", fileName))
}

// ToggleMod 启用或禁用一个已装模组：启用 = 文件在 mods/，禁用 = 移到 mods_disabled/。
func (m *Manager) ToggleMod(file string) (bool, error) {
	if st := m.Status(); st == StatusRunning || st == StatusStarting {
		return false, fmt.Errorf("服务器运行中，请先停止再调整模组")
	}
	name := safeModName(file)
	if name == "" {
		return false, fmt.Errorf("非法的模组文件名: %q", file)
	}
	enabled, disabled := m.modsDir(true), m.modsDir(false)
	src, dstDir := filepath.Join(enabled, name), disabled
	if _, err := os.Stat(src); err != nil {
		// 不在启用目录里，试着从禁用目录启用
		src = filepath.Join(disabled, name)
		if _, err := os.Stat(src); err != nil {
			return false, fmt.Errorf("找不到模组 %s", name)
		}
		dstDir = enabled
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return false, fmt.Errorf("创建目录失败: %w", err)
	}
	if err := os.Rename(src, filepath.Join(dstDir, name)); err != nil {
		return false, fmt.Errorf("移动模组失败: %w", err)
	}
	on := dstDir == enabled
	m.logLine(fmt.Sprintf("[模组] %s → %s", name, map[bool]string{true: "已启用", false: "已禁用"}[on]))
	return on, nil
}

// RemoveMod 删除一个已装模组（启用或禁用目录都查）。
func (m *Manager) RemoveMod(file string) error {
	if st := m.Status(); st == StatusRunning || st == StatusStarting {
		return fmt.Errorf("服务器运行中，请先停止再删除模组")
	}
	name := safeModName(file)
	if name == "" {
		return fmt.Errorf("非法的模组文件名: %q", file)
	}
	for _, d := range []string{m.modsDir(true), m.modsDir(false)} {
		p := filepath.Join(d, name)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := os.Remove(p); err != nil {
			return fmt.Errorf("删除模组失败: %w", err)
		}
		m.logLine(fmt.Sprintf("[模组已删除] %s", name))
		return nil
	}
	return fmt.Errorf("找不到模组 %s", name)
}

// ModDownloadStatus 当前模组安装进度。
func (m *Manager) ModDownloadStatus() (busy bool, text string) {
	m.modMu.Lock()
	defer m.modMu.Unlock()
	return m.modBusy, m.modText
}

func (m *Manager) setMod(busy bool, text string) {
	m.modMu.Lock()
	m.modBusy, m.modText = busy, text
	m.modMu.Unlock()
}

// downloadWithRetry 带重试的下载：失败后指数退避重试（1s / 2s / 4s）。
func downloadWithRetry(ctx context.Context, dst, src string, onProgress func(pct int), attempts int) error {
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			wait := time.Duration(1<<(i-1)) * time.Second
			m_wait(ctx, wait)
		}
		lastErr = downloadFile(ctx, dst, src, onProgress)
		if lastErr == nil {
			return nil
		}
	}
	return fmt.Errorf("下载失败（重试 %d 次）: %w", attempts, lastErr)
}

// m_wait 可被 ctx 取消的等待。
func m_wait(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// fileSHA1 计算文件的 sha1 十六进制摘要。
func fileSHA1(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
