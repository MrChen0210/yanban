package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Magpie 与已安装并登录的本机 CLI 去重：
// Magpie 网关会把同一台机器上的 CLI 账号（codex / agy-tui / claude）也聚合进来，
// 模型选择器里会出现两份同名模型。这里把 Magpie 模型来源（owned_by）映射到
// 本机 CLI 渠道，账号一致且模型重合时不再重复展示 Magpie 那份。

// localCLIInfo 是本机某个 CLI 渠道的登录摘要（账号 + 真实模型目录）。
type localCLIInfo struct {
	ID      string
	Usable  bool
	Account string
	Models  []cliModel
}

// magpieProviderToCLI 把 Magpie 模型来源映射到本机 CLI 渠道 id。
func magpieProviderToCLI(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "codex", "chatgpt":
		return "codex"
	case "agy-tui", "antigravity", "antigravity-cli":
		return "antigravity"
	case "claude", "claude-code":
		return "claude"
	}
	return ""
}

func localCLIInfos(m *cliManager, rows []supportedCLI) map[string]localCLIInfo {
	out := map[string]localCLIInfo{}
	for _, row := range rows {
		info := localCLIInfo{ID: row.ID, Usable: row.Usable && len(row.Models) > 0, Models: row.Models}
		if info.Usable {
			info.Account = cliAccountIdentity(m, row.ID)
		}
		out[row.ID] = info
	}
	return out
}

func dedupeStr(v any) string {
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

// jwtEmailClaim 从 JWT（id_token 等）payload 读取邮箱声明，不校验签名（仅用于账号展示/去重）。
func jwtEmailClaim(token string) string {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims map[string]any
	if json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	for _, k := range []string{"email", "email_address", "preferred_username"} {
		if v := strings.ToLower(dedupeStr(claims[k])); strings.Contains(v, "@") {
			return v
		}
	}
	return ""
}

// scanEmailClaim 在任意 JSON 结构里找 key 含 email 的邮箱字符串（Claude 凭据结构随版本变化时兜底）。
func scanEmailClaim(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok && strings.Contains(strings.ToLower(k), "email") && strings.Contains(s, "@") {
				return strings.ToLower(strings.TrimSpace(s))
			}
		}
		for _, val := range t {
			if s := scanEmailClaim(val); s != "" {
				return s
			}
		}
	case []any:
		for _, val := range t {
			if s := scanEmailClaim(val); s != "" {
				return s
			}
		}
	}
	return ""
}

// cliAccountIdentity 从隔离授权目录读取本机 CLI 当前登录账号（邮箱），读不到返回空。
// 只读 cli-auth/<id> 下的凭据文件，不碰用户默认家目录。
func cliAccountIdentity(m *cliManager, cliID string) string {
	if m == nil {
		return ""
	}
	readJSON := func(files []string) any {
		for _, f := range files {
			st, err := os.Stat(f)
			if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > 512<<10 {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var v any
			if json.Unmarshal(raw, &v) == nil {
				return v
			}
		}
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(cliID)) {
	case "antigravity":
		dir := filepath.Join(m.homeDir("antigravity"), ".gemini", "antigravity-cli")
		files := []string{
			filepath.Join(dir, "antigravity-oauth-token-unified"),
			filepath.Join(dir, "antigravity-oauth-token"),
			filepath.Join(dir, "credentials.json"),
			filepath.Join(dir, "oauth_creds.json"),
			filepath.Join(dir, "auth.json"),
		}
		for _, f := range files {
			st, err := os.Stat(f)
			if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > 512<<10 {
				continue
			}
			raw, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			var rec map[string]any
			if json.Unmarshal(raw, &rec) != nil {
				continue
			}
			for _, k := range []string{"id_token_email", "email", "email_address"} {
				if v := strings.ToLower(dedupeStr(rec[k])); strings.Contains(v, "@") {
					return v
				}
			}
			if tok, ok := rec["token"].(map[string]any); ok {
				if em := jwtEmailClaim(dedupeStr(tok["id_token"])); em != "" {
					return em
				}
				if em := jwtEmailClaim(dedupeStr(tok["access_token"])); em != "" {
					return em
				}
			}
			if em := jwtEmailClaim(dedupeStr(rec["id_token"])); em != "" {
				return em
			}
			if em := scanEmailClaim(rec); em != "" {
				return em
			}
		}
	case "codex":
		files := []string{
			filepath.Join(m.homeDir("codex"), "config", "auth.json"),
			filepath.Join(m.homeDir("codex"), "auth.json"),
		}
		if v := readJSON(files); v != nil {
			if rec, ok := v.(map[string]any); ok {
				if tokens, ok := rec["tokens"].(map[string]any); ok {
					if em := jwtEmailClaim(dedupeStr(tokens["id_token"])); em != "" {
						return em
					}
				}
				if em := jwtEmailClaim(dedupeStr(rec["id_token"])); em != "" {
					return em
				}
				if em := scanEmailClaim(rec); em != "" {
					return em
				}
			}
		}
	case "claude":
		files := []string{
			filepath.Join(m.homeDir("claude"), "config", ".claude.json"),
			filepath.Join(m.homeDir("claude"), "config", ".credentials.json"),
			filepath.Join(m.homeDir("claude"), "config", "auth.json"),
			filepath.Join(m.homeDir("claude"), ".claude.json"),
		}
		if v := readJSON(files); v != nil {
			if em := scanEmailClaim(v); em != "" {
				return em
			}
		}
	}
	return ""
}

// magpieModelIsDuplicateCLI 判断 Magpie 模型是否重复了本机同一账号已登录 CLI 的模型。
// 账号判断：Magpie 额度卡里该来源有明确账号且与本机 CLI 账号不一致时不算重复；
// 拿不到账号（老版本 Magpie / 读不到本机账号）时按已登录且模型重合判定。
func magpieModelIsDuplicateCLI(m magpieModel, info localCLIInfo, accounts map[string][]string) bool {
	if !info.Usable || len(info.Models) == 0 {
		return false
	}
	provider := strings.ToLower(strings.TrimSpace(m.OwnedBy))
	if info.Account != "" {
		if list := accounts[provider]; len(list) > 0 {
			match := false
			for _, a := range list {
				if strings.EqualFold(strings.TrimSpace(a), info.Account) {
					match = true
					break
				}
			}
			if !match {
				return false
			}
		}
	}
	rawID := strings.ToLower(strings.TrimSpace(m.ID))
	baseID := rawID
	if i := strings.LastIndex(baseID, "/"); i >= 0 {
		baseID = baseID[i+1:]
	}
	baseNoLevel, _, _ := splitAgyEffortSuffix(baseID)
	mName := strings.ToLower(strings.TrimSpace(m.Name))
	for _, lm := range info.Models {
		lid := strings.ToLower(strings.TrimSpace(lm.ID))
		lbase, _, _ := splitAgyEffortSuffix(lid)
		lname := strings.ToLower(strings.TrimSpace(lm.Name))
		if baseID != "" && (baseID == lid || baseID == lbase || baseNoLevel == lid || baseNoLevel == lbase) {
			return true
		}
		if mName != "" && mName == lname {
			return true
		}
	}
	return false
}

const hubMagpieAccountsTTL = 60 * time.Second

// magpieAccountsFor 在确有已登录 CLI 时，从 Magpie 额度卡读取各来源的登录账号做一致性判断。
// 失败或超时返回 nil（调用方按“模型重合即重复”兜底）。
func (h *modelHub) magpieAccountsFor(ctx context.Context, st magpieStatus, refresh bool, cliInfos map[string]localCLIInfo) map[string][]string {
	need := false
	for _, id := range []string{"codex", "claude", "antigravity"} {
		if info, ok := cliInfos[id]; ok && info.Usable {
			need = true
			break
		}
	}
	if !need || h.magpie == nil || strings.TrimSpace(st.BaseURL) == "" {
		return nil
	}
	key := ""
	if h.magpie.key != nil {
		key = h.magpie.key()
	}
	return h.cachedMagpieAccounts(ctx, st.BaseURL, key, refresh)
}

func (h *modelHub) cachedMagpieAccounts(ctx context.Context, base, key string, refresh bool) map[string][]string {
	base = strings.TrimSpace(base)
	if base == "" {
		return nil
	}
	h.acctMu.Lock()
	if !refresh && h.acctCards != nil && h.acctBase == base && h.acctKey == key && time.Since(h.acctAt) < hubMagpieAccountsTTL {
		out := h.acctCards
		h.acctMu.Unlock()
		return out
	}
	h.acctMu.Unlock()
	endpoint, apiKey := magpieResolveConfig(base, key)
	qctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	client, err := newMagpieQuotaClient(endpoint, apiKey)
	if err != nil {
		return nil
	}
	res, err := client.quota(qctx, false)
	if err != nil {
		return nil
	}
	out := map[string][]string{}
	for _, card := range res.Cards {
		provider := strings.ToLower(strings.TrimSpace(card.Provider))
		if provider == "" {
			continue
		}
		acct := strings.TrimSpace(card.User)
		if acct == "" {
			acct = strings.TrimSpace(card.Alias)
		}
		if acct == "" {
			continue
		}
		dup := false
		for _, x := range out[provider] {
			if strings.EqualFold(x, acct) {
				dup = true
				break
			}
		}
		if !dup {
			out[provider] = append(out[provider], acct)
		}
	}
	h.acctMu.Lock()
	h.acctBase, h.acctKey, h.acctAt, h.acctCards = base, key, time.Now(), out
	h.acctMu.Unlock()
	return out
}
