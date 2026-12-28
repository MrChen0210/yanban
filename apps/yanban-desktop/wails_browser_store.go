package main

// 浏览器面板持久化（Rust crates/yanban-core/src/browser_store.rs 的 Go 重写）：
// 标签、书签、历史、下载全部落本机 SQLite yanban.db，表结构/字段/校验/
// 上限与 Rust 版一致，不伪造状态；标签顺序、缩放与适配模式重启保持。
// 现有 Go 浏览器（wails_browser_ego.go）只有 Space/CDP，无 store，本文件补缺口。
// HTTP 面：POST /migration/browser-store {action,...}。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

type browserStoreTab struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Zoom        int64  `json:"zoom"`
	AdaptMode   string `json:"adapt_mode"`
	Order       int64  `json:"order"`
	UpdatedAtMS int64  `json:"updated_at_ms"`
}

type browserStoreBookmark struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Folder      string `json:"folder"`
	CreatedAtMS int64  `json:"created_at_ms"`
}

type browserStoreHistoryEntry struct {
	ID          int64  `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	VisitedAtMS int64  `json:"visited_at_ms"`
}

type browserStoreDownload struct {
	ID            int64  `json:"id"`
	URL           string `json:"url"`
	FileName      string `json:"file_name"`
	Path          string `json:"path"`
	TotalBytes    int64  `json:"total_bytes"`
	ReceivedBytes int64  `json:"received_bytes"`
	Status        string `json:"status"`
	CreatedAtMS   int64  `json:"created_at_ms"`
	UpdatedAtMS   int64  `json:"updated_at_ms"`
}

type browserStore struct {
	mu sync.Mutex
	db *sql.DB
}

func openBrowserStore(path string) (*browserStore, error) {
	if parent := filepath.Dir(path); parent != "" && parent != "." {
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return nil, errors.New("无法创建浏览器数据目录")
		}
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, errors.New("无法打开浏览器数据库")
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE IF NOT EXISTS browser_tabs(
			id TEXT PRIMARY KEY,
			url TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '新标签页',
			zoom INTEGER NOT NULL DEFAULT 100,
			adapt_mode TEXT NOT NULL DEFAULT 'adaptive',
			order_index INTEGER NOT NULL DEFAULT 0,
			updated_at_ms INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS browser_bookmarks(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			url TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			folder TEXT NOT NULL DEFAULT '',
			created_at_ms INTEGER NOT NULL
		);
		CREATE TABLE IF NOT EXISTS browser_history(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			url TEXT NOT NULL,
			title TEXT NOT NULL,
			visited_at_ms INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS browser_history_visited ON browser_history(visited_at_ms DESC);
		CREATE TABLE IF NOT EXISTS browser_downloads(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			url TEXT NOT NULL,
			file_name TEXT NOT NULL,
			path TEXT NOT NULL,
			total_bytes INTEGER NOT NULL DEFAULT 0,
			received_bytes INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'running',
			created_at_ms INTEGER NOT NULL,
			updated_at_ms INTEGER NOT NULL
		);`)
	if err != nil {
		_ = db.Close()
		return nil, errors.New("初始化浏览器数据表失败")
	}
	return &browserStore{db: db}, nil
}

func (s *browserStore) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

func (s *browserStore) tabsList() ([]browserStoreTab, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,url,title,zoom,adapt_mode,order_index,updated_at_ms
		FROM browser_tabs ORDER BY order_index ASC, updated_at_ms ASC`)
	if err != nil {
		return nil, errors.New("读取浏览器标签失败")
	}
	defer rows.Close()
	out := []browserStoreTab{}
	for rows.Next() {
		var t browserStoreTab
		if err := rows.Scan(&t.ID, &t.URL, &t.Title, &t.Zoom, &t.AdaptMode, &t.Order, &t.UpdatedAtMS); err != nil {
			return nil, errors.New("读取浏览器标签失败")
		}
		if t.Zoom < 50 {
			t.Zoom = 50
		}
		if t.Zoom > 200 {
			t.Zoom = 200
		}
		out = append(out, t)
	}
	if rows.Err() != nil {
		return nil, errors.New("读取浏览器标签失败")
	}
	return out, nil
}

func (s *browserStore) tabUpsert(tab browserStoreTab) error {
	if strings.TrimSpace(tab.ID) == "" || len(tab.ID) > 80 {
		return errors.New("浏览器标签 ID 无效")
	}
	if tab.AdaptMode != "adaptive" && tab.AdaptMode != "desktop" {
		return errors.New("页面适配模式无效")
	}
	if tab.Zoom < 50 || tab.Zoom > 200 {
		return errors.New("缩放比例须在 50%–200% 之间")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO browser_tabs(id,url,title,zoom,adapt_mode,order_index,updated_at_ms)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET url=excluded.url,title=excluded.title,zoom=excluded.zoom,
		adapt_mode=excluded.adapt_mode,order_index=excluded.order_index,updated_at_ms=excluded.updated_at_ms`,
		tab.ID, tab.URL, tab.Title, tab.Zoom, tab.AdaptMode, tab.Order, tab.UpdatedAtMS)
	if err != nil {
		return errors.New("保存浏览器标签失败")
	}
	return nil
}

func (s *browserStore) tabDelete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM browser_tabs WHERE id=?`, id)
	if err != nil {
		return false, errors.New("删除浏览器标签失败")
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *browserStore) bookmarksList() ([]browserStoreBookmark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,url,title,folder,created_at_ms
		FROM browser_bookmarks ORDER BY created_at_ms DESC`)
	if err != nil {
		return nil, errors.New("读取书签失败")
	}
	defer rows.Close()
	out := []browserStoreBookmark{}
	for rows.Next() {
		var b browserStoreBookmark
		if err := rows.Scan(&b.ID, &b.URL, &b.Title, &b.Folder, &b.CreatedAtMS); err != nil {
			return nil, errors.New("读取书签失败")
		}
		out = append(out, b)
	}
	if rows.Err() != nil {
		return nil, errors.New("读取书签失败")
	}
	return out, nil
}

func (s *browserStore) bookmarkAdd(rawURL, title, folder string, createdAtMS int64) (browserStoreBookmark, error) {
	var none browserStoreBookmark
	if !(strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://")) ||
		len(title) > 500 || len(folder) > 200 {
		return none, errors.New("书签地址或标题无效")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`INSERT INTO browser_bookmarks(url,title,folder,created_at_ms) VALUES(?,?,?,?)
		ON CONFLICT(url) DO UPDATE SET title=excluded.title,folder=excluded.folder`,
		rawURL, title, folder, createdAtMS); err != nil {
		return none, errors.New("保存书签失败")
	}
	var b browserStoreBookmark
	err := s.db.QueryRow(`SELECT id,url,title,folder,created_at_ms FROM browser_bookmarks WHERE url=?`, rawURL).
		Scan(&b.ID, &b.URL, &b.Title, &b.Folder, &b.CreatedAtMS)
	if err != nil {
		return none, errors.New("读取书签失败")
	}
	return b, nil
}

func (s *browserStore) bookmarkRemove(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM browser_bookmarks WHERE id=?`, id)
	if err != nil {
		return false, errors.New("删除书签失败")
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *browserStore) bookmarkByURL(rawURL string) (*browserStoreBookmark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b browserStoreBookmark
	err := s.db.QueryRow(`SELECT id,url,title,folder,created_at_ms FROM browser_bookmarks WHERE url=?`, rawURL).
		Scan(&b.ID, &b.URL, &b.Title, &b.Folder, &b.CreatedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("读取书签失败")
	}
	return &b, nil
}

func (s *browserStore) historyRecord(rawURL, title string, visitedAtMS int64) error {
	if !(strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://")) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM browser_history WHERE url=?`, rawURL); err != nil {
		return errors.New("更新历史记录失败")
	}
	if _, err := s.db.Exec(`INSERT INTO browser_history(url,title,visited_at_ms) VALUES(?,?,?)`,
		rawURL, title, visitedAtMS); err != nil {
		return errors.New("写入历史记录失败")
	}
	if _, err := s.db.Exec(`DELETE FROM browser_history WHERE id NOT IN
		(SELECT id FROM browser_history ORDER BY visited_at_ms DESC LIMIT 500)`); err != nil {
		return errors.New("清理历史记录失败")
	}
	return nil
}

func (s *browserStore) historyList(query string, limit int) ([]browserStoreHistoryEntry, error) {
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	like := "%" + strings.TrimSpace(query) + "%"
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,url,title,visited_at_ms FROM browser_history
		WHERE (?='%%' OR title LIKE ? OR url LIKE ?) ORDER BY visited_at_ms DESC LIMIT ?`,
		like, like, like, limit)
	if err != nil {
		return nil, errors.New("读取历史记录失败")
	}
	defer rows.Close()
	out := []browserStoreHistoryEntry{}
	for rows.Next() {
		var e browserStoreHistoryEntry
		if err := rows.Scan(&e.ID, &e.URL, &e.Title, &e.VisitedAtMS); err != nil {
			return nil, errors.New("读取历史记录失败")
		}
		out = append(out, e)
	}
	if rows.Err() != nil {
		return nil, errors.New("读取历史记录失败")
	}
	return out, nil
}

func (s *browserStore) historyDelete(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM browser_history WHERE id=?`, id)
	if err != nil {
		return false, errors.New("删除历史记录失败")
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *browserStore) historyClear() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM browser_history`)
	if err != nil {
		return 0, errors.New("清空历史记录失败")
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *browserStore) downloadsList() ([]browserStoreDownload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id,url,file_name,path,total_bytes,received_bytes,status,created_at_ms,updated_at_ms
		FROM browser_downloads ORDER BY created_at_ms DESC`)
	if err != nil {
		return nil, errors.New("读取下载记录失败")
	}
	defer rows.Close()
	out := []browserStoreDownload{}
	for rows.Next() {
		var d browserStoreDownload
		if err := rows.Scan(&d.ID, &d.URL, &d.FileName, &d.Path, &d.TotalBytes,
			&d.ReceivedBytes, &d.Status, &d.CreatedAtMS, &d.UpdatedAtMS); err != nil {
			return nil, errors.New("读取下载记录失败")
		}
		out = append(out, d)
	}
	if rows.Err() != nil {
		return nil, errors.New("读取下载记录失败")
	}
	return out, nil
}

func (s *browserStore) downloadAdd(rawURL, fileName, path string, totalBytes, atMS int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO browser_downloads(url,file_name,path,total_bytes,received_bytes,status,created_at_ms,updated_at_ms)
		VALUES(?,?,?,?,0,'running',?,?)`, rawURL, fileName, path, totalBytes, atMS, atMS)
	if err != nil {
		return 0, errors.New("写入下载记录失败")
	}
	return res.LastInsertId()
}

func (s *browserStore) downloadUpdate(id, receivedBytes, totalBytes int64, status string, atMS int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`UPDATE browser_downloads SET received_bytes=?,total_bytes=?,status=?,updated_at_ms=? WHERE id=?`,
		receivedBytes, totalBytes, status, atMS, id); err != nil {
		return errors.New("更新下载记录失败")
	}
	return nil
}

func (s *browserStore) downloadDelete(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM browser_downloads WHERE id=?`, id)
	if err != nil {
		return false, errors.New("删除下载记录失败")
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// --- 真下载（Rust browser_ipc::download_url 的等价落点，记录走本 store） ---

func browserStoreCleanDownloadName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	parts := strings.Split(name, "/")
	cleaned := ""
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != "" {
			cleaned = parts[i]
			break
		}
	}
	cleaned = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"|?*`, r) || r < 0x20 {
			return '_'
		}
		return r
	}, cleaned)
	cleaned = strings.Trim(cleaned, " .")
	if cleaned == "" {
		return "download.bin"
	}
	if utf8.RuneCountInString(cleaned) > 180 {
		cleaned = string([]rune(cleaned)[:180])
	}
	return cleaned
}

func browserStoreDownloadDir(dataDir string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dir := filepath.Join(home, "Downloads")
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return filepath.Join(dataDir, "downloads")
}

// downloadURL 真流式下载到系统下载目录，进度/完成/失败都写回 store；
// 同名文件自动加序号不覆盖。client 可注入（测试用本地 server）。
func (s *browserStore) downloadURL(ctx context.Context, client *http.Client, dataDir, rawURL string) (browserStoreDownload, error) {
	var none browserStoreDownload
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return none, errors.New("下载地址无效，仅支持 http/https")
	}
	if client == nil {
		client = &http.Client{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return none, errors.New("下载地址无效，仅支持 http/https")
	}
	resp, err := client.Do(req)
	if err != nil {
		return none, fmt.Errorf("下载失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return none, fmt.Errorf("下载失败：服务器返回 %s", resp.Status)
	}
	name := browserStoreCleanDownloadName(u.Path)
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := parseContentDisposition(cd); err == nil && params["filename"] != "" {
			name = browserStoreCleanDownloadName(params["filename"])
		}
	}
	dir := browserStoreDownloadDir(dataDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return none, errors.New("无法创建下载目录")
	}
	path := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return none, errors.New("下载目录不可用")
		}
		path = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		name = filepath.Base(path)
	}
	now := time.Now().UnixMilli()
	total := resp.ContentLength
	if total < 0 {
		total = 0
	}
	id, err := s.downloadAdd(rawURL, name, path, total, now)
	if err != nil {
		return none, err
	}
	fail := func(err error) (browserStoreDownload, error) {
		_ = s.downloadUpdate(id, 0, total, "failed", time.Now().UnixMilli())
		return none, err
	}
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fail(errors.New("下载文件不可写"))
	}
	var received int64
	buf := make([]byte, 64<<10)
	lastReport := time.Now()
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				_ = f.Close()
				_ = os.Remove(tmp)
				return fail(errors.New("下载写入失败"))
			}
			received += int64(n)
			if time.Since(lastReport) >= 250*time.Millisecond {
				lastReport = time.Now()
				_ = s.downloadUpdate(id, received, total, "running", time.Now().UnixMilli())
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return fail(fmt.Errorf("下载中断：%w", rerr))
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fail(errors.New("下载写入失败"))
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fail(errors.New("下载提交失败"))
	}
	if total == 0 {
		total = received
	}
	_ = s.downloadUpdate(id, received, total, "done", time.Now().UnixMilli())
	return browserStoreDownload{
		ID: id, URL: rawURL, FileName: name, Path: path, TotalBytes: total,
		ReceivedBytes: received, Status: "done", CreatedAtMS: now,
		UpdatedAtMS: time.Now().UnixMilli(),
	}, nil
}

func parseContentDisposition(v string) (string, map[string]string, error) {
	// 只取 filename，避免引入额外解析面；格式异常时忽略。
	params := map[string]string{}
	for _, part := range strings.Split(v, ";") {
		k, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "filename") {
			params["filename"] = strings.Trim(strings.TrimSpace(val), `"`)
		}
	}
	return "", params, nil
}

// --- HTTP 面 ---

type browserStoreService struct {
	store   *browserStore
	dataDir string
	client  *http.Client
}

func (svc *browserStoreService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/browser-store" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Action   string          `json:"action"`
			ID       int64           `json:"id"`
			Tab      browserStoreTab `json:"tab"`
			TabID    string          `json:"tab_id"`
			URL      string          `json:"url"`
			Title    string          `json:"title"`
			Folder   string          `json:"folder"`
			Query    string          `json:"query"`
			Limit    int             `json:"limit"`
			FileName string          `json:"file_name"`
			Path     string          `json:"path"`
			Total    int64           `json:"total_bytes"`
			Received int64           `json:"received_bytes"`
			Status   string          `json:"status"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		now := time.Now().UnixMilli()
		fail := func(err error) {
			w.WriteHeader(http.StatusBadRequest)
			emitChat(w, map[string]any{"ok": false, "error": err.Error()})
		}
		switch req.Action {
		case "state":
			tabs, err := svc.store.tabsList()
			if err != nil {
				fail(err)
				return
			}
			bookmarks, err := svc.store.bookmarksList()
			if err != nil {
				fail(err)
				return
			}
			history, err := svc.store.historyList("", 500)
			if err != nil {
				fail(err)
				return
			}
			downloads, err := svc.store.downloadsList()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "tabs": tabs, "bookmarks": bookmarks,
				"history_count": len(history), "downloads": downloads})
		case "tabs_list":
			tabs, err := svc.store.tabsList()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "tabs": tabs})
		case "tab_upsert":
			if req.Tab.UpdatedAtMS == 0 {
				req.Tab.UpdatedAtMS = now
			}
			if err := svc.store.tabUpsert(req.Tab); err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true})
		case "tab_delete":
			removed, err := svc.store.tabDelete(req.TabID)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "removed": removed})
		case "bookmarks":
			bookmarks, err := svc.store.bookmarksList()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "bookmarks": bookmarks})
		case "bookmark_add":
			bookmark, err := svc.store.bookmarkAdd(req.URL, req.Title, req.Folder, now)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "bookmark": bookmark})
		case "bookmark_remove":
			removed, err := svc.store.bookmarkRemove(req.ID)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "removed": removed})
		case "bookmark_by_url":
			bookmark, err := svc.store.bookmarkByURL(req.URL)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "bookmark": bookmark, "bookmarked": bookmark != nil})
		case "history":
			limit := req.Limit
			if limit == 0 {
				limit = 200
			}
			history, err := svc.store.historyList(req.Query, limit)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "history": history})
		case "history_record":
			if err := svc.store.historyRecord(req.URL, req.Title, now); err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true})
		case "history_delete":
			removed, err := svc.store.historyDelete(req.ID)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "removed": removed})
		case "history_clear":
			removed, err := svc.store.historyClear()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "removed": removed})
		case "downloads":
			downloads, err := svc.store.downloadsList()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "downloads": downloads})
		case "download_url":
			download, err := svc.store.downloadURL(r.Context(), svc.client, svc.dataDir, req.URL)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "download": download})
		case "download_delete":
			removed, err := svc.store.downloadDelete(req.ID)
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "removed": removed})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
