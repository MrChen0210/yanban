package main

// 合并说明（1.3.25）：本地 1.3.24 内置浏览器 Space（ego 式 CDP，
// /migration/browser 面板 + yanban_browser_* MCP 工具），与服务器批次的
// Bing 搜索/读页后端（wails_browser.go，browser_search/read_page）并存。

// 内置浏览器（ego-lite 机制，MIT 上游 citrolabs/ego-lite 与其 Linux/Windows
// 移植 opencue/agenticbrowser 的公开文档为据，本文件为独立实现，未复制代码）：
//
//   - 不靠截图：页面 Snapshot 把 DOM 压成结构化文本，可交互元素带 @N 引用，
//     AI/模型按 @N（或 role+name、CSS）定位点击/输入。
//   - 独立 Space：每个 Space 是同一 Chromium 里的独立窗口 + 自有标签集，
//     多个助理可并行，互不抢标签；主人可随时接管（agent 调用被拒并带
//     错误码）或停止（关标签、销毁隔离上下文）。
//   - 共享登录态：默认所有 Space 共用研伴自己的浏览器 profile（主人只需在
//     任一 Space 里登录一次，cookie/localStorage 实时共享）。隔离模式用
//     Target.createBrowserContext 建独立 cookie 罐，再把默认罐 cookie
//     播种进去（agenticbrowser 实测机制）：登录态是创建时的副本，之后互不
//     回流，localStorage/IndexedDB 不随播种带过去——如实标注，不假装全带。
//   - 驱动方式：CDP（Chrome DevTools Protocol）连本机 Edge/Chrome，
//     profile 在研伴状态目录 browser-profile/，不碰主人日常浏览器 profile。
//     页面在 Space 自己的窗口里真打开；研伴右侧面板负责 Space/标签/
//     Snapshot/接管停止。Wails 无子 WebView 嵌入 API，故不做假嵌入。
//
// 入口：面板走 /migration/browser（主人操作）；AI/助理走本地 MCP
// yanban_browser_* 工具（本地 MCP 开启后可用，接管期间被拒）。

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- errors with stable codes (ego 风格 error_code) ----------

type browserError struct{ Code, Msg string }

func (e *browserError) Error() string { return e.Msg + " (" + e.Code + ")" }

func bErr(code, format string, args ...any) error {
	return &browserError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

var (
	errBrowserUnavailable = func(m string) error { return bErr("YB_BROWSER_UNAVAILABLE", "%s", m) }
	errSpaceNotFound      = func(id string) error { return bErr("YB_BROWSER_SPACE_NOT_FOUND", "Space 不存在：%s", id) }
	errUserInControl      = func(name string) error {
		return bErr("YB_BROWSER_USER_IN_CONTROL", "主人已接管 Space「%s」，智能体操作已暂停，交还后才能继续", name)
	}
	errSpaceStopped = func(name string) error { return bErr("YB_BROWSER_SPACE_STOPPED", "Space「%s」已停止", name) }
)

// ---------- minimal WebSocket client (CDP only, stdlib) ----------

type wsConn struct {
	c  net.Conn
	br *bufio.Reader
	mu sync.Mutex
}

func wsDial(rawURL string) (*wsConn, error) {
	u, e := url.Parse(rawURL)
	if e != nil || u.Scheme != "ws" {
		return nil, fmt.Errorf("bad ws url")
	}
	host := u.Host
	if _, _, e := net.SplitHostPort(host); e != nil {
		host = net.JoinHostPort(host, "80")
	}
	conn, e := net.DialTimeout("tcp", host, 5*time.Second)
	if e != nil {
		return nil, e
	}
	keyB := make([]byte, 16)
	_, _ = rand.Read(keyB)
	key := base64.StdEncoding.EncodeToString(keyB)
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	req := "GET " + path + " HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, e := io.WriteString(conn, req); e != nil {
		conn.Close()
		return nil, e
	}
	br := bufio.NewReader(conn)
	status, e := br.ReadString('\n')
	if e != nil || !strings.Contains(status, "101") {
		conn.Close()
		return nil, fmt.Errorf("websocket upgrade failed: %s", strings.TrimSpace(status))
	}
	expect := wsAccept(key)
	ok := false
	for {
		line, e := br.ReadString('\n')
		if e != nil {
			conn.Close()
			return nil, e
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-accept:") &&
			strings.TrimSpace(line[len("sec-websocket-accept:"):]) == expect {
			ok = true
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if !ok {
		conn.Close()
		return nil, fmt.Errorf("websocket accept mismatch")
	}
	_ = conn.SetDeadline(time.Time{})
	return &wsConn{c: conn, br: br}, nil
}

func wsAccept(key string) string {
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func (w *wsConn) writeFrame(op byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var hdr []byte
	hdr = append(hdr, 0x80|op)
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(n))
		hdr = append(hdr, b[:]...)
	}
	hdr = append(hdr, mask...)
	body := make([]byte, len(payload))
	for i, b := range payload {
		body[i] = b ^ mask[i%4]
	}
	if _, e := w.c.Write(hdr); e != nil {
		return e
	}
	_, e := w.c.Write(body)
	return e
}

func (w *wsConn) readMessage() ([]byte, error) {
	var out []byte
	for {
		h := make([]byte, 2)
		if _, e := io.ReadFull(w.br, h); e != nil {
			return nil, e
		}
		fin := h[0]&0x80 != 0
		op := h[0] & 0x0f
		masked := h[1]&0x80 != 0
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			b := make([]byte, 2)
			if _, e := io.ReadFull(w.br, b); e != nil {
				return nil, e
			}
			n = uint64(binary.BigEndian.Uint16(b))
		case 127:
			b := make([]byte, 8)
			if _, e := io.ReadFull(w.br, b); e != nil {
				return nil, e
			}
			n = binary.BigEndian.Uint64(b)
		}
		if n > 64<<20 {
			return nil, fmt.Errorf("ws frame too large")
		}
		var mask [4]byte
		if masked {
			if _, e := io.ReadFull(w.br, mask[:]); e != nil {
				return nil, e
			}
		}
		payload := make([]byte, n)
		if _, e := io.ReadFull(w.br, payload); e != nil {
			return nil, e
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch op {
		case 9: // ping -> pong
			_ = w.writeFrame(10, payload)
			continue
		case 8:
			return nil, io.EOF
		case 1, 2, 0:
			out = append(out, payload...)
			if fin {
				return out, nil
			}
		}
	}
}

func (w *wsConn) close() { _ = w.c.Close() }

// ---------- CDP client ----------

type cdpClient struct {
	ws      *wsConn
	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpReply
	events  []cdpEvent
	evMu    sync.Mutex
	evCond  *sync.Cond
	closed  bool
}

type cdpReply struct {
	result json.RawMessage
	err    error
}

type cdpEvent struct {
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
}

func newCDPClient(ws *wsConn) *cdpClient {
	c := &cdpClient{ws: ws, pending: map[int]chan cdpReply{}}
	c.evCond = sync.NewCond(&c.evMu)
	go c.readLoop()
	return c
}

func (c *cdpClient) readLoop() {
	for {
		raw, e := c.ws.readMessage()
		if e != nil {
			c.mu.Lock()
			c.closed = true
			for id, ch := range c.pending {
				ch <- cdpReply{err: fmt.Errorf("浏览器连接已断开")}
				delete(c.pending, id)
			}
			c.mu.Unlock()
			c.evMu.Lock()
			c.evCond.Broadcast()
			c.evMu.Unlock()
			return
		}
		var msg struct {
			ID        int             `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch := c.pending[msg.ID]
			delete(c.pending, msg.ID)
			c.mu.Unlock()
			if ch != nil {
				if msg.Error != nil {
					ch <- cdpReply{err: fmt.Errorf("%s", msg.Error.Message)}
				} else {
					ch <- cdpReply{result: msg.Result}
				}
			}
			continue
		}
		if msg.Method != "" {
			c.evMu.Lock()
			c.events = append(c.events, cdpEvent{Method: msg.Method, SessionID: msg.SessionID, Params: msg.Params})
			if len(c.events) > 512 {
				c.events = c.events[len(c.events)-512:]
			}
			c.evCond.Broadcast()
			c.evMu.Unlock()
		}
	}
}

// call sends one CDP command; sessionID "" = browser level.
func (c *cdpClient) call(ctx context.Context, sessionID, method string, params any, out any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errBrowserUnavailable("浏览器未运行或连接已断开")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	payload := map[string]any{"id": id, "method": method}
	if sessionID != "" {
		payload["sessionId"] = sessionID
	}
	if params != nil {
		payload["params"] = params
	}
	raw, _ := json.Marshal(payload)
	if e := c.ws.writeFrame(1, raw); e != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return errBrowserUnavailable("浏览器连接已断开：" + e.Error())
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return r.err
		}
		if out != nil && len(r.result) > 0 {
			return json.Unmarshal(r.result, out)
		}
		return nil
	}
}

// waitEvent waits for a CDP event on a session (e.g. Page.loadEventFired).
func (c *cdpClient) waitEvent(ctx context.Context, sessionID, method string) bool {
	deadline, has := ctx.Deadline()
	for {
		c.evMu.Lock()
		for i, ev := range c.events {
			if ev.Method == method && (sessionID == "" || ev.SessionID == sessionID) {
				c.events = append(c.events[:i], c.events[i+1:]...)
				c.evMu.Unlock()
				return true
			}
		}
		if has && time.Now().After(deadline) {
			c.evMu.Unlock()
			return false
		}
		done := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
			c.evMu.Lock()
			c.evCond.Broadcast()
			c.evMu.Unlock()
			close(done)
		}()
		c.evCond.Wait()
		c.evMu.Unlock()
		<-done
		if ctx.Err() != nil {
			return false
		}
	}
}

// ---------- browser service / Spaces ----------

type browserSpace struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Owner       string   `json:"owner"` // agent | user
	State       string   `json:"state"` // agent | user-control | stopped
	Isolated    bool     `json:"isolated"`
	Targets     []string `json:"-"`
	Active      string   `json:"-"`
	WindowID    int      `json:"-"`
	ContextID   string   `json:"-"`
	CreatedAtMs int64    `json:"created_at_ms"`
}

type browserTab struct {
	TargetID string `json:"target_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Active   bool   `json:"active"`
}

type browserService struct {
	dir     string // state dir; profile = dir/browser-profile
	mu      sync.Mutex
	cdp     *cdpClient
	cmd     *exec.Cmd
	exe     string
	spaces  map[string]*browserSpace
	order   []string
	session map[string]string // targetID -> sessionID
	seq     int
	// test hooks
	findExe func() (string, error)
}

func newBrowserService(dir string) *browserService {
	return &browserService{dir: dir, spaces: map[string]*browserSpace{}, session: map[string]string{}}
}

func (s *browserService) profileDir() string { return filepath.Join(s.dir, "browser-profile") }

func findBrowserExe() (string, error) {
	if v := strings.TrimSpace(os.Getenv("YANBAN_BROWSER_EXE")); v != "" {
		if _, e := os.Stat(v); e == nil {
			return v, nil
		}
		return "", errBrowserUnavailable("YANBAN_BROWSER_EXE 指向的文件不存在：" + v)
	}
	var candidates []string
	if runtime.GOOS == "windows" {
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
			if base == "" {
				continue
			}
			candidates = append(candidates,
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
			)
		}
	} else {
		candidates = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "microsoft-edge-stable"}
	}
	for _, c := range candidates {
		if filepath.IsAbs(c) {
			if _, e := os.Stat(c); e == nil {
				return c, nil
			}
		} else if p, e := exec.LookPath(c); e == nil {
			return p, nil
		}
	}
	return "", errBrowserUnavailable("没找到 Edge/Chrome，内置浏览器需要本机装有 Microsoft Edge 或 Google Chrome")
}

// ensureBrowser connects to (or launches) the shared Chromium.
func (s *browserService) ensureBrowser(ctx context.Context) (*cdpClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cdp != nil && !s.cdp.closed {
		return s.cdp, nil
	}
	s.cdp = nil
	s.session = map[string]string{}
	// Reuse a still-running browser from a previous研伴 run (same profile,
	// login state intact) when its DevTools port answers.
	if cdp, e := s.connectExisting(); e == nil {
		s.cdp = cdp
		return cdp, nil
	}
	find := s.findExe
	if find == nil {
		find = findBrowserExe
	}
	exe, e := find()
	if e != nil {
		return nil, e
	}
	profile := s.profileDir()
	if e := os.MkdirAll(profile, 0700); e != nil {
		return nil, errBrowserUnavailable("浏览器 profile 目录建不了：" + e.Error())
	}
	_ = os.Remove(filepath.Join(profile, "DevToolsActivePort"))
	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + profile,
		"--no-first-run", "--no-default-browser-check",
		"--disable-features=Translate,MediaRouter",
		"about:blank",
	}
	if os.Getenv("YANBAN_BROWSER_HEADLESS") == "1" {
		args = append([]string{"--headless=new", "--disable-gpu"}, args...)
	}
	if os.Getenv("YANBAN_BROWSER_NO_SANDBOX") == "1" {
		args = append([]string{"--no-sandbox", "--disable-dev-shm-usage"}, args...)
	}
	cmd := hiddenCommand(context.Background(), exe, args...)
	if e := cmd.Start(); e != nil {
		return nil, errBrowserUnavailable("浏览器启动失败：" + e.Error())
	}
	s.cmd, s.exe = cmd, exe
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cdp, e := s.connectExisting(); e == nil {
			s.cdp = cdp
			return cdp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		time.Sleep(150 * time.Millisecond)
	}
	return nil, errBrowserUnavailable("浏览器已启动但 DevTools 端口一直没就绪")
}

func (s *browserService) connectExisting() (*cdpClient, error) {
	raw, e := os.ReadFile(filepath.Join(s.profileDir(), "DevToolsActivePort"))
	if e != nil {
		return nil, e
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 {
		return nil, fmt.Errorf("bad DevToolsActivePort")
	}
	port, e := strconv.Atoi(strings.TrimSpace(lines[0]))
	if e != nil {
		return nil, e
	}
	ws, e := wsDial("ws://127.0.0.1:" + strconv.Itoa(port) + strings.TrimSpace(lines[1]))
	if e != nil {
		return nil, e
	}
	cdp := newCDPClient(ws)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var ver struct {
		Product string `json:"product"`
	}
	if e := cdp.call(ctx, "", "Browser.getVersion", nil, &ver); e != nil {
		ws.close()
		return nil, e
	}
	s.exe = ver.Product
	return cdp, nil
}

func (s *browserService) space(id string) (*browserSpace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.spaces[id]
	if sp == nil {
		// allow lookup by name (agent convenience)
		for _, oid := range s.order {
			if s.spaces[oid].Name == id && s.spaces[oid].State != "stopped" {
				sp = s.spaces[oid]
				break
			}
		}
	}
	if sp == nil {
		return nil, errSpaceNotFound(id)
	}
	return sp, nil
}

const browserSharedSpaceName = "研伴浏览器"

// sharedSpace 解析单一共享浏览器 Space：优先名为「研伴浏览器」的非隔离 Space，
// 其次任意非隔离且未停止的 Space；都没有时创建共享（非隔离）的「研伴浏览器」。
func (s *browserService) sharedSpace(ctx context.Context) (*browserSpace, error) {
	s.mu.Lock()
	var named, anyShared *browserSpace
	for _, id := range s.order {
		sp := s.spaces[id]
		if sp == nil || sp.Isolated || sp.State == "stopped" {
			continue
		}
		if sp.Name == browserSharedSpaceName {
			named = sp
			break
		}
		if anyShared == nil {
			anyShared = sp
		}
	}
	s.mu.Unlock()
	if named != nil {
		return named, nil
	}
	if anyShared != nil {
		return anyShared, nil
	}
	sp, e := s.createSpace(ctx, browserSharedSpaceName, "", "agent", false)
	if e != nil {
		return nil, e
	}
	return sp, nil
}

// guard enforces takeover/stop for agent actors; the owner (panel) passes.
func guardSpace(sp *browserSpace, actor string) error {
	if sp.State == "stopped" {
		return errSpaceStopped(sp.Name)
	}
	if actor == "agent" && sp.State == "user-control" {
		return errUserInControl(sp.Name)
	}
	return nil
}

type cookieParam struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain,omitempty"`
	Path     string  `json:"path,omitempty"`
	Secure   bool    `json:"secure,omitempty"`
	HTTPOnly bool    `json:"httpOnly,omitempty"`
	SameSite string  `json:"sameSite,omitempty"`
	Expires  float64 `json:"expires,omitempty"`
}

// createSpace opens a new Space window. isolated=true seeds a fresh browser
// context with the shared jar's cookies (copy at creation, no write-back).
func (s *browserService) createSpace(ctx context.Context, name, rawURL, owner string, isolated bool) (*browserSpace, error) {
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return nil, e
	}
	if strings.TrimSpace(name) == "" {
		s.mu.Lock()
		s.seq++
		name = "Space " + strconv.Itoa(s.seq)
		s.mu.Unlock()
	}
	if owner != "user" {
		owner = "agent"
	}
	sp := &browserSpace{Name: name, Owner: owner, State: "agent", Isolated: isolated, CreatedAtMs: time.Now().UnixMilli()}
	idB := make([]byte, 6)
	_, _ = rand.Read(idB)
	sp.ID = "space-" + hex.EncodeToString(idB)

	params := map[string]any{"url": normalizeBrowserURL(rawURL), "newWindow": true}
	if isolated {
		var created struct {
			BrowserContextID string `json:"browserContextId"`
		}
		if e := cdp.call(ctx, "", "Target.createBrowserContext", map[string]any{}, &created); e != nil {
			return nil, errBrowserUnavailable("隔离 Space 创建失败：" + e.Error())
		}
		sp.ContextID = created.BrowserContextID
		// Seed login cookies from the shared jar.
		var jar struct {
			Cookies []cookieParam `json:"cookies"`
		}
		if e := cdp.call(ctx, "", "Storage.getCookies", map[string]any{}, &jar); e == nil && len(jar.Cookies) > 0 {
			seed := jar.Cookies
			for i := range seed {
				if seed[i].Expires < 0 {
					seed[i].Expires = 0
				}
			}
			_ = cdp.call(ctx, "", "Storage.setCookies", map[string]any{
				"browserContextId": sp.ContextID, "cookies": seed,
			}, nil)
		}
		params["browserContextId"] = sp.ContextID
	}
	var target struct {
		TargetID string `json:"targetId"`
	}
	if e := cdp.call(ctx, "", "Target.createTarget", params, &target); e != nil {
		if sp.ContextID != "" {
			_ = cdp.call(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": sp.ContextID}, nil)
		}
		return nil, errBrowserUnavailable("Space 窗口打开失败：" + e.Error())
	}
	sp.Targets = []string{target.TargetID}
	sp.Active = target.TargetID
	var win struct {
		WindowID int `json:"windowId"`
	}
	if e := cdp.call(ctx, "", "Browser.getWindowForTarget", map[string]any{"targetId": target.TargetID}, &win); e == nil {
		sp.WindowID = win.WindowID
	}
	s.mu.Lock()
	s.spaces[sp.ID] = sp
	s.order = append(s.order, sp.ID)
	s.mu.Unlock()
	if rawURL != "" {
		_ = s.waitLoad(ctx, sp, 15*time.Second)
	}
	return sp, nil
}

func normalizeBrowserURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "about:blank"
	}
	if strings.HasPrefix(v, "about:") || strings.HasPrefix(v, "data:") {
		return v
	}
	if !strings.Contains(v, "://") {
		if (strings.Contains(v, ".") || strings.HasPrefix(v, "localhost")) && !strings.Contains(v, " ") {
			return "https://" + v
		}
		return "https://www.bing.com/search?q=" + url.QueryEscape(v)
	}
	return v
}

// attach returns (creating if needed) the flat session for a target.
func (s *browserService) attach(ctx context.Context, cdp *cdpClient, targetID string) (string, error) {
	s.mu.Lock()
	sid := s.session[targetID]
	s.mu.Unlock()
	if sid != "" {
		return sid, nil
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if e := cdp.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, &att); e != nil {
		return "", e
	}
	_ = cdp.call(ctx, att.SessionID, "Page.enable", nil, nil)
	_ = cdp.call(ctx, att.SessionID, "Runtime.enable", nil, nil)
	s.mu.Lock()
	s.session[targetID] = att.SessionID
	s.mu.Unlock()
	return att.SessionID, nil
}

func (s *browserService) activeSession(ctx context.Context, sp *browserSpace) (*cdpClient, string, error) {
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return nil, "", e
	}
	if sp.Active == "" {
		return nil, "", errBrowserUnavailable("Space「" + sp.Name + "」没有打开的标签页")
	}
	sid, e := s.attach(ctx, cdp, sp.Active)
	return cdp, sid, e
}

// evaluate runs JS in the active tab and returns the JSON value.
func (s *browserService) evaluate(ctx context.Context, sp *browserSpace, expr string) (json.RawMessage, error) {
	cdp, sid, e := s.activeSession(ctx, sp)
	if e != nil {
		return nil, e
	}
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	e = cdp.call(ctx, sid, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
	}, &res)
	if e != nil {
		return nil, e
	}
	if res.ExceptionDetails != nil {
		msg := res.ExceptionDetails.Text
		if res.ExceptionDetails.Exception != nil && res.ExceptionDetails.Exception.Description != "" {
			msg = res.ExceptionDetails.Exception.Description
		}
		return nil, bErr("YB_BROWSER_EVAL", "%s", firstLine(msg))
	}
	return res.Result.Value, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (s *browserService) waitLoad(ctx context.Context, sp *browserSpace, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, e := s.evaluate(ctx, sp, "document.readyState")
		if e == nil && string(raw) == `"complete"` {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(120 * time.Millisecond):
		}
	}
	return nil // slow page: snapshot still works, don't hard-fail
}

// tabs refreshes target info, prunes closed tabs, adopts page-opened tabs
// that landed in this Space's window.
func (s *browserService) tabs(ctx context.Context, sp *browserSpace) []browserTab {
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return nil
	}
	var res struct {
		TargetInfos []struct {
			TargetID         string `json:"targetId"`
			Type             string `json:"type"`
			Title            string `json:"title"`
			URL              string `json:"url"`
			BrowserContextID string `json:"browserContextId"`
		} `json:"targetInfos"`
	}
	if e := cdp.call(ctx, "", "Target.getTargets", nil, &res); e != nil {
		return nil
	}
	byID := map[string]int{}
	for i, t := range res.TargetInfos {
		byID[t.TargetID] = i
	}
	s.mu.Lock()
	owned := map[string]bool{}
	for _, sp2 := range s.spaces {
		for _, t := range sp2.Targets {
			owned[t] = true
		}
	}
	kept := sp.Targets[:0]
	for _, t := range sp.Targets {
		if _, ok := byID[t]; ok {
			kept = append(kept, t)
		} else {
			delete(s.session, t)
		}
	}
	sp.Targets = kept
	s.mu.Unlock()
	// Adopt unowned page targets in this window / isolated context.
	for _, t := range res.TargetInfos {
		if t.Type != "page" || owned[t.TargetID] {
			continue
		}
		adopt := false
		if sp.Isolated && t.BrowserContextID == sp.ContextID {
			adopt = true
		} else if !sp.Isolated && sp.WindowID != 0 {
			var win struct {
				WindowID int `json:"windowId"`
			}
			if e := cdp.call(ctx, "", "Browser.getWindowForTarget", map[string]any{"targetId": t.TargetID}, &win); e == nil && win.WindowID == sp.WindowID {
				adopt = true
			}
		}
		if adopt {
			s.mu.Lock()
			sp.Targets = append(sp.Targets, t.TargetID)
			s.mu.Unlock()
			owned[t.TargetID] = true
		}
	}
	s.mu.Lock()
	if sp.Active == "" || byID[sp.Active] == 0 && len(sp.Targets) > 0 {
		found := false
		for _, t := range sp.Targets {
			if t == sp.Active {
				found = true
			}
		}
		if !found && len(sp.Targets) > 0 {
			sp.Active = sp.Targets[len(sp.Targets)-1]
		}
	}
	targets := append([]string{}, sp.Targets...)
	active := sp.Active
	s.mu.Unlock()
	out := []browserTab{}
	for _, t := range targets {
		info := res.TargetInfos[byID[t]]
		out = append(out, browserTab{TargetID: t, Title: info.Title, URL: info.URL, Active: t == active})
	}
	return out
}

func (s *browserService) listSpaces(ctx context.Context) []map[string]any {
	s.mu.Lock()
	ids := append([]string{}, s.order...)
	s.mu.Unlock()
	out := []map[string]any{}
	for _, id := range ids {
		sp := s.spaces[id]
		if sp == nil {
			continue
		}
		row := map[string]any{
			"id": sp.ID, "name": sp.Name, "owner": sp.Owner, "state": sp.State,
			"isolated": sp.Isolated, "created_at_ms": sp.CreatedAtMs,
			"login": map[bool]string{true: "隔离罐（创建时播种登录 cookie，之后互不回流）", false: "共享登录态（实时）"}[sp.Isolated],
		}
		if sp.State != "stopped" {
			row["tabs"] = s.tabs(ctx, sp)
		} else {
			row["tabs"] = []browserTab{}
		}
		out = append(out, row)
	}
	return out
}

func (s *browserService) navigate(ctx context.Context, sp *browserSpace, actor, rawURL string) error {
	if e := guardSpace(sp, actor); e != nil {
		return e
	}
	cdp, sid, e := s.activeSession(ctx, sp)
	if e != nil {
		return e
	}
	var res struct {
		ErrorText string `json:"errorText"`
	}
	if e := cdp.call(ctx, sid, "Page.navigate", map[string]any{"url": normalizeBrowserURL(rawURL)}, &res); e != nil {
		return e
	}
	if res.ErrorText != "" && !strings.Contains(res.ErrorText, "ERR_ABORTED") {
		return bErr("YB_BROWSER_NAVIGATE", "打开失败：%s", res.ErrorText)
	}
	return s.waitLoad(ctx, sp, 20*time.Second)
}

func (s *browserService) newTab(ctx context.Context, sp *browserSpace, actor, rawURL string) error {
	if e := guardSpace(sp, actor); e != nil {
		return e
	}
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return e
	}
	params := map[string]any{"url": normalizeBrowserURL(rawURL)}
	if sp.Isolated {
		params["browserContextId"] = sp.ContextID
	}
	var target struct {
		TargetID string `json:"targetId"`
	}
	if e := cdp.call(ctx, "", "Target.createTarget", params, &target); e != nil {
		return e
	}
	s.mu.Lock()
	sp.Targets = append(sp.Targets, target.TargetID)
	sp.Active = target.TargetID
	s.mu.Unlock()
	_ = cdp.call(ctx, "", "Target.activateTarget", map[string]any{"targetId": target.TargetID}, nil)
	if rawURL != "" {
		_ = s.waitLoad(ctx, sp, 15*time.Second)
	}
	return nil
}

func (s *browserService) selectTab(ctx context.Context, sp *browserSpace, actor, targetID string) error {
	if e := guardSpace(sp, actor); e != nil {
		return e
	}
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return e
	}
	s.mu.Lock()
	found := false
	for _, t := range sp.Targets {
		if t == targetID {
			found = true
		}
	}
	if found {
		sp.Active = targetID
	}
	s.mu.Unlock()
	if !found {
		return bErr("YB_BROWSER_TAB_NOT_FOUND", "这个标签不属于 Space「%s」", sp.Name)
	}
	return cdp.call(ctx, "", "Target.activateTarget", map[string]any{"targetId": targetID}, nil)
}

func (s *browserService) closeTab(ctx context.Context, sp *browserSpace, actor, targetID string) error {
	if e := guardSpace(sp, actor); e != nil {
		return e
	}
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return e
	}
	s.mu.Lock()
	kept := sp.Targets[:0]
	for _, t := range sp.Targets {
		if t != targetID {
			kept = append(kept, t)
		}
	}
	sp.Targets = kept
	delete(s.session, targetID)
	if sp.Active == targetID {
		sp.Active = ""
		if len(kept) > 0 {
			sp.Active = kept[len(kept)-1]
		}
	}
	s.mu.Unlock()
	return cdp.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": targetID}, nil)
}

// takeover: owner grabs the Space; agent calls are rejected until resume.
func (s *browserService) takeover(ctx context.Context, sp *browserSpace) error {
	if sp.State == "stopped" {
		return errSpaceStopped(sp.Name)
	}
	s.mu.Lock()
	sp.State = "user-control"
	sp.Owner = "user"
	s.mu.Unlock()
	if cdp, e := s.ensureBrowser(ctx); e == nil && sp.Active != "" {
		_ = cdp.call(ctx, "", "Target.activateTarget", map[string]any{"targetId": sp.Active}, nil)
		if sid, e := s.attach(ctx, cdp, sp.Active); e == nil {
			_ = cdp.call(ctx, sid, "Page.bringToFront", nil, nil)
		}
	}
	return nil
}

func (s *browserService) resume(sp *browserSpace) error {
	if sp.State == "stopped" {
		return errSpaceStopped(sp.Name)
	}
	s.mu.Lock()
	sp.State = "agent"
	sp.Owner = "agent"
	s.mu.Unlock()
	return nil
}

// stopSpace closes the Space's tabs and disposes its isolated context.
func (s *browserService) stopSpace(ctx context.Context, sp *browserSpace) error {
	s.mu.Lock()
	targets := append([]string{}, sp.Targets...)
	sp.State = "stopped"
	sp.Targets = nil
	sp.Active = ""
	for _, t := range targets {
		delete(s.session, t)
	}
	s.mu.Unlock()
	cdp, e := s.ensureBrowser(ctx)
	if e != nil {
		return nil // browser already gone; space is stopped regardless
	}
	for _, t := range targets {
		_ = cdp.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t}, nil)
	}
	if sp.ContextID != "" {
		_ = cdp.call(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": sp.ContextID}, nil)
	}
	return nil
}

func (s *browserService) shutdown(ctx context.Context) {
	s.mu.Lock()
	cdp := s.cdp
	s.cdp = nil
	for _, sp := range s.spaces {
		sp.State = "stopped"
		sp.Targets = nil
		sp.Active = ""
	}
	s.session = map[string]string{}
	s.mu.Unlock()
	if cdp != nil && !cdp.closed {
		_ = cdp.call(ctx, "", "Browser.close", nil, nil)
		cdp.ws.close()
	}
}

// ---------- Snapshot ----------

// snapshotJS walks the DOM (incl. open shadow roots and same-origin iframes),
// assigns @N refs to interactive elements, and returns structured text.
// Cross-origin iframes are marked, not pierced (no fake content).
const snapshotJS = `(function(opts){
  opts = opts || {};
  var maxLen = opts.maxLength || 12000;
  var refs = new Map(); var lines = []; var n = 0;
  function clean(s){ return String(s||'').replace(/\s+/g,' ').trim(); }
  function visible(el){
    try{ var r = el.getBoundingClientRect(); if(r.width===0 && r.height===0) return false;
      var st = getComputedStyle(el); return st.visibility!=='hidden' && st.display!=='none';
    }catch(e){ return false; }
  }
  function roleOf(el){
    var r = el.getAttribute && el.getAttribute('role'); if(r) return r;
    var t = el.tagName.toLowerCase();
    if(t==='a' && el.hasAttribute('href')) return 'link';
    if(t==='button') return 'button';
    if(t==='input'){ var ty=(el.type||'text').toLowerCase();
      if(ty==='checkbox') return 'checkbox'; if(ty==='radio') return 'radio';
      if(ty==='submit'||ty==='button') return 'button'; return 'textbox'; }
    if(t==='textarea') return 'textbox';
    if(t==='select') return 'combobox';
    if(/^h[1-6]$/.test(t)) return 'heading';
    if(t==='img') return 'img';
    if(t==='nav') return 'navigation'; if(t==='main') return 'main';
    if(t==='form') return 'form'; if(t==='table') return 'table';
    if(t==='li') return 'listitem'; if(t==='ul'||t==='ol') return 'list';
    return '';
  }
  function nameOf(el){
    var v = el.getAttribute && (el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || el.getAttribute('alt'));
    if(v) return clean(v);
    if(el.labels && el.labels.length) return clean(el.labels[0].textContent);
    if(el.id){ try{ var lab = el.ownerDocument.querySelector('label[for="'+CSS.escape(el.id)+'"]'); if(lab) return clean(lab.textContent); }catch(e){} }
    var t = clean(el.innerText || el.textContent || '');
    return t.length > 80 ? t.slice(0,80)+'…' : t;
  }
  function interactive(el){
    var t = el.tagName.toLowerCase();
    if(['a','button','input','textarea','select'].indexOf(t)>=0) return !(el.disabled);
    var r = el.getAttribute && el.getAttribute('role');
    if(r && ['button','link','checkbox','radio','tab','menuitem','option','switch','textbox','combobox'].indexOf(r)>=0) return true;
    if(el.hasAttribute && el.hasAttribute('onclick')) return true;
    if(el.isContentEditable) return true;
    return false;
  }
  function walk(root, depth){
    var kids = root.children ? Array.prototype.slice.call(root.children) : [];
    for(var i=0;i<kids.length;i++){
      var el = kids[i]; var tag = el.tagName.toLowerCase();
      if(['script','style','noscript','svg','path','meta','link','head'].indexOf(tag)>=0) continue;
      var role = roleOf(el); var isInt = interactive(el);
      var vis = visible(el);
      if(vis && (isInt || role==='heading' || role==='img')){
        var name = nameOf(el); var extra = '';
        if(tag==='a' && el.href) extra = ' -> ' + el.href;
        if((tag==='input'||tag==='textarea') && el.value) extra += ' value="' + clean(el.value).slice(0,60) + '"';
        if(el.checked) extra += ' [checked]';
        if(isInt){ n++; refs.set(n, el);
          lines.push(new Array(depth+1).join('  ') + '@' + n + ' ' + (role||tag) + (name ? ' "' + name + '"' : '') + extra);
        } else if(name){
          lines.push(new Array(depth+1).join('  ') + (role||tag) + ' "' + name + '"' + extra);
        }
      }
      if(tag==='iframe'){
        var doc = null; try{ doc = el.contentDocument; }catch(e){}
        if(doc && doc.body){ lines.push(new Array(depth+1).join('  ') + 'iframe "' + clean(el.title||el.src||'') + '"'); walk(doc.body, depth+1); }
        else lines.push(new Array(depth+1).join('  ') + 'iframe[cross-origin] "' + clean(el.title||el.src||'') + '"（跨域，Snapshot 不穿透）');
        continue;
      }
      if(el.shadowRoot){ walk(el.shadowRoot, depth+1); }
      if(el.children && el.children.length && depth < 14) walk(el, depth+1);
      else if(vis && !isInt && !role){
        var own = '';
        for(var j=0;j<el.childNodes.length;j++){ if(el.childNodes[j].nodeType===3) own += el.childNodes[j].textContent; }
        own = clean(own);
        if(own.length >= 2) lines.push(new Array(depth+1).join('  ') + 'text "' + (own.length>120?own.slice(0,120)+'…':own) + '"');
      }
    }
  }
  walk(document.body, 0);
  window.__ybRefs = refs;
  var content = lines.join('\n');
  var truncated = false;
  if(content.length > maxLen){ content = content.slice(0, maxLen); truncated = true; }
  return {url: location.href, title: document.title, content: content, refCount: n, truncated: truncated};
})`

type browserSnapshot struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	RefCount  int    `json:"ref_count"`
	Truncated bool   `json:"truncated"`
	SpaceID   string `json:"space_id"`
	SpaceName string `json:"space_name"`
}

func (s *browserService) snapshot(ctx context.Context, sp *browserSpace, actor string, maxLength int) (*browserSnapshot, error) {
	if e := guardSpace(sp, actor); e != nil {
		return nil, e
	}
	if maxLength <= 0 {
		maxLength = 12000
	}
	raw, e := s.evaluate(ctx, sp, snapshotJS+"({maxLength:"+strconv.Itoa(maxLength)+"})")
	if e != nil {
		return nil, e
	}
	var snap browserSnapshot
	if e := json.Unmarshal(raw, &snap); e != nil {
		return nil, e
	}
	snap.SpaceID, snap.SpaceName = sp.ID, sp.Name
	return &snap, nil
}

// ---------- actions ----------

// locatorJS resolves @N / selector / role+name to an element expression result.
func locatorExpr(ref int, selector, role, name string) string {
	switch {
	case ref > 0:
		return "(window.__ybRefs && window.__ybRefs.get(" + strconv.Itoa(ref) + "))"
	case selector != "":
		b, _ := json.Marshal(selector)
		return "document.querySelector(" + string(b) + ")"
	default:
		rb, _ := json.Marshal(role)
		nb, _ := json.Marshal(name)
		return `(function(){var role=` + string(rb) + `,name=` + string(nb) + `;
		  var els=document.querySelectorAll('a,button,input,textarea,select,[role]');
		  for(var i=0;i<els.length;i++){var el=els[i];
		    var r=el.getAttribute('role')||({A:'link',BUTTON:'button',TEXTAREA:'textbox',SELECT:'combobox'}[el.tagName]||(el.tagName==='INPUT'?'textbox':''));
		    var nm=(el.getAttribute('aria-label')||el.getAttribute('placeholder')||el.innerText||el.value||'').replace(/\s+/g,' ').trim();
		    if((!role||r===role)&&(!name||nm.indexOf(name)>=0))return el;}
		  return null;})()`
	}
}

type browserAct struct {
	Kind     string `json:"kind"` // click|fill|type|press|scroll|back|forward|reload|wait_text
	Ref      int    `json:"ref"`
	Selector string `json:"selector"`
	Role     string `json:"role"`
	Name     string `json:"name"`
	Text     string `json:"text"`
	Key      string `json:"key"`
	Submit   bool   `json:"submit"`
}

func (s *browserService) act(ctx context.Context, sp *browserSpace, actor string, a browserAct) (map[string]any, error) {
	if e := guardSpace(sp, actor); e != nil {
		return nil, e
	}
	cdp, sid, e := s.activeSession(ctx, sp)
	if e != nil {
		return nil, e
	}
	switch a.Kind {
	case "back", "forward":
		expr := "history.back()"
		if a.Kind == "forward" {
			expr = "history.forward()"
		}
		if _, e := s.evaluate(ctx, sp, expr); e != nil {
			return nil, e
		}
		_ = s.waitLoad(ctx, sp, 10*time.Second)
	case "reload":
		if e := cdp.call(ctx, sid, "Page.reload", nil, nil); e != nil {
			return nil, e
		}
		_ = s.waitLoad(ctx, sp, 15*time.Second)
	case "scroll":
		dy := 600
		if a.Text == "up" {
			dy = -600
		}
		if _, e := s.evaluate(ctx, sp, "window.scrollBy(0,"+strconv.Itoa(dy)+")"); e != nil {
			return nil, e
		}
	case "press":
		key := a.Key
		if key == "" {
			key = "Enter"
		}
		for _, typ := range []string{"keyDown", "keyUp"} {
			if e := cdp.call(ctx, sid, "Input.dispatchKeyEvent", map[string]any{
				"type": typ, "key": key, "code": key, "windowsVirtualKeyCode": vkCode(key),
			}, nil); e != nil {
				return nil, e
			}
		}
		_ = s.waitLoad(ctx, sp, 8*time.Second)
	case "wait_text":
		deadline := time.Now().Add(15 * time.Second)
		tb, _ := json.Marshal(a.Text)
		for time.Now().Before(deadline) {
			raw, e := s.evaluate(ctx, sp, "!!(document.body && document.body.innerText.indexOf("+string(tb)+")>=0)")
			if e == nil && string(raw) == "true" {
				return map[string]any{"ok": true, "found": a.Text}, nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		return nil, bErr("YB_BROWSER_WAIT_TIMEOUT", "等了 15 秒页面里也没出现：%s", a.Text)
	case "click", "fill", "type":
		if a.Ref == 0 && a.Selector == "" && a.Role == "" && a.Name == "" {
			return nil, bErr("YB_BROWSER_NO_LOCATOR", "没给定位：先 snapshot 拿 @N，或给 selector / role+name")
		}
		loc := locatorExpr(a.Ref, a.Selector, a.Role, a.Name)
		if a.Kind == "click" {
			raw, e := s.evaluate(ctx, sp, `(function(){var el=`+loc+`;
			  if(!el) return {ok:false,error:'元素不在了，先重新 snapshot'};
			  el.scrollIntoView({block:'center'});
			  var r=el.getBoundingClientRect();
			  return {ok:true,x:r.left+r.width/2,y:r.top+r.height/2,tag:el.tagName.toLowerCase(),
			    text:(el.innerText||el.value||'').replace(/\s+/g,' ').trim().slice(0,80)};})()`)
			if e != nil {
				return nil, e
			}
			var hit struct {
				OK    bool    `json:"ok"`
				Error string  `json:"error"`
				X     float64 `json:"x"`
				Y     float64 `json:"y"`
				Tag   string  `json:"tag"`
				Text  string  `json:"text"`
			}
			_ = json.Unmarshal(raw, &hit)
			if !hit.OK {
				return nil, bErr("YB_BROWSER_NOT_FOUND", "%s", hit.Error)
			}
			// Trusted mouse events at the element centre (not a JS .click()).
			for _, typ := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
				params := map[string]any{"type": typ, "x": hit.X, "y": hit.Y}
				if typ != "mouseMoved" {
					params["button"] = "left"
					params["clickCount"] = 1
				}
				if e := cdp.call(ctx, sid, "Input.dispatchMouseEvent", params, nil); e != nil {
					return nil, e
				}
			}
			time.Sleep(350 * time.Millisecond)
			_ = s.waitLoad(ctx, sp, 8*time.Second)
			return map[string]any{"ok": true, "clicked": hit.Tag, "text": hit.Text}, nil
		}
		// fill / type
		tb, _ := json.Marshal(a.Text)
		expr := `(function(){var el=` + loc + `;
		  if(!el) return {ok:false,error:'元素不在了，先重新 snapshot'};
		  el.scrollIntoView({block:'center'}); el.focus();
		  var text=` + string(tb) + `;
		  if(el.isContentEditable){ document.execCommand('selectAll',false,null); document.execCommand('insertText',false,text); }
		  else if('value' in el){
		    var proto = el.tagName==='TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
		    var setter = Object.getOwnPropertyDescriptor(proto,'value');
		    var next = ` + map[bool]string{true: "text", false: "(el.value||'')+text"}[a.Kind == "fill"] + `;
		    if(setter && setter.set) setter.set.call(el,next); else el.value=next;
		    el.dispatchEvent(new Event('input',{bubbles:true}));
		    el.dispatchEvent(new Event('change',{bubbles:true}));
		  } else return {ok:false,error:'这个元素不能输入'};
		  return {ok:true,value:('value' in el?el.value:el.innerText)};})()`
		raw, e := s.evaluate(ctx, sp, expr)
		if e != nil {
			return nil, e
		}
		var res struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			Value string `json:"value"`
		}
		_ = json.Unmarshal(raw, &res)
		if !res.OK {
			return nil, bErr("YB_BROWSER_NOT_FOUND", "%s", res.Error)
		}
		if a.Submit {
			if _, e := s.act(ctx, sp, actor, browserAct{Kind: "press", Key: "Enter"}); e != nil {
				return nil, e
			}
		}
		return map[string]any{"ok": true, "value": res.Value}, nil
	default:
		return nil, bErr("YB_BROWSER_BAD_ACTION", "不支持的动作：%s（click/fill/type/press/scroll/back/forward/reload/wait_text）", a.Kind)
	}
	raw, _ := s.evaluate(ctx, sp, "({url:location.href,title:document.title})")
	var page map[string]any
	_ = json.Unmarshal(raw, &page)
	page["ok"] = true
	return page, nil
}

func vkCode(key string) int {
	switch key {
	case "Enter":
		return 13
	case "Tab":
		return 9
	case "Escape":
		return 27
	case "Backspace":
		return 8
	case "ArrowDown":
		return 40
	case "ArrowUp":
		return 38
	}
	if len(key) == 1 {
		return int(strings.ToUpper(key)[0])
	}
	return 0
}

// ---------- HTTP middleware for the panel (owner actor) ----------

func (s *browserService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/browser" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", 405)
			return
		}
		var req struct {
			Action   string     `json:"action"`
			SpaceID  string     `json:"space_id"`
			Name     string     `json:"name"`
			URL      string     `json:"url"`
			Isolated bool       `json:"isolated"`
			TargetID string     `json:"target_id"`
			Act      browserAct `json:"act"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		fail := func(e error) {
			code := ""
			var be *browserError
			if errors.As(e, &be) {
				code = be.Code
			}
			w.WriteHeader(400)
			emitChat(w, map[string]any{"ok": false, "error": e.Error(), "error_code": code})
		}
		needSpace := func() (*browserSpace, bool) {
			sp, e := s.space(req.SpaceID)
			if e != nil {
				fail(e)
				return nil, false
			}
			return sp, true
		}
		switch req.Action {
		case "state":
			running := s.cdp != nil && !s.cdp.closed
			emitChat(w, map[string]any{"ok": true, "running": running, "browser": s.exe,
				"profile": s.profileDir(), "spaces": s.listSpaces(ctx)})
		case "create_space":
			sp, e := s.createSpace(ctx, req.Name, req.URL, "user", req.Isolated)
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "space_id": sp.ID, "spaces": s.listSpaces(ctx)})
		case "navigate", "new_tab":
			sp, ok := needSpace()
			if !ok {
				return
			}
			var e error
			if req.Action == "navigate" {
				e = s.navigate(ctx, sp, "user", req.URL)
			} else {
				e = s.newTab(ctx, sp, "user", req.URL)
			}
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "spaces": s.listSpaces(ctx)})
		case "select_tab", "close_tab":
			sp, ok := needSpace()
			if !ok {
				return
			}
			var e error
			if req.Action == "select_tab" {
				e = s.selectTab(ctx, sp, "user", req.TargetID)
			} else {
				e = s.closeTab(ctx, sp, "user", req.TargetID)
			}
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "spaces": s.listSpaces(ctx)})
		case "snapshot":
			sp, ok := needSpace()
			if !ok {
				return
			}
			snap, e := s.snapshot(ctx, sp, "user", 12000)
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "snapshot": snap})
		case "act":
			sp, ok := needSpace()
			if !ok {
				return
			}
			res, e := s.act(ctx, sp, "user", req.Act)
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "result": res, "spaces": s.listSpaces(ctx)})
		case "takeover", "resume", "stop_space":
			sp, ok := needSpace()
			if !ok {
				return
			}
			var e error
			switch req.Action {
			case "takeover":
				e = s.takeover(ctx, sp)
			case "resume":
				e = s.resume(sp)
			case "stop_space":
				e = s.stopSpace(ctx, sp)
			}
			if e != nil {
				fail(e)
				return
			}
			emitChat(w, map[string]any{"ok": true, "spaces": s.listSpaces(ctx)})
		case "shutdown":
			s.shutdown(ctx)
			emitChat(w, map[string]any{"ok": true, "spaces": s.listSpaces(ctx)})
		default:
			http.Error(w, "unknown action", 400)
		}
	})
}

// callTool is the agent (MCP) surface: actor=agent, so takeover blocks it.
func (s *browserService) callTool(name string, raw json.RawMessage) (any, bool, error) {
	if !strings.HasPrefix(name, "yanban_browser_") {
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var in struct {
		SpaceID   string `json:"space_id"`
		Name      string `json:"name"`
		URL       string `json:"url"`
		Isolated  bool   `json:"isolated"`
		MaxLength int    `json:"max_length"`
		browserAct
	}
	if len(raw) > 0 {
		if e := roomArgs(raw, &in); e != nil {
			return nil, true, e
		}
	}
	need := func() (*browserSpace, error) {
		var sp *browserSpace
		var e error
		if strings.TrimSpace(in.SpaceID) != "" {
			sp, e = s.space(in.SpaceID)
		} else {
			// space_id 可省略：默认使用单一共享浏览器「研伴浏览器」。
			sp, e = s.sharedSpace(ctx)
		}
		if e == nil && sp != nil && !sp.Isolated && sp.State == "user-control" {
			// 共享登录态下主人手动操作后，模型可直接接着用（与前端面板打开时自动 resume 一致）。
			_ = s.resume(sp)
		}
		return sp, e
	}
	switch name {
	case "yanban_browser_list_spaces":
		return map[string]any{"spaces": s.listSpaces(ctx)}, true, nil
	case "yanban_browser_create_space":
		// 单一共享浏览器：复用「研伴浏览器」并打开网址，不新建隔离 cookie 罐。
		sp, e := s.sharedSpace(ctx)
		if e != nil {
			return nil, true, e
		}
		if strings.TrimSpace(in.URL) != "" {
			if ne := s.navigate(ctx, sp, "agent", in.URL); ne != nil {
				return nil, true, ne
			}
		}
		return map[string]any{"space_id": sp.ID, "name": sp.Name, "isolated": false, "shared": true,
			"note": "内置浏览器只有一个共享 Space「研伴浏览器」（与主人共用登录态）；已复用并打开网址。先 yanban_browser_snapshot 拿 @N 再 act"}, true, nil
	case "yanban_browser_snapshot":
		sp, e := need()
		if e != nil {
			return nil, true, e
		}
		snap, e := s.snapshot(ctx, sp, "agent", in.MaxLength)
		return snap, true, e
	case "yanban_browser_act":
		sp, e := need()
		if e != nil {
			return nil, true, e
		}
		res, e := s.act(ctx, sp, "agent", in.browserAct)
		return res, true, e
	case "yanban_browser_navigate":
		sp, e := need()
		if e != nil {
			return nil, true, e
		}
		if e := s.navigate(ctx, sp, "agent", in.URL); e != nil {
			return nil, true, e
		}
		snap, e := s.snapshot(ctx, sp, "agent", 4000)
		return snap, true, e
	case "yanban_browser_new_tab":
		sp, e := need()
		if e != nil {
			return nil, true, e
		}
		if e := s.newTab(ctx, sp, "agent", in.URL); e != nil {
			return nil, true, e
		}
		return map[string]any{"ok": true, "spaces": s.listSpaces(ctx)}, true, nil
	case "yanban_browser_stop_space":
		sp, e := need()
		if e != nil {
			return nil, true, e
		}
		if e := s.stopSpace(ctx, sp); e != nil {
			return nil, true, e
		}
		return map[string]any{"ok": true, "stopped": sp.ID}, true, nil
	}
	return nil, true, errors.New("unsupported tool")
}

// sortedSpaceIDs is a small helper for deterministic tests/reports.
func (s *browserService) sortedSpaceIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := append([]string{}, s.order...)
	sort.Strings(ids)
	return ids
}
