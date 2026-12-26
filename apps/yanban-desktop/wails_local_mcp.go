package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Local MCP server for on-machine agents (Claude Code / Codex style),
// modelled on the reference manager's 127.0.0.1 + Bearer design with
// the tightenings the research called for:
//   - default off, owner explicitly enables it in the assistant page;
//   - token stored only as sha256, shown once on enable/reset;
//   - permission tiers: "read" (status/lists/memory read) or
//     "dispatch" (also room send, memory write, async window tasks);
//   - desensitized whitelist responses only — no credentials, no
//     pairing URLs, no account keys ever leave through this surface;
//   - Host header must be loopback, so a web page cannot borrow it.
type localMCP struct {
	dir     string
	room    *roomMessages
	pairing *roomPairController
	browser *browserService
	mu      sync.Mutex
	server  *http.Server
	port    int
}

type localMCPConfig struct {
	Enabled  bool   `json:"enabled"`
	Port     int    `json:"port"`
	Tier     string `json:"tier"` // read | dispatch
	TokenSHA string `json:"token_sha256"`
}

func (m *localMCP) configPath() string { return filepath.Join(m.dir, "local-mcp.json") }

func (m *localMCP) loadConfig() localMCPConfig {
	cfg := localMCPConfig{Port: 19733, Tier: "read"}
	b, e := os.ReadFile(m.configPath())
	if e == nil && len(b) <= 16<<10 {
		_ = json.Unmarshal(b, &cfg)
	}
	if cfg.Port < 1024 || cfg.Port > 65535 {
		cfg.Port = 19733
	}
	if cfg.Tier != "dispatch" {
		cfg.Tier = "read"
	}
	return cfg
}

func (m *localMCP) saveConfig(cfg localMCPConfig) error {
	b, e := json.Marshal(cfg)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(m.dir, 0700); e != nil {
		return e
	}
	return os.WriteFile(m.configPath(), b, 0600)
}

func (m *localMCP) startLocked(cfg localMCPConfig) error {
	if m.server != nil {
		return nil
	}
	listener, e := net.Listen("tcp", net.JoinHostPort("127.0.0.1", itoa(cfg.Port)))
	if e != nil {
		return errors.New("本地 MCP 端口被占用，请换一个端口")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", m.handle)
	m.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	m.port = cfg.Port
	go func() { _ = m.server.Serve(listener) }()
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := []byte{}
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func (m *localMCP) stopLocked() {
	if m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = m.server.Shutdown(ctx)
		cancel()
		m.server = nil
	}
}

// desktop is the owner's control endpoint (enable/disable/tier/reset).
func (m *localMCP) desktop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/local-mcp" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", 405)
			return
		}
		var req struct {
			Action string `json:"action"`
			Tier   string `json:"tier"`
			Port   int    `json:"port"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		cfg := m.loadConfig()
		out := map[string]any{"enabled": cfg.Enabled, "port": cfg.Port, "tier": cfg.Tier, "running": m.server != nil}
		switch req.Action {
		case "status":
		case "enable", "reset":
			if req.Port != 0 {
				if req.Port < 1024 || req.Port > 65535 {
					http.Error(w, "端口需在 1024-65535", 400)
					return
				}
				cfg.Port = req.Port
			}
			if req.Tier == "read" || req.Tier == "dispatch" {
				cfg.Tier = req.Tier
			}
			token := hex.EncodeToString(roomRandom(24))
			sum := sha256.Sum256([]byte(token))
			cfg.TokenSHA = hex.EncodeToString(sum[:])
			cfg.Enabled = true
			m.stopLocked()
			if e := m.saveConfig(cfg); e != nil {
				http.Error(w, "配置保存失败", 500)
				return
			}
			if e := m.startLocked(cfg); e != nil {
				cfg.Enabled = false
				_ = m.saveConfig(cfg)
				http.Error(w, e.Error(), 409)
				return
			}
			out["enabled"], out["running"], out["port"], out["tier"] = true, true, cfg.Port, cfg.Tier
			out["token"] = token
			out["url"] = "http://127.0.0.1:" + itoa(cfg.Port) + "/mcp"
			out["note"] = "token 只显示这一次，拿到它就能调用本地 MCP，请勿外传"
		case "disable":
			cfg.Enabled = false
			m.stopLocked()
			if e := m.saveConfig(cfg); e != nil {
				http.Error(w, "配置保存失败", 500)
				return
			}
			out["enabled"], out["running"] = false, false
		case "tier":
			if req.Tier != "read" && req.Tier != "dispatch" {
				http.Error(w, "权限档位只能是 read 或 dispatch", 400)
				return
			}
			cfg.Tier = req.Tier
			if e := m.saveConfig(cfg); e != nil {
				http.Error(w, "配置保存失败", 500)
				return
			}
			out["tier"] = cfg.Tier
		default:
			http.Error(w, "unknown action", 400)
			return
		}
		emitChat(w, out)
	})
}

var localMCPTools = []map[string]any{
	{"name": "yanban_status", "description": "研伴与助理连接状态（脱敏）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	{"name": "yanban_list_assistants", "description": "已连接助理名单与状态（脱敏，不含凭据）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	{"name": "yanban_room_list", "description": "读取助理小房间最近消息", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"since_id": map[string]any{"type": "integer"}}}},
	{"name": "yanban_memory_read", "description": "读取共享记忆", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	{"name": "yanban_room_send", "description": "向小房间发消息（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}, "to": map[string]any{"type": "string"}}, "required": []string{"text"}}},
	{"name": "yanban_memory_write", "description": "写入共享记忆（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}, "required": []string{"text"}}},
	{"name": "yanban_start_task", "description": "异步派发窗口任务，返回 task_id（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"prompt": map[string]any{"type": "string"}, "request_id": map[string]any{"type": "string"}}, "required": []string{"prompt", "request_id"}}},
	{"name": "yanban_get_task", "description": "按 task_id 读窗口任务状态与结果", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"task_id": map[string]any{"type": "integer"}}, "required": []string{"task_id"}}},
	{"name": "yanban_browser_list_spaces", "description": "列出内置浏览器 Space（独立窗口+标签集）与状态；默认共享研伴浏览器登录态，主人接管时 state=user-control", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
	{"name": "yanban_browser_create_space", "description": "新建浏览器 Space 并打开网址（dispatch 档）。isolated=true 为隔离 cookie 罐、创建时播种共享登录 cookie、之后互不回流；默认共享登录态实时互通", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}, "isolated": map[string]any{"type": "boolean"}}}},
	{"name": "yanban_browser_snapshot", "description": "页面 Snapshot：DOM 结构化文本，可交互元素带 @N 引用（不截图）。点击/输入前先 snapshot 拿 @N（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"space_id": map[string]any{"type": "string"}, "max_length": map[string]any{"type": "integer"}}, "required": []string{"space_id"}}},
	{"name": "yanban_browser_act", "description": "在 Space 里操作页面（dispatch 档）：kind=click/fill/type/press/scroll/back/forward/reload/wait_text，定位用 snapshot 的 ref(@N) 或 selector 或 role+name；fill 可 submit=true 回车提交", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"space_id": map[string]any{"type": "string"}, "kind": map[string]any{"type": "string"}, "ref": map[string]any{"type": "integer"}, "selector": map[string]any{"type": "string"}, "role": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}, "submit": map[string]any{"type": "boolean"}}, "required": []string{"space_id", "kind"}}},
	{"name": "yanban_browser_navigate", "description": "Space 当前标签打开网址/搜索词（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"space_id": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}}, "required": []string{"space_id", "url"}}},
	{"name": "yanban_browser_new_tab", "description": "Space 里新开标签打开网址（dispatch 档）", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"space_id": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}}, "required": []string{"space_id"}}},
	{"name": "yanban_browser_stop_space", "description": "停止 Space：关其标签、销毁隔离上下文（dispatch 档）。主人接管只能由主人在面板操作", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"space_id": map[string]any{"type": "string"}}, "required": []string{"space_id"}}},
}

var localMCPWriteTools = map[string]bool{
	"yanban_room_send": true, "yanban_memory_write": true, "yanban_start_task": true,
	// 浏览器：能看到登录后页面并点击输入，全部要 dispatch 档（list 除外）。
	"yanban_browser_create_space": true, "yanban_browser_snapshot": true,
	"yanban_browser_act": true, "yanban_browser_navigate": true,
	"yanban_browser_new_tab": true, "yanban_browser_stop_space": true,
}

func (m *localMCP) handle(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		http.Error(w, "loopback only", 403)
		return
	}
	cfg := m.loadConfig()
	if !cfg.Enabled || cfg.TokenSHA == "" {
		http.Error(w, "local MCP disabled", 403)
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(cfg.TokenSHA)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.Method != "POST" {
		emitChat(w, map[string]any{"ok": true, "name": "yanban-local-mcp"})
		return
	}
	var req struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	if dec.Decode(&req) != nil {
		http.Error(w, "invalid JSON-RPC", 400)
		return
	}
	reply := func(result any, rpcErr string) {
		out := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != "" {
			out["error"] = map[string]any{"code": -32000, "message": rpcErr}
		} else {
			out["result"] = result
		}
		emitChat(w, out)
	}
	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "yanban-local-mcp", "version": "1"},
		}, "")
	case "notifications/initialized":
		w.WriteHeader(202)
	case "tools/list":
		reply(map[string]any{"tools": localMCPTools}, "")
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &call) != nil {
			reply(nil, "invalid tools/call params")
			return
		}
		if localMCPWriteTools[call.Name] && cfg.Tier != "dispatch" {
			reply(toolText("当前本地 MCP 是只读档（read），派活/写入需主人切到 dispatch 档", true), "")
			return
		}
		value, e := m.callTool(call.Name, call.Arguments)
		if e != nil {
			reply(toolText(e.Error(), true), "")
			return
		}
		raw, _ := json.Marshal(value)
		reply(toolText(string(raw), false), "")
	default:
		reply(nil, "unsupported method")
	}
}

func toolText(text string, isErr bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isErr,
	}
}

func (m *localMCP) callTool(name string, raw json.RawMessage) (any, error) {
	if m.browser != nil {
		if v, handled, e := m.browser.callTool(name, raw); handled {
			return v, e
		}
	} else if strings.HasPrefix(name, "yanban_browser_") {
		return nil, errors.New("内置浏览器未启用")
	}
	if m.pairing == nil || m.room == nil {
		return nil, errors.New("assistant pairing unavailable")
	}
	owner := roomActor{ID: m.room.owner, Owner: true}
	switch name {
	case "yanban_status":
		members := m.pairing.snapshot()
		bound := 0
		for _, member := range members {
			if member.State == "bound" {
				bound++
			}
		}
		return map[string]any{
			"assistants_bound": bound, "stopped": m.pairing.gate.state().Stopped,
			"note": "云端助理走远程 MCP 连接器主路线；本地 MCP 只暴露研伴自身能力，不含任何平台凭据",
		}, nil
	case "yanban_list_assistants":
		// 脱敏白名单：只有名称/状态/暂停，不含 id、URL、token。
		rows := []map[string]any{}
		for _, member := range m.pairing.snapshot() {
			rows = append(rows, map[string]any{"name": member.Name, "state": member.State, "paused": member.Paused})
		}
		return map[string]any{"assistants": rows}, nil
	case "yanban_room_list":
		var in struct {
			Since uint64 `json:"since_id"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		page, e := m.room.page(owner, in.Since)
		if e != nil {
			return nil, e
		}
		return page, nil
	case "yanban_memory_read":
		return m.pairing.memoryAction("local-mcp", "collab_memory_read", raw)
	case "yanban_memory_write":
		return m.pairing.memoryAction("local-mcp", "collab_memory_write", raw)
	case "yanban_room_send":
		var in struct {
			Text string `json:"text"`
			To   string `json:"to"`
		}
		if e := roomArgs(raw, &in); e != nil {
			return nil, e
		}
		to := ""
		if name := strings.TrimSpace(in.To); name != "" {
			for _, id := range m.pairing.reg.ids() {
				if label, ok := m.pairing.reg.member(id); ok && strings.EqualFold(label, name) {
					to = id
				}
			}
			if to == "" {
				return nil, errors.New("unknown room recipient")
			}
		}
		op := hex.EncodeToString(roomRandom(16))
		return m.room.send(owner, op, to, in.Text)
	case "yanban_start_task":
		if m.pairing.windows == nil {
			return nil, errors.New("window tasks unavailable")
		}
		v, handled, e := m.pairing.windows.invoke("new_window", raw)
		if !handled {
			return nil, errors.New("window tasks unavailable")
		}
		return v, e
	case "yanban_get_task":
		if m.pairing.windows == nil {
			return nil, errors.New("window tasks unavailable")
		}
		v, handled, e := m.pairing.windows.invoke("read_result", raw)
		if !handled {
			return nil, errors.New("window tasks unavailable")
		}
		return v, e
	}
	return nil, errors.New("unsupported tool")
}

// resumeOnBoot restarts the server when the owner left it enabled.
func (m *localMCP) resumeOnBoot() {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.loadConfig()
	if cfg.Enabled && cfg.TokenSHA != "" {
		_ = m.startLocked(cfg)
	}
}
