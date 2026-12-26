package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Assistant account import, modelled on the reference multi-account
// manager's isolation idea without its cookie/proxy machinery:
//   - every imported account gets its own profile directory; the web
//     login/chat window runs as a separate process with its own
//     WebView2 user-data path, so logins never mix between accounts;
//   - login happens on the provider's official page inside that
//     isolated window — no cookie import, no ready-made accounts;
//   - API direct chat uses an OpenAI-compatible endpoint + key the
//     owner supplies (official API route), key stored DPAPI-encrypted
//     per account, and messages go through the same forced redaction
//     as the main chat before leaving the machine.
type assistantAccount struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	WebURL   string `json:"web_url"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
	HasKey   bool   `json:"has_key"`
}

var accountPlatforms = map[string]struct{ Label, WebURL string }{
	"muse":   {"Muse · Meta", "https://muse.ai/"},
	"dot":    {"Dot · ChatGPT", "https://chatgpt.com/"},
	"xiaodou": {"小豆 · 豆包", "https://www.doubao.com/"},
	"gemini": {"Gemini · Google", "https://gemini.google.com/"},
	"cue":    {"Cue · Manus", "https://cue.im/"},
	"custom": {"自定义", ""},
}

type assistantAccounts struct {
	dir string // state dir; accounts.json + account-keys/<id>.dpapi + account-profiles/<id>/
	mu  sync.Mutex
	// launch starts the isolated account window; replaced in tests.
	launch func(account assistantAccount, profileDir string) error
	// modelFor builds the direct-chat model; replaced in tests.
	modelFor func(endpoint, key, model string) (chatModel, error)
}

func (a *assistantAccounts) listPath() string { return filepath.Join(a.dir, "assistant-accounts.json") }
func (a *assistantAccounts) keyPath(id string) string {
	return filepath.Join(a.dir, "account-keys", id+".dpapi")
}
func (a *assistantAccounts) profileDir(id string) string {
	return filepath.Join(a.dir, "account-profiles", id)
}

func (a *assistantAccounts) load() ([]assistantAccount, error) {
	b, e := os.ReadFile(a.listPath())
	if errors.Is(e, os.ErrNotExist) {
		return []assistantAccount{}, nil
	}
	if e != nil || len(b) > 256<<10 {
		return nil, errors.New("assistant accounts unavailable")
	}
	var all []assistantAccount
	if json.Unmarshal(b, &all) != nil || all == nil || len(all) > 32 {
		return nil, errors.New("assistant accounts unavailable")
	}
	return all, nil
}

func (a *assistantAccounts) save(all []assistantAccount) error {
	b, e := json.Marshal(all)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(a.dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(a.dir, ".accounts-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), a.listPath())
}

func (a *assistantAccounts) storeKey(id, key string) error {
	protected, e := providerProtect([]byte(key), true)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(a.keyPath(id)), 0700); e != nil {
		return e
	}
	return os.WriteFile(a.keyPath(id), protected, 0600)
}

func (a *assistantAccounts) readKey(id string) (string, error) {
	b, e := os.ReadFile(a.keyPath(id))
	if e != nil {
		return "", e
	}
	raw, e := providerProtect(b, false)
	if e != nil {
		return "", e
	}
	defer clear(raw)
	return string(raw), nil
}

func (a *assistantAccounts) find(id string) (assistantAccount, []assistantAccount, int, error) {
	all, e := a.load()
	if e != nil {
		return assistantAccount{}, nil, -1, e
	}
	for i, account := range all {
		if account.ID == id {
			return account, all, i, nil
		}
	}
	return assistantAccount{}, all, -1, errors.New("unknown assistant account")
}

type accountRequest struct {
	Action   string        `json:"action"`
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Platform string        `json:"platform"`
	WebURL   string        `json:"web_url"`
	Endpoint string        `json:"endpoint"`
	Model    string        `json:"model"`
	Key      string        `json:"key"`
	Text     string        `json:"text"`
	History  []chatMessage `json:"history"`
}

func (a *assistantAccounts) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/assistant-accounts" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", 405)
			return
		}
		var req accountRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		fail := func(msg string, code int) { http.Error(w, msg, code) }
		switch req.Action {
		case "list":
			all, e := a.load()
			if e != nil {
				fail("账号列表读取失败", 500)
				return
			}
			platforms := make([]map[string]string, 0, len(accountPlatforms))
			for id, p := range accountPlatforms {
				platforms = append(platforms, map[string]string{"id": id, "label": p.Label, "web_url": p.WebURL})
			}
			sort.Slice(platforms, func(i, j int) bool { return platforms[i]["id"] < platforms[j]["id"] })
			emitChat(w, map[string]any{"accounts": all, "platforms": platforms})
		case "add":
			platform, ok := accountPlatforms[req.Platform]
			name := strings.TrimSpace(req.Name)
			if !ok || name == "" || len([]rune(name)) > 48 {
				fail("请选择平台并填写账号名称", 400)
				return
			}
			webURL := strings.TrimSpace(req.WebURL)
			if webURL == "" {
				webURL = platform.WebURL
			}
			if webURL != "" && !strings.HasPrefix(webURL, "https://") {
				fail("网页地址必须是 https", 400)
				return
			}
			if (req.Endpoint == "") != (req.Model == "") {
				fail("API 直聊需要同时填接口地址和模型名", 400)
				return
			}
			if req.Endpoint != "" && req.Key == "" {
				fail("API 直聊需要填 Key（只存本机加密文件）", 400)
				return
			}
			all, e := a.load()
			if e != nil || len(all) >= 32 {
				fail("账号数量已达上限或列表不可用", 409)
				return
			}
			for _, existing := range all {
				if strings.EqualFold(existing.Name, name) {
					fail("已有同名账号", 409)
					return
				}
			}
			raw := make([]byte, 8)
			if _, e := rand.Read(raw); e != nil {
				fail("无法分配账号标识", 500)
				return
			}
			account := assistantAccount{
				ID: "acct-" + hex.EncodeToString(raw), Name: name, Platform: req.Platform,
				WebURL: webURL, Endpoint: strings.TrimSpace(req.Endpoint),
				Model: strings.TrimSpace(req.Model), HasKey: req.Key != "",
			}
			if req.Key != "" {
				if e := a.storeKey(account.ID, req.Key); e != nil {
					fail("Key 加密保存失败（需要 Windows DPAPI）", 500)
					return
				}
			}
			if e := os.MkdirAll(a.profileDir(account.ID), 0700); e != nil {
				fail("无法创建隔离目录", 500)
				return
			}
			if e := a.save(append(all, account)); e != nil {
				fail("账号保存失败", 500)
				return
			}
			emitChat(w, account)
		case "remove":
			_, all, idx, e := a.find(req.ID)
			if e != nil {
				fail("账号不存在", 404)
				return
			}
			_ = os.Remove(a.keyPath(req.ID))
			_ = os.RemoveAll(a.profileDir(req.ID))
			if e := a.save(append(all[:idx], all[idx+1:]...)); e != nil {
				fail("删除失败", 500)
				return
			}
			emitChat(w, map[string]bool{"ok": true})
		case "open":
			account, _, _, e := a.find(req.ID)
			if e != nil {
				fail("账号不存在", 404)
				return
			}
			if account.WebURL == "" {
				fail("该账号没有网页地址，只能 API 直聊", 409)
				return
			}
			launch := a.launch
			if launch == nil {
				launch = launchAccountWindow
			}
			if e := launch(account, a.profileDir(account.ID)); e != nil {
				fail("隔离窗口启动失败："+e.Error(), 500)
				return
			}
			emitChat(w, map[string]any{"ok": true, "note": "已打开隔离窗口，请在官方页面登录后直接对话；登录态只存该账号自己的目录"})
		case "chat":
			account, _, _, e := a.find(req.ID)
			if e != nil {
				fail("账号不存在", 404)
				return
			}
			text := strings.TrimSpace(req.Text)
			if text == "" || len(text) > 16384 {
				fail("消息不能为空或过长", 400)
				return
			}
			if account.Endpoint == "" || !account.HasKey {
				fail("该账号未配置 API 直聊；请用「网页登录/对话」在官方页面登录后对话", 409)
				return
			}
			key, e := a.readKey(account.ID)
			if e != nil {
				fail("Key 读取失败，请重新导入该账号", 500)
				return
			}
			build := a.modelFor
			if build == nil {
				build = func(endpoint, key, model string) (chatModel, error) {
					return newCompatibleModel(endpoint, key, model)
				}
			}
			model, e := build(account.Endpoint, key, account.Model)
			if e != nil {
				fail("API 配置无效：接口地址须为 https 且模型名不能为空", 400)
				return
			}
			history := req.History
			if len(history) > 40 {
				history = history[len(history)-40:]
			}
			messages := append(append([]chatMessage{}, history...), chatMessage{"user", text})
			redacted, mapping, e := redactModelMessages(messages)
			if e != nil {
				fail("脱敏失败，消息未发送", 400)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
			defer cancel()
			reply, e := model.reply(ctx, redacted)
			if e != nil || strings.TrimSpace(reply) == "" {
				fail("模型没有返回可用回复，请检查接口地址、模型名与 Key", 502)
				return
			}
			emitChat(w, map[string]any{"reply": Restore(reply, mapping), "account": account.Name, "model": account.Model})
		default:
			fail("unknown action", 400)
		}
	})
}

// launchAccountWindow starts a separate process of this same executable
// in account-window mode: its own WebView2 profile directory, showing
// the provider's official site. Logins stay inside that directory.
func launchAccountWindow(account assistantAccount, profileDir string) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	if e := os.MkdirAll(profileDir, 0700); e != nil {
		return e
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(),
		"YANBAN_ACCOUNT_URL="+account.WebURL,
		"YANBAN_ACCOUNT_PROFILE="+profileDir,
		"YANBAN_ACCOUNT_NAME="+account.Name,
	)
	return cmd.Start()
}
