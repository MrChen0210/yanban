package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func dedupeTestJWT(email string) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	p := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"` + email + `"}`))
	return h + "." + p + ".sig"
}

func TestCLIAccountIdentityReading(t *testing.T) {
	root := t.TempDir()
	mgr := newCLIManager(root, func(string) (string, error) { return "", os.ErrNotExist })
	// antigravity: id_token_email 字段
	agyDir := filepath.Join(root, "antigravity", ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "antigravity-oauth-token-unified"), []byte(`{"token":{"access_token":"x"},"id_token_email":"Hebiace0210@Gmail.com"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := cliAccountIdentity(mgr, "antigravity"); got != "hebiace0210@gmail.com" {
		t.Fatalf("antigravity account=%q", got)
	}
	// codex: auth.json 的 tokens.id_token JWT email
	codexDir := filepath.Join(root, "codex", "config")
	if err := os.MkdirAll(codexDir, 0700); err != nil {
		t.Fatal(err)
	}
	auth := `{"tokens":{"id_token":"` + dedupeTestJWT("2976061517@qq.com") + `","account_id":"acc"}}`
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(auth), 0600); err != nil {
		t.Fatal(err)
	}
	if got := cliAccountIdentity(mgr, "codex"); got != "2976061517@qq.com" {
		t.Fatalf("codex account=%q", got)
	}
	if got := cliAccountIdentity(mgr, "claude"); got != "" {
		t.Fatalf("claude account should be empty, got %q", got)
	}
}

func TestMagpieModelDuplicateOfLocalCLI(t *testing.T) {
	claude := localCLIInfo{ID: "claude", Usable: true, Account: "a@b.com", Models: []cliModel{{ID: "claude-opus-5-5", Name: "Claude Opus 5.5"}}}
	agy := localCLIInfo{ID: "antigravity", Usable: true, Account: "agy@example.com", Models: parseAgyModels(agyModelsSample)}
	codex := localCLIInfo{ID: "codex", Usable: true, Account: "same@example.com", Models: []cliModel{{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra"}}}

	// 同一账号 + 模型重合 → 判重复
	dup := magpieModel{ID: "agy-tui/gemini-4-neon", Name: "Gemini Neon", OwnedBy: "agy-tui"}
	accounts := map[string][]string{"agy-tui": {"agy@example.com"}, "codex": {"same@example.com"}}
	if !magpieModelIsDuplicateCLI(dup, agy, accounts) {
		t.Fatal("same account + same model should be duplicate")
	}
	// 账号不同 → 不判重复
	other := map[string][]string{"agy-tui": {"other@example.com"}}
	if magpieModelIsDuplicateCLI(dup, agy, other) {
		t.Fatal("different account must not be treated as duplicate")
	}
	// 账号未知（Magpie 额度卡失败）→ 仍按模型重合去重
	if !magpieModelIsDuplicateCLI(dup, agy, nil) {
		t.Fatal("nil accounts should fall back to model overlap")
	}
	// 本机没有的模型（Gemini 3.1 Flash Image）保留
	extra := magpieModel{ID: "agy-tui/gemini-3.1-flash-image", Name: "Gemini 3.1 Flash Image", OwnedBy: "agy-tui"}
	if magpieModelIsDuplicateCLI(extra, agy, accounts) {
		t.Fatal("model not available in local CLI must be kept")
	}
	// 按 id 归一匹配（GPT-6.3 Astra 显示名不同但 id 同）
	if !magpieModelIsDuplicateCLI(magpieModel{ID: "codex/gpt-6.3-astra", Name: "GPT-6.3 Astra", OwnedBy: "codex"}, codex, accounts) {
		t.Fatal("codex model with same id should be duplicate")
	}
	// 来源不匹配（codex 模型对 agy 渠道）不判重复
	if magpieModelIsDuplicateCLI(magpieModel{ID: "codex/gpt-6.3-astra", Name: "GPT-6.3 Astra", OwnedBy: "codex"}, agy, accounts) {
		t.Fatal("unrelated source must not match")
	}
	// 本机 CLI 未登录/未安装 → 不判重复
	off := localCLIInfo{ID: "claude", Usable: false, Models: claude.Models}
	if magpieModelIsDuplicateCLI(magpieModel{ID: "claude/claude-opus-5-5", Name: "Claude Opus 5.5", OwnedBy: "claude"}, off, nil) {
		t.Fatal("unusable CLI must not dedupe")
	}
	// provider 映射
	for in, want := range map[string]string{"codex": "codex", "ChatGPT": "codex", "agy-tui": "antigravity", "antigravity": "antigravity", "claude": "claude", "claude-code": "claude", "workbuddy": "", "codearts": ""} {
		if got := magpieProviderToCLI(in); got != want {
			t.Fatalf("provider %q => %q want %q", in, got, want)
		}
	}
}

func magpieDedupeFixtureServer(t *testing.T, codexAccount, agyAccount string) *httptest.Server {
	t.Helper()
	models := `{"data":[
		{"id":"codex/gpt-6.3-astra","name":"GPT-6.3 Astra","display_name":"GPT-6.3 Astra","owned_by":"codex"},
		{"id":"agy-tui/gemini-4-neon","name":"Gemini Neon","display_name":"Gemini Neon","owned_by":"agy-tui","reasoning_levels":["low","medium","high"]},
		{"id":"agy-tui/gemini-3.1-flash-image","name":"Gemini 3.1 Flash Image","display_name":"Gemini 3.1 Flash Image","owned_by":"agy-tui"},
		{"id":"workbuddy/deepseek-v4.1-flash","name":"DeepSeek V4.1 Flash","display_name":"DeepSeek V4.1 Flash","owned_by":"workbuddy","reasoning_levels":["low","medium","high"]},
		{"id":"codearts/deepseek-v4.1-flash-1017","name":"DeepSeek V4.1 Flash 1017","display_name":"DeepSeek V4.1 Flash 1017","owned_by":"codearts"}
	]}`
	quota := map[string]any{"data": []map[string]any{
		{"provider": "codex", "name": "ChatGPT", "user": codexAccount, "windows": []any{}},
		{"provider": "agy-tui", "name": "Antigravity (agy TUI)", "user": agyAccount, "windows": []any{}},
		{"provider": "workbuddy", "name": "WorkBuddy", "user": "156****1612", "windows": []any{}},
	}}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(models))
		case "/v1/magpie/quotas/cards":
			_ = json.NewEncoder(w).Encode(quota)
		default:
			http.NotFound(w, r)
		}
	}))
}

func magpieDedupeTestCLI(t *testing.T) *cliManager {
	t.Helper()
	root := t.TempDir()
	mgr := newCLIManager(root, func(string) (string, error) { return "", os.ErrNotExist })
	mgr.cache = map[string]supportedCLI{}
	for _, s := range cliSpecs {
		mgr.cache[s.id] = supportedCLI{ID: s.id, Name: s.name, Models: []cliModel{}}
	}
	mgr.cache["codex"] = supportedCLI{ID: "codex", Name: "Codex CLI", Detected: true, Installed: true, Login: "logged_in", Usable: true,
		Models: []cliModel{{ID: "gpt-6.3-astra", Name: "GPT-6.3-Astra"}}}
	mgr.cache["antigravity"] = supportedCLI{ID: "antigravity", Name: "Antigravity CLI", Detected: true, Installed: true, Login: "logged_in", Usable: true,
		Models: parseAgyModels(agyModelsSample)}
	mgr.cacheAt = time.Now()
	if err := os.MkdirAll(filepath.Join(root, "codex", "config"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "codex", "config", "auth.json"), []byte(`{"tokens":{"id_token":"`+dedupeTestJWT("same@example.com")+`"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	agyDir := filepath.Join(root, "antigravity", ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "antigravity-oauth-token-unified"), []byte(`{"id_token_email":"agy@example.com"}`), 0600); err != nil {
		t.Fatal(err)
	}
	return mgr
}

func magpieDedupeCatalogIDs(t *testing.T, codexAccount, agyAccount string) (models map[string]bool, providers map[string][]string) {
	t.Helper()
	srv := magpieDedupeFixtureServer(t, codexAccount, agyAccount)
	defer srv.Close()
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return []magpieCandidate{{Label: "mock", Base: srv.URL + "/v1"}} }
	g.key = func() string { return "magpie" }
	hub := newModelHub(nil, nil, g, magpieDedupeTestCLI(t))
	cat := hub.catalog(context.Background(), false)
	models = map[string]bool{}
	providers = map[string][]string{}
	for _, m := range cat.Models {
		models[m.ID] = true
	}
	for _, p := range cat.Providers {
		providers[p.ID] = p.Models
	}
	return models, providers
}

func TestMagpieCatalogDedupesSameAccountCLIModels(t *testing.T) {
	models, providers := magpieDedupeCatalogIDs(t, "same@example.com", "agy@example.com")
	// 同账号来源重复模型被隐藏：codex/gpt-6.3-astra、agy-tui/gemini-4-neon
	for _, id := range []string{"magpie:codex/gpt-6.3-astra", "magpie:agy-tui/gemini-4-neon"} {
		if models[id] {
			t.Fatalf("duplicate magpie model should be hidden: %s", id)
		}
	}
	// 本机 CLI 没有的 Magpie 模型保留：agy-tui/gemini-3.1-flash-image、workbuddy、codearts
	for _, id := range []string{
		"magpie:agy-tui/gemini-3.1-flash-image",
		"magpie:workbuddy/deepseek-v4.1-flash",
		"magpie:codearts/deepseek-v4.1-flash-1017",
		"cli:codex:gpt-6.3-astra",
		"cli:antigravity:gemini-4-neon",
	} {
		if !models[id] {
			t.Fatalf("model should be present: %s (have %v)", id, models)
		}
	}
	// 本机 CLI 同名模型仍在（去重只去掉 Magpie 那份）
	if !models["cli:antigravity:gemini-4-neon"] || !models["cli:codex:gpt-6.3-astra"] {
		t.Fatalf("local CLI models must remain: %v", models)
	}
	// provider 列表里 Magpie 也只剩未重复的条目
	mp := providers["magpie"]
	if len(mp) != 3 {
		t.Fatalf("magpie provider models=%v want 3 (flash-image/workbuddy/codearts)", mp)
	}
}

func TestMagpieCatalogKeepsModelsWhenAccountDiffers(t *testing.T) {
	models, _ := magpieDedupeCatalogIDs(t, "other@example.com", "different@example.com")
	for _, id := range []string{"magpie:codex/gpt-6.3-astra", "magpie:agy-tui/gemini-4-neon"} {
		if !models[id] {
			t.Fatalf("different magpie account must keep its model: %s", id)
		}
	}
	// 仍保留 CLI 渠道自己的模型
	if !models["cli:codex:gpt-6.3-astra"] || !models["cli:antigravity:gemini-4-neon"] {
		t.Fatal("local CLI models must remain")
	}
}

func TestMagpieCatalogSkipsDedupeWithoutUsableCLI(t *testing.T) {
	srv := magpieDedupeFixtureServer(t, "same@example.com", "agy@example.com")
	defer srv.Close()
	g := newMagpieGateway()
	g.candidates = func() []magpieCandidate { return []magpieCandidate{{Label: "mock", Base: srv.URL + "/v1"}} }
	g.key = func() string { return "magpie" }
	hub := newModelHub(nil, nil, g, nil) // 没有 CLI 管理器
	cat := hub.catalog(context.Background(), true)
	ids := []string{}
	for _, m := range cat.Models {
		ids = append(ids, m.ID)
	}
	if len(ids) != 5 {
		t.Fatalf("without CLI manager all 5 magpie models should remain, got %v", ids)
	}
	if !strings.Contains(strings.Join(ids, ","), "magpie:agy-tui/gemini-4-neon") {
		t.Fatalf("expected magpie agy-tui model kept: %v", ids)
	}
}
