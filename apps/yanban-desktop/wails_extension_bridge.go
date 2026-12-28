package main

// 浏览器扩展心跳桥（Rust crates/yanban-core/src/extension_bridge.rs 的
// Go 重写）：仅回环 WebSocket。真实扩展心跳（带有效配对 token）到达后
// 才报已安装/已连接；心跳停止 8 秒后状态自动回落，不伪造安装状态。
// 配置（端口+token）走 pairingFileVault（Windows DPAPI，与 Rust FileVault
// 同形态），落 browser-bridge/browser-bridge-v1/bridge.bin；扩展文件从
// extensions/yanban-browser-bridge/ 字节一致复制到 browser_bridge_assets/
// 供 Go embed。现有 Go 无扩展桥，本文件补缺口。
// HTTP 面：POST /migration/extension-bridge {action: status|install|restart|prepare|open_log|try}。

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const extensionBridgeHeartbeatTimeoutMS = 8000
const extensionBridgeDirName = "yanban-browser-bridge"
const extensionBridgeConfigFile = "browser-bridge-v1/bridge.bin"

//go:embed browser_bridge_assets/manifest.json
var extensionBridgeManifest []byte

//go:embed browser_bridge_assets/background.js
var extensionBridgeBackground []byte

//go:embed browser_bridge_assets/README.md
var extensionBridgeReadme []byte

type extensionBridgeClient struct {
	Browser    string `json:"browser"`
	Version    string `json:"version"`
	TabTitle   string `json:"tab_title"`
	LastSeenMS int64  `json:"last_seen_ms"`
	connection string
}

type extensionBridge struct {
	mu          sync.Mutex
	port        int
	token       string
	clients     map[string]extensionBridgeClient
	dataDir     string
	notifier    func(map[string]any)
	listener    net.Listener
	generation  int64
	startedAtMS int64
	done        chan struct{}
}

func extensionBridgeFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, errors.New("无法分配本地扩展桥端口")
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func extensionBridgeRandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("无法生成扩展桥随机数")
	}
	return hex.EncodeToString(b), nil
}

func extensionBridgeLoadConfig(dataDir string) (int, string, error) {
	if err := os.MkdirAll(filepath.Join(dataDir, "browser-bridge-v1"), 0o700); err != nil {
		return 0, "", errors.New("无法创建扩展桥目录")
	}
	vault := pairingFileVault{Path: filepath.Join(dataDir, extensionBridgeConfigFile)}
	if bytes, ok, err := vault.Read(); err == nil && ok {
		var value struct {
			Port  int    `json:"port"`
			Token string `json:"token"`
		}
		if json.Unmarshal(bytes, &value) == nil &&
			value.Port >= 1024 && value.Port <= 65535 && len(value.Token) == 64 {
			return value.Port, value.Token, nil
		}
	}
	token, err := extensionBridgeRandomHex(32)
	if err != nil {
		return 0, "", err
	}
	port, err := extensionBridgeFreePort()
	if err != nil {
		return 0, "", err
	}
	if err := extensionBridgeSaveConfig(dataDir, port, token); err != nil {
		return 0, "", err
	}
	return port, token, nil
}

func extensionBridgeSaveConfig(dataDir string, port int, token string) error {
	raw, err := json.Marshal(map[string]any{"port": port, "token": token})
	if err != nil {
		return errors.New("扩展桥配置编码失败")
	}
	vault := pairingFileVault{Path: filepath.Join(dataDir, extensionBridgeConfigFile)}
	if err := vault.Write(raw); err != nil {
		return errors.New("无法保存扩展桥配置")
	}
	return nil
}

func extensionBridgeNormalizeBrowser(value string) string {
	lower := strings.ToLower(value)
	switch {
	case strings.Contains(lower, "edg") || strings.Contains(lower, "edge"):
		return "edge"
	case strings.Contains(lower, "qq"):
		return "qq"
	case strings.Contains(lower, "chrome") || strings.Contains(lower, "chromium") ||
		strings.Contains(lower, "google"):
		return "chrome"
	}
	return ""
}

func extensionBridgeDisplayName(browser string) string {
	switch browser {
	case "edge":
		return "Edge"
	case "qq":
		return "QQ"
	}
	return "Chrome"
}

func startExtensionBridge(dataDir string, notifier func(map[string]any)) (*extensionBridge, error) {
	port, token, err := extensionBridgeLoadConfig(dataDir)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		port, err = extensionBridgeFreePort()
		if err != nil {
			return nil, err
		}
		if err := extensionBridgeSaveConfig(dataDir, port, token); err != nil {
			return nil, err
		}
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return nil, errors.New("无法监听扩展桥端口")
		}
	}
	b := &extensionBridge{
		port: port, token: token, clients: map[string]extensionBridgeClient{},
		dataDir: dataDir, notifier: notifier, listener: ln,
		startedAtMS: time.Now().UnixMilli(), done: make(chan struct{}),
	}
	b.refreshInstalledConfig()
	go b.acceptLoop(ln, 0)
	b.log(fmt.Sprintf("bridge started on 127.0.0.1:%d", port))
	go b.reaper()
	return b, nil
}

func (b *extensionBridge) close() {
	b.mu.Lock()
	ln := b.listener
	b.listener = nil
	b.generation++
	select {
	case <-b.done:
	default:
		close(b.done)
	}
	b.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
}

func (b *extensionBridge) acceptLoop(ln net.Listener, generation int64) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		b.mu.Lock()
		current := b.generation
		b.mu.Unlock()
		if current != generation {
			_ = conn.Close()
			return
		}
		go b.serve(conn)
	}
}

func (b *extensionBridge) reaper() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-b.done:
			return
		case <-ticker.C:
			b.reap()
		}
	}
}

func (b *extensionBridge) reap() {
	now := time.Now().UnixMilli()
	changed := false
	b.mu.Lock()
	for id, client := range b.clients {
		if now-client.LastSeenMS > extensionBridgeHeartbeatTimeoutMS {
			delete(b.clients, id)
			changed = true
		}
	}
	b.mu.Unlock()
	if changed {
		b.notify()
	}
}

func (b *extensionBridge) logPath() string { return filepath.Join(b.dataDir, "bridge.log") }

func (b *extensionBridge) log(message string) {
	_ = os.MkdirAll(b.dataDir, 0o700)
	f, err := os.OpenFile(b.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%d %s\n", time.Now().UnixMilli(), message)
}

func (b *extensionBridge) restart() (map[string]any, error) {
	b.log("restart requested")
	b.mu.Lock()
	b.generation++
	generation := b.generation
	old := b.listener
	b.listener = nil
	b.clients = map[string]extensionBridgeClient{}
	port, token := b.port, b.token
	b.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		port, err = extensionBridgeFreePort()
		if err != nil {
			return nil, err
		}
		if err := extensionBridgeSaveConfig(b.dataDir, port, token); err != nil {
			return nil, err
		}
		ln, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return nil, errors.New("无法重新监听扩展桥端口")
		}
	}
	b.mu.Lock()
	b.port = port
	b.listener = ln
	b.mu.Unlock()
	b.refreshInstalledConfig()
	go b.acceptLoop(ln, generation)
	b.log(fmt.Sprintf("bridge restarted on 127.0.0.1:%d", port))
	b.notify()
	return b.statusJSON(), nil
}

func (b *extensionBridge) installDir() string {
	return filepath.Join(b.dataDir, "extensions", extensionBridgeDirName)
}

func extensionBridgeConfigScript(port int, token string) string {
	raw, _ := json.Marshal(map[string]any{"port": port, "token": token, "bridge_version": 1})
	return "// Generated by Yanban. Do not commit or share this file.\nself.YANBAN_BRIDGE = " +
		string(raw) + ";\n"
}

func (b *extensionBridge) refreshInstalledConfig() {
	b.mu.Lock()
	port, token := b.port, b.token
	b.mu.Unlock()
	dir := b.installDir()
	if _, err := os.Stat(dir); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "config.js"),
			[]byte(extensionBridgeConfigScript(port, token)), 0o600)
	}
}

func (b *extensionBridge) notify() {
	if b.notifier != nil {
		b.notifier(b.statusJSON())
	}
}

func (b *extensionBridge) statusJSON() map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now().UnixMilli()
	rows := make([]map[string]any, 0, 3)
	for _, browser := range []string{"chrome", "edge", "qq"} {
		client, ok := b.clients[browser]
		connected := ok && now-client.LastSeenMS <= extensionBridgeHeartbeatTimeoutMS
		row := map[string]any{
			"id": browser, "name": extensionBridgeDisplayName(browser),
			"connected": connected, "tab_title": "", "version": "",
			"last_seen_ms": nil,
		}
		if connected {
			row["tab_title"] = client.TabTitle
			row["version"] = client.Version
			row["last_seen_ms"] = client.LastSeenMS
		}
		rows = append(rows, row)
	}
	return map[string]any{
		"port": b.port, "rows": rows,
		"timeout_ms":    extensionBridgeHeartbeatTimeoutMS,
		"started_at_ms": b.startedAtMS,
		"install_dir":   b.installDir(),
		"log_path":      b.logPath(),
	}
}

func (b *extensionBridge) install() (map[string]any, error) {
	b.mu.Lock()
	port, token := b.port, b.token
	b.mu.Unlock()
	dir := b.installDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.New("无法创建扩展安装目录")
	}
	files := []struct {
		name string
		body []byte
	}{
		{"manifest.json", extensionBridgeManifest},
		{"background.js", extensionBridgeBackground},
		{"README.md", extensionBridgeReadme},
		{"config.js", []byte(extensionBridgeConfigScript(port, token))},
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.body, 0o600); err != nil {
			return nil, fmt.Errorf("写入扩展 %s 失败", f.name)
		}
	}
	return map[string]any{
		"path": dir, "port": port,
		"files": []string{"manifest.json", "background.js", "config.js", "README.md"},
		"steps": []string{
			"打开 Chrome / Edge / QQ 浏览器的扩展管理页并开启「开发者模式」",
			"选择「加载已解压的扩展程序」，指向上方安装路径",
			"扩展启动后会连接本机桥并发送心跳，状态显示「已连接」才表示安装成功",
		},
	}, nil
}

// --- WebSocket 服务端（回环；帧解析与 wails_browser_ego 的客户端互补，
// 服务端帧不掩码） ---

type extensionBridgeWS struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func (ws *extensionBridgeWS) writeText(text string) error {
	return ws.writeFrame(1, []byte(text))
}

func (ws *extensionBridgeWS) writeFrame(op byte, payload []byte) error {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	hdr := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n < 65536:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(n))
		hdr = append(hdr, buf[:]...)
	}
	if _, err := ws.conn.Write(hdr); err != nil {
		return err
	}
	_, err := ws.conn.Write(payload)
	return err
}

func (ws *extensionBridgeWS) readText() (string, error) {
	var out []byte
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(ws.br, h); err != nil {
			return "", err
		}
		fin := h[0]&0x80 != 0
		op := h[0] & 0x0f
		masked := h[1]&0x80 != 0
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			buf := make([]byte, 2)
			if _, err := io.ReadFull(ws.br, buf); err != nil {
				return "", err
			}
			n = uint64(binary.BigEndian.Uint16(buf))
		case 127:
			buf := make([]byte, 8)
			if _, err := io.ReadFull(ws.br, buf); err != nil {
				return "", err
			}
			n = binary.BigEndian.Uint64(buf)
		}
		if n > 1<<20 {
			return "", errors.New("ws frame too large")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(ws.br, mask[:]); err != nil {
				return "", err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(ws.br, payload); err != nil {
			return "", err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case 9: // ping -> pong
			_ = ws.writeFrame(10, payload)
			continue
		case 8:
			return "", io.EOF
		case 1, 2, 0:
			out = append(out, payload...)
			if fin {
				return string(out), nil
			}
		}
	}
}

func extensionBridgeTruncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) > max {
		return string([]rune(s)[:max])
	}
	return s
}

func (b *extensionBridge) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(conn)
	requestLine, err := br.ReadString('\n')
	if err != nil {
		return
	}
	headers := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		if line == "\r\n" || line == "\n" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			headers[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	respond := func(status, body string) {
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
			status, len(body), body)
	}
	parts := strings.Fields(requestLine)
	if len(parts) < 2 {
		respond("400 Bad Request", `{"error":"bad request"}`)
		return
	}
	path, query, _ := strings.Cut(parts[1], "?")
	supplied := ""
	for _, pair := range strings.Split(query, "&") {
		if k, v, ok := strings.Cut(pair, "="); ok && k == "token" {
			supplied = v
		}
	}
	b.mu.Lock()
	expected := b.token
	b.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(supplied), []byte(expected)) != 1 {
		respond("401 Unauthorized", `{"error":"invalid token"}`)
		return
	}
	if !strings.HasPrefix(path, "/bridge") {
		respond("404 Not Found", `{"error":"unknown path"}`)
		return
	}
	key := headers["sec-websocket-key"]
	if key == "" {
		respond("400 Bad Request", `{"error":"missing websocket key"}`)
		return
	}
	_, _ = fmt.Fprintf(conn,
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		wsAccept(key))
	_ = conn.SetDeadline(time.Time{})
	ws := &extensionBridgeWS{conn: conn, br: br}
	connection, err := extensionBridgeRandomHex(8)
	if err != nil {
		return
	}
	for {
		text, err := ws.readText()
		if err != nil {
			break
		}
		var message struct {
			Type      string `json:"type"`
			Browser   string `json:"browser"`
			UserAgent string `json:"user_agent"`
			Version   string `json:"version"`
			TabTitle  string `json:"tab_title"`
		}
		if json.Unmarshal([]byte(text), &message) != nil {
			continue
		}
		browser := extensionBridgeNormalizeBrowser(message.Browser)
		if browser == "" {
			browser = extensionBridgeNormalizeBrowser(message.UserAgent)
		}
		if browser == "" {
			continue
		}
		view := extensionBridgeClient{
			Browser:    browser,
			Version:    extensionBridgeTruncateRunes(message.Version, 40),
			TabTitle:   extensionBridgeTruncateRunes(message.TabTitle, 200),
			LastSeenMS: time.Now().UnixMilli(),
			connection: connection,
		}
		b.mu.Lock()
		_, existed := b.clients[browser]
		b.clients[browser] = view
		b.mu.Unlock()
		if !existed {
			b.log("client connected: " + browser)
		}
		b.notify()
		if message.Type == "hello" {
			_ = ws.writeText(`{"type":"welcome","bridge":"yanban-browser-bridge","version":1}`)
		}
	}
	b.mu.Lock()
	for browser, client := range b.clients {
		if client.connection == connection {
			delete(b.clients, browser)
			b.log("client disconnected: " + browser)
		}
	}
	b.mu.Unlock()
	b.notify()
	_ = ws.writeFrame(8, nil)
}

// --- 外部浏览器启动（Rust browser_ipc launch_external_browser 等价，
// 无黑框：hiddenCommand） ---

func extensionBridgePageURL(browser string) string {
	switch browser {
	case "edge":
		return "edge://extensions/"
	case "qq":
		return "qqbrowser://extensions/"
	}
	return "chrome://extensions/"
}

func extensionBridgeBrowserExe(browser string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	candidates := map[string][]string{
		"chrome": {
			filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		},
		"edge": {
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		},
		"qq": {
			filepath.Join(os.Getenv("ProgramFiles"), "Tencent", "QQBrowser", "QQBrowser.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Tencent", "QQBrowser", "QQBrowser.exe"),
		},
	}
	for _, path := range candidates[browser] {
		if path != "" {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path
			}
		}
	}
	return ""
}

func extensionBridgeLaunchBrowser(browser, rawURL string) (bool, error) {
	exe := extensionBridgeBrowserExe(browser)
	if exe == "" {
		alias := map[string]string{"edge": "msedge", "chrome": "chrome", "qq": "qqbrowser"}[browser]
		if alias == "" || runtime.GOOS != "windows" {
			return false, nil
		}
		out, err := hiddenCommand(context.Background(), "where.exe", alias).Output()
		if err != nil {
			return false, nil
		}
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				if info, err := os.Stat(line); err == nil && !info.IsDir() {
					exe = line
					break
				}
			}
		}
		if exe == "" {
			return false, nil
		}
	}
	cmd := hiddenCommand(context.Background(), exe, rawURL)
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("启动外部浏览器失败：%w", err)
	}
	go func() { _ = cmd.Wait() }()
	return true, nil
}

// --- HTTP 面 ---

type extensionBridgeService struct {
	bridge  *extensionBridge
	dataDir string
}

func (svc *extensionBridgeService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/extension-bridge" {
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
			Action  string `json:"action"`
			Browser string `json:"browser"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		fail := func(err error) {
			w.WriteHeader(http.StatusBadRequest)
			emitChat(w, map[string]any{"ok": false, "error": err.Error()})
		}
		browser := extensionBridgeNormalizeBrowser(req.Browser)
		if browser == "" {
			browser = "chrome"
		}
		switch req.Action {
		case "status", "prepare":
			status := svc.bridge.statusJSON()
			status["ok"] = true
			status["heartbeat_timeout_ms"] = extensionBridgeHeartbeatTimeoutMS
			emitChat(w, status)
		case "install":
			info, err := svc.bridge.install()
			if err != nil {
				fail(err)
				return
			}
			url := extensionBridgePageURL(browser)
			opened, _ := extensionBridgeLaunchBrowser(browser, url)
			info["ok"] = true
			info["opened"] = opened
			info["browser"] = browser
			info["extensions_url"] = url
			info["heartbeat_timeout_ms"] = extensionBridgeHeartbeatTimeoutMS
			emitChat(w, info)
		case "restart":
			status, err := svc.bridge.restart()
			if err != nil {
				fail(err)
				return
			}
			status["ok"] = true
			emitChat(w, status)
		case "open_log":
			path := svc.bridge.logPath()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				fail(errors.New("无法创建扩展桥日志目录"))
				return
			}
			if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
				if err := os.WriteFile(path, nil, 0o600); err != nil {
					fail(errors.New("无法创建扩展桥日志"))
					return
				}
			}
			opened := false
			if runtime.GOOS == "windows" {
				cmd := hiddenCommand(context.Background(), "notepad.exe", path)
				if err := cmd.Start(); err == nil {
					opened = true
					go func() { _ = cmd.Wait() }()
				}
			}
			emitChat(w, map[string]any{"ok": true, "opened": opened, "path": path})
		case "try":
			status := svc.bridge.statusJSON()
			var row map[string]any
			for _, item := range status["rows"].([]map[string]any) {
				if item["id"] == browser {
					row = item
				}
			}
			if row == nil || row["connected"] != true {
				name := extensionBridgeDisplayName(browser)
				fail(fmt.Errorf("%s 扩展尚未连接，无法试用", name))
				return
			}
			name := extensionBridgeDisplayName(browser)
			before, _ := row["tab_title"].(string)
			dir := filepath.Join(svc.dataDir, "extension-trial")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				fail(errors.New("无法创建扩展试用目录"))
				return
			}
			file := filepath.Join(dir, "yanban-extension-trial-"+browser+".html")
			html := "<!doctype html><html><head><meta charset=\"utf-8\"><title>研伴扩展试用 · " +
				name + "</title></head><body style=\"font-family:Microsoft YaHei,sans-serif;padding:36px\">" +
				"<h1>研伴扩展试用</h1><p>这个页面用于验证 " + name +
				"的研伴扩展心跳与当前标签页标题读取。</p></body></html>"
			if err := os.WriteFile(file, []byte(html), 0o600); err != nil {
				fail(errors.New("无法写入扩展试用页面"))
				return
			}
			url := "file:///" + strings.ReplaceAll(file, "\\", "/")
			started, err := extensionBridgeLaunchBrowser(browser, url)
			if err != nil {
				fail(err)
				return
			}
			if !started {
				fail(fmt.Errorf("未找到 %s 浏览器，无法打开试用页面", name))
				return
			}
			begin := time.Now().UnixMilli()
			title := before
			for i := 0; i < 40; i++ {
				time.Sleep(300 * time.Millisecond)
				current := svc.bridge.statusJSON()
				for _, item := range current["rows"].([]map[string]any) {
					if item["id"] != browser || item["connected"] != true {
						continue
					}
					seen, _ := item["last_seen_ms"].(int64)
					currentTitle, _ := item["tab_title"].(string)
					if seen >= begin && currentTitle != "" &&
						(currentTitle != before || strings.Contains(currentTitle, "研伴扩展试用")) {
						title = currentTitle
					}
				}
				if title != before || strings.Contains(title, "研伴扩展试用") {
					break
				}
			}
			if title == "" {
				fail(fmt.Errorf("%s 扩展心跳已连接，但还没有读到当前标签页标题", name))
				return
			}
			emitChat(w, map[string]any{"ok": true, "started": true, "browser": browser,
				"browser_name": name, "url": url, "title": title,
				"port": status["port"], "heartbeat_timeout_ms": extensionBridgeHeartbeatTimeoutMS})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
