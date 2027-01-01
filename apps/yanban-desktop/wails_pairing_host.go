package main

// Go 重写 crates/yanban-core/src/pairing/mod.rs + vault.rs + mcp.rs
// （B 类：配对 Host/单控制器、绑定保险库、远程 MCP 工具定义）。
//
// 与 Rust 版逐项对齐：邀请生成（8 位数字码、远程 MCP URL、接入指令
// 文案）、审批（点「允许」后绑定）、多助理绑定与自动生效切换、
// 失败锁定（5 次锁 10 分钟）、远程帧处理（pair 先回 pending、
// 后台等审批、重试幂等）、信箱 250ms 轮询、路由 register/bind/revoke
// 自愈、绑定落盘 JSON 形状（key 为 32 字节数组，与 serde 一致）、
// 旧版单绑定存档迁移。
//
// 差异（如实标注）：
//   - qr 字段为 null：Go 侧无 QR 编码器（与夜里第二轮产物分享同一
//     缺口），connect_link 本身可复制使用。
//   - 装配分工见 wails_pairing_assembly.go：room 是产品路径，
//     本 Host 只恢复旧绑定（分文件分 box，不抢帧），不发新邀请。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const pairingLocalPort = 3472
const pairingInvalid = "配对码已过期或无效，或授权已撤销"
const pairingTTLms = 10 * 365 * 24 * 60 * 60 * 1000
const pairingMaxAttempts = 5
const pairingLockMs = 600_000

func pairingNowMs() uint64 { return uint64(time.Now().UnixMilli()) }

// pairingNumericCode 对齐 numeric_pair_code（字节 %10，含其分布偏差，
// 与 Rust 版一致以保持行为等价）。
func pairingNumericCode(length int) (string, error) {
	if length == 0 || length > 32 {
		return "", errors.New("配对码长度无效")
	}
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i, b := range raw {
		out[i] = '0' + b%10
	}
	return string(out), nil
}

// pairingShortCode 对齐 short_pair_code。
func pairingShortCode(length int) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	if length == 0 || length > 32 {
		return "", errors.New("配对码长度无效")
	}
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, length)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

func pairingRandomHex(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// pairingRemoteMCPURL 对齐 remote_mcp_url。
func pairingRemoteMCPURL(connectAddress, token string) (string, bool) {
	base := strings.TrimRight(strings.SplitN(connectAddress, "?", 2)[0], "/")
	if origin, ok := strings.CutSuffix(base, "/yanbanAuth"); ok {
		return origin + "/yanbanMcp/mcp/" + token, true
	}
	return base + "/mcp/" + token, false
}

func pairingDefaultRelay() string {
	if v := os.Getenv("YANBAN_RELAY"); v != "" {
		if addr, err := pairingAddress(v); err == nil {
			return addr
		}
	}
	return pairingCloudDefaultRelay
}

// pairingAddress 对齐 address()：wss://、https://、主机名:端口 三形态。
func pairingAddress(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "wss://") {
		url, err := parsePairingWSSURL(trimmed)
		if err != nil {
			return "", err
		}
		return url.Canonical(), nil
	}
	if rest, ok := strings.CutPrefix(trimmed, "https://"); ok {
		authority, path := rest, ""
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			authority, path = rest[:i], rest[i:]
		}
		host := authority
		if i := strings.LastIndexByte(authority, ':'); i >= 0 {
			h, p := authority[:i], authority[i+1:]
			if p == "" || !pairingAllDigits(p) {
				return "", errors.New("中继地址端口无效")
			}
			var port int
			if _, err := fmt.Sscanf(p, "%d", &port); err != nil || port == 0 || port > 65535 {
				return "", errors.New("中继地址端口无效")
			}
			host = h
		}
		if !pairingValidHost(host) {
			return "", errors.New("中继地址主机名无效")
		}
		if len(path) > 1024 || strings.ContainsFunc(path, func(r rune) bool { return unicode.IsControl(r) || r == ' ' }) {
			return "", errors.New("中继地址路径无效")
		}
		return "https://" + authority + path, nil
	}
	const errText = "中继地址应为 主机名:端口"
	i := strings.LastIndexByte(trimmed, ':')
	if i < 0 {
		return "", errors.New(errText)
	}
	host, p := trimmed[:i], trimmed[i+1:]
	var port int
	if _, err := fmt.Sscanf(p, "%d", &port); err != nil || port == 0 || port > 65535 || !pairingValidHost(host) {
		return "", errors.New(errText)
	}
	return fmt.Sprintf("%s:%d", host, port), nil
}

func pairingAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

// pairingCodeKey 对齐 code_key：8 位数字码 → SHA256("yanban/invite/v2/<code>")。
func pairingCodeKey(code string) ([32]byte, error) {
	c := strings.TrimSpace(code)
	if len(c) != 8 || !pairingAllDigits(c) {
		return [32]byte{}, errors.New("配对码格式无效：请输入 8 位数字配对码（旧版 24 位码已失效）")
	}
	return sha256.Sum256([]byte("yanban/invite/v2/" + c)), nil
}

// --- 保险库（vault.rs） ---

type pairingVault interface {
	Read() ([]byte, bool, error)
	Write(bytes []byte) error
}

type pairingFileVault struct{ Path string }

const pairingVaultError = "无法访问配对安全存储"

// pairingProtect 对齐 vault protect：Windows 走 DPAPI（与 Rust 同一
// CryptProtectData、UI_FORBIDDEN、无机器级标志），非 Windows 原样
// （与 Rust cfg(not(windows)) 一致）。
func pairingProtect(data []byte, seal bool) ([]byte, error) {
	if runtime.GOOS != "windows" {
		return append([]byte{}, data...), nil
	}
	out, err := providerProtect(data, seal)
	if err != nil {
		return nil, errors.New(pairingVaultError)
	}
	return out, nil
}

func pairingSealBytes(data []byte) ([]byte, error)   { return pairingProtect(data, true) }
func pairingUnsealBytes(data []byte) ([]byte, error) { return pairingProtect(data, false) }

func (v pairingFileVault) Read() ([]byte, bool, error) {
	data, err := os.ReadFile(v.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || len(data) >= 65536 {
		return nil, false, errors.New(pairingVaultError)
	}
	plain, err := pairingProtect(data, false)
	if err != nil {
		return nil, false, err
	}
	return plain, true, nil
}

func (v pairingFileVault) Write(bytes []byte) error {
	dir := filepath.Dir(v.Path)
	if dir == "" || dir == "." && !strings.Contains(v.Path, string(filepath.Separator)) {
		// Rust 版要求有父目录
		if filepath.Dir(v.Path) == "." {
			dir = "."
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New(pairingVaultError)
	}
	data, err := pairingProtect(bytes, true)
	if err != nil {
		return err
	}
	suffix, err := pairingRandomHex(12)
	if err != nil {
		return errors.New(pairingVaultError)
	}
	tmp := filepath.Join(dir, ".pair-"+suffix)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.New(pairingVaultError)
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	_ = f.Close()
	if werr != nil || os.Rename(tmp, v.Path) != nil {
		_ = os.Remove(tmp)
		return errors.New(pairingVaultError)
	}
	return nil
}

// --- 绑定模型（JSON 形状与 serde 一致） ---

type pairingRemoteRoute struct {
	RouteHash string `json:"route_hash"`
	BoxHex    string `json:"box_hex"`
}

type pairingLink struct {
	Key    [32]byte            `json:"key"`
	Relay  *string             `json:"relay"`
	Port   uint16              `json:"port"`
	Remote *pairingRemoteRoute `json:"remote,omitempty"`
}

func (l pairingLink) equal(o pairingLink) bool {
	if l.Key != o.Key || l.Port != o.Port {
		return false
	}
	if (l.Relay == nil) != (o.Relay == nil) || (l.Relay != nil && *l.Relay != *o.Relay) {
		return false
	}
	if (l.Remote == nil) != (o.Remote == nil) || (l.Remote != nil && *l.Remote != *o.Remote) {
		return false
	}
	return true
}

type pairingBinding struct {
	Link      pairingLink `json:"link"`
	Assistant string      `json:"assistant"`
	Since     uint64      `json:"since"`
}

type pairingBindingSet struct {
	SchemaVersion uint32           `json:"schema_version"`
	Bindings      []pairingBinding `json:"bindings"`
	Active        *string          `json:"active"`
}

type pairingInvite struct {
	link    pairingLink
	expires uint64
	id      string
}

type pairingApproval struct {
	name     string
	link     pairingLink
	since    uint64
	decision *bool
}

type pairingHostState struct {
	invite         *pairingInvite
	approval       *pairingApproval
	bindings       []pairingBinding
	active         *string
	remoteReady    []string
	lastSeen       *uint64
	failedAttempts uint32
	lockedUntil    uint64
}

func (s *pairingHostState) links() []pairingLink {
	var out []pairingLink
	if s.invite != nil && s.invite.expires > pairingNowMs() {
		out = append(out, s.invite.link)
	}
	for _, b := range s.bindings {
		out = append(out, b.Link)
	}
	return out
}

func (s *pairingHostState) revokeExpired() {
	if s.invite != nil && pairingNowMs() >= s.invite.expires {
		s.invite = nil
	}
}

func (s *pairingHostState) registerFailedAttempt() {
	if s.invite == nil {
		return
	}
	s.failedAttempts++
	if s.failedAttempts >= pairingMaxAttempts {
		s.lockedUntil = pairingNowMs() + pairingLockMs
		s.invite = nil
	}
}

// pairingHandler 对齐 Rust Handler：(method, arguments, caller) → result。
type pairingHandler func(ctx context.Context, method string, args map[string]any, caller *string) (any, error)

type pairingHost struct {
	mu      sync.Mutex
	state   pairingHostState
	vault   pairingVault
	port    uint16
	cloud   *pairingCloudClient
	handler pairingHandler
	change  chan struct{}
}

func newPairingHost(vault pairingVault, port uint16, cloud *pairingCloudClient, handler pairingHandler) (*pairingHost, error) {
	var set pairingBindingSet
	raw, exists, err := vault.Read()
	if err != nil {
		return nil, err
	}
	if exists {
		var probe map[string]json.RawMessage
		if json.Unmarshal(raw, &probe) != nil {
			return nil, errors.New("配对记录损坏，请在本机重置配对")
		}
		switch {
		case probe["bindings"] != nil:
			if json.Unmarshal(raw, &set) != nil {
				return nil, errors.New("配对记录损坏，请在本机重置配对")
			}
		case probe["link"] != nil:
			var legacy pairingBinding
			if json.Unmarshal(raw, &legacy) != nil {
				return nil, errors.New("配对记录损坏，请在本机重置配对")
			}
			set = pairingBindingSet{SchemaVersion: 1, Bindings: []pairingBinding{legacy}, Active: &legacy.Assistant}
		}
	}
	if cloud == nil {
		cloud = newPairingCloudClient()
	}
	return &pairingHost{
		state:   pairingHostState{bindings: set.Bindings, active: set.Active},
		vault:   vault,
		port:    port,
		cloud:   cloud,
		handler: handler,
		change:  make(chan struct{}, 1),
	}, nil
}

func (h *pairingHost) notifyChange() {
	select {
	case h.change <- struct{}{}:
	default:
	}
}

func (h *pairingHost) save(bindings []pairingBinding, active *string) error {
	set := pairingBindingSet{SchemaVersion: 1, Bindings: bindings, Active: active}
	if set.Bindings == nil {
		set.Bindings = []pairingBinding{}
	}
	raw, err := json.Marshal(set)
	if err != nil {
		return errors.New("配对存储失败")
	}
	return h.vault.Write(raw)
}

func (h *pairingHost) spawnRevokeRemote(relay *string, remote *pairingRemoteRoute) {
	if relay == nil || remote == nil || !pairingCloudIsCloud(*relay) {
		return
	}
	addr, route := *relay, *remote
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = h.cloud.routeRevoke(ctx, addr, route.RouteHash, route.BoxHex)
	}()
}

func (h *pairingHost) Status() map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &h.state
	s.revokeExpired()
	online := func(l pairingLink) bool {
		if l.Remote == nil {
			return false
		}
		for _, ready := range s.remoteReady {
			if ready == l.Remote.BoxHex {
				return true
			}
		}
		return false
	}
	bindings := make([]any, 0, len(s.bindings))
	var activeBinding *pairingBinding
	for i := range s.bindings {
		b := &s.bindings[i]
		if s.active != nil && *s.active == b.Assistant {
			activeBinding = b
		}
		bindings = append(bindings, map[string]any{
			"assistant":   b.Assistant,
			"since_ms":    b.Since,
			"relay":       b.Link.Relay,
			"ready":       online(b.Link),
			"remote":      b.Link.Remote != nil,
			"route_ready": online(b.Link),
			"active":      s.active != nil && *s.active == b.Assistant,
		})
	}
	locked := s.lockedUntil > pairingNowMs()
	var lockedUntil any
	if locked {
		lockedUntil = s.lockedUntil
	}
	var pending any
	if s.invite != nil {
		pending = map[string]any{
			"expires_ms":  s.invite.expires,
			"ready":       online(s.invite.link),
			"relay":       s.invite.link.Relay,
			"invite_id":   s.invite.id,
			"remote":      s.invite.link.Remote != nil,
			"route_ready": online(s.invite.link),
		}
	}
	var approval any
	if s.approval != nil {
		approval = map[string]any{
			"assistant": s.approval.name,
			"since_ms":  s.approval.since,
			"decided":   s.approval.decision != nil,
		}
	}
	var bound any
	if activeBinding != nil {
		bound = map[string]any{
			"assistant":   activeBinding.Assistant,
			"since_ms":    activeBinding.Since,
			"relay":       activeBinding.Link.Relay,
			"ready":       online(activeBinding.Link),
			"remote":      activeBinding.Link.Remote != nil,
			"route_ready": online(activeBinding.Link),
		}
	}
	attemptsLeft := uint32(pairingMaxAttempts)
	if s.failedAttempts < attemptsLeft {
		attemptsLeft -= s.failedAttempts
	} else {
		attemptsLeft = 0
	}
	return map[string]any{
		"schema_version":   1,
		"last_seen_ms":     s.lastSeen,
		"default_relay":    pairingDefaultRelay(),
		"pending":          pending,
		"approval":         approval,
		"locked":           locked,
		"locked_until_ms":  lockedUntil,
		"attempts_left":    attemptsLeft,
		"active_assistant": s.active,
		"bindings":         bindings,
		"bound":            bound,
	}
}

// Invite 对齐 invite_for：只走云端远程 MCP，非 HTTPS 中继回落默认。
func (h *pairingHost) Invite(relay, assistant *string) (map[string]any, error) {
	relayAddr := pairingDefaultRelay()
	if relay != nil {
		if v := strings.TrimSpace(*relay); v != "" && strings.HasPrefix(v, "https://") {
			addr, err := pairingAddress(v)
			if err != nil {
				return nil, err
			}
			relayAddr = addr
		}
	}
	var assistantName *string
	if assistant != nil {
		name := strings.TrimSpace(*assistant)
		if name != "" && utf8.RuneCountInString(name) <= 48 && !strings.ContainsFunc(name, unicode.IsControl) {
			assistantName = &name
		}
	}
	h.mu.Lock()
	if h.state.lockedUntil > pairingNowMs() {
		seconds := (h.state.lockedUntil - pairingNowMs() + 999) / 1000
		h.mu.Unlock()
		return nil, fmt.Errorf("配对尝试次数过多，已锁定，请约 %d 秒后再试", seconds)
	}
	h.state.failedAttempts = 0
	h.state.lockedUntil = 0
	h.mu.Unlock()

	code, err := pairingNumericCode(8)
	if err != nil {
		return nil, err
	}
	expires := pairingNowMs() + pairingTTLms
	idSuffix, err := pairingRandomHex(6)
	if err != nil {
		return nil, err
	}
	inviteID := "YANBAN-" + strings.ToUpper(idSuffix)
	tokenRaw := make([]byte, 32)
	if _, err := rand.Read(tokenRaw); err != nil {
		return nil, err
	}
	token := base64.RawURLEncoding.EncodeToString(tokenRaw)
	routeHash := hex.EncodeToString(sha256Sum([]byte(token)))
	boxHex := hex.EncodeToString(sha256Sum([]byte("yanban/mcp/box/v1/" + token)))[:32]
	url, httpEntry := pairingRemoteMCPURL(relayAddr, token)
	note := ""
	if !httpEntry {
		note = "\n提示：当前中继地址不是默认 CloudBase 形态，远程 MCP URL 回退为 <中继地址>/mcp/<token>；请确认已部署 yanbanMcp HTTP 云函数。"
	}
	codeKey, err := pairingCodeKey(code)
	if err != nil {
		return nil, err
	}
	relayCopy := relayAddr
	link := pairingLink{
		Key:    codeKey,
		Relay:  &relayCopy,
		Port:   h.port,
		Remote: &pairingRemoteRoute{RouteHash: routeHash, BoxHex: boxHex},
	}
	connectLink := fmt.Sprintf("yanban://pair?addr=%s&id=%s", relayAddr, inviteID)
	assistantLine := ""
	if assistantName != nil {
		assistantLine = fmt.Sprintf("助理名称：%s\n", *assistantName)
	}
	instruction := fmt.Sprintf(
		"研伴接入指令\n专属标识：%s\n%s远程 MCP URL（专属连接地址，不要外传）：%s\n接入方法：在助理的连接器里添加远程 MCP 服务器（No authentication，无需认证），URL 填上面的远程 MCP URL；再调用 pair，只带助理名称并确认（confirm=true），不需要配对码、研伴没有邀请码；连接一直有效，用户在研伴界面点「允许」后，再次调用 pair 即完成配对。%s",
		inviteID, assistantLine, url, note)

	h.mu.Lock()
	old := h.state.invite
	h.state.invite = &pairingInvite{link: link, expires: expires, id: inviteID}
	h.mu.Unlock()
	if old != nil {
		h.spawnRevokeRemote(old.link.Relay, old.link.Remote)
	}
	h.notifyChange()
	return map[string]any{
		"code":               code,
		"instruction":        instruction,
		"remote_instruction": instruction,
		"remote_url":         url,
		"invite_id":          inviteID,
		"connect_address":    relayAddr,
		"connect_link":       connectLink,
		"qr":                 nil, // Go 无 QR 编码器，如实为 null
		"expires_ms":         expires,
	}, nil
}

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

func (h *pairingHost) BindingName() *string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state.active
}

func (h *pairingHost) BindingNames() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make([]string, 0, len(h.state.bindings))
	for _, b := range h.state.bindings {
		names = append(names, b.Assistant)
	}
	return names
}

func (h *pairingHost) BindingReady() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.active == nil {
		return false
	}
	for _, b := range h.state.bindings {
		if b.Assistant == *h.state.active && b.Link.Remote != nil {
			for _, ready := range h.state.remoteReady {
				if ready == b.Link.Remote.BoxHex {
					return true
				}
			}
		}
	}
	return false
}

// Clear 对齐 clear(unbind)。
func (h *pairingHost) Clear(unbind bool) error {
	h.mu.Lock()
	type revokedRoute struct {
		relay  *string
		remote pairingRemoteRoute
	}
	var revoked []revokedRoute
	if h.state.invite != nil && h.state.invite.link.Remote != nil {
		revoked = append(revoked, revokedRoute{h.state.invite.link.Relay, *h.state.invite.link.Remote})
	}
	if unbind {
		for _, b := range h.state.bindings {
			if b.Link.Remote != nil {
				revoked = append(revoked, revokedRoute{b.Link.Relay, *b.Link.Remote})
			}
		}
		if err := h.save(nil, nil); err != nil {
			h.mu.Unlock()
			return err
		}
		h.state.bindings = nil
		h.state.active = nil
		h.state.lastSeen = nil
	}
	h.state.invite = nil
	h.state.approval = nil
	h.mu.Unlock()
	for _, r := range revoked {
		route := r.remote
		h.spawnRevokeRemote(r.relay, &route)
	}
	h.notifyChange()
	return nil
}

// Approve 对齐 approve(allow)。
func (h *pairingHost) Approve(allow bool) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.approval == nil {
		return nil, errors.New("当前没有等待确认的助理连接请求")
	}
	h.state.approval.decision = &allow
	name := h.state.approval.name
	h.notifyChange()
	return map[string]any{"assistant": name, "allowed": allow}, nil
}

func pairingAssistantArg(args map[string]any) (string, bool) {
	name, _ := args["assistant"].(string)
	name = strings.TrimSpace(name)
	confirm, _ := args["confirm"].(bool)
	ok := name != "" && utf8.RuneCountInString(name) <= 48 &&
		!strings.ContainsFunc(name, unicode.IsControl) && confirm
	return name, ok
}

func (h *pairingHost) requestApproval(link pairingLink, args map[string]any) error {
	name, ok := pairingAssistantArg(args)
	if !ok {
		return errors.New("请在助理侧确认全功能访问并提供助理名称")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &h.state
	s.revokeExpired()
	if s.lockedUntil > pairingNowMs() {
		seconds := (s.lockedUntil - pairingNowMs() + 999) / 1000
		return fmt.Errorf("配对尝试次数过多，已锁定，请约 %d 秒后再试", seconds)
	}
	if s.invite == nil || !s.invite.link.equal(link) {
		s.registerFailedAttempt()
		return errors.New(pairingInvalid)
	}
	if s.approval != nil && s.approval.decision == nil {
		return errors.New("已有助理连接请求等待研伴确认，请稍后再试")
	}
	s.approval = &pairingApproval{name: name, link: link, since: pairingNowMs()}
	h.notifyChange()
	return nil
}

func (h *pairingHost) waitApproval(ctx context.Context, link pairingLink) error {
	deadline := pairingNowMs() + 120_000
	for {
		h.mu.Lock()
		approval := h.state.approval
		switch {
		case approval != nil && approval.link.equal(link):
			switch {
			case approval.decision != nil && *approval.decision:
				h.mu.Unlock()
				return nil
			case approval.decision != nil && !*approval.decision:
				h.state.approval = nil
				h.state.invite = nil
				h.mu.Unlock()
				h.notifyChange()
				return errors.New("研伴已拒绝本次助理连接")
			}
		default:
			h.mu.Unlock()
			return errors.New("连接请求已被取消")
		}
		h.mu.Unlock()
		if pairingNowMs() >= deadline {
			h.mu.Lock()
			if h.state.approval != nil && h.state.approval.link.equal(link) {
				h.state.approval = nil
			}
			h.mu.Unlock()
			h.notifyChange()
			return errors.New("等待研伴确认超时，请重新扫码连接")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// RevokeAssistant 对齐 revoke_assistant。
func (h *pairingHost) RevokeAssistant(name string) (bool, error) {
	h.mu.Lock()
	var removedBinding *pairingBinding
	kept := h.state.bindings[:0]
	// 先找被删绑定（复制），再过滤
	for i := range h.state.bindings {
		if h.state.bindings[i].Assistant == name {
			b := h.state.bindings[i]
			removedBinding = &b
		}
	}
	before := len(h.state.bindings)
	filtered := make([]pairingBinding, 0, before)
	for _, b := range h.state.bindings {
		if b.Assistant != name {
			filtered = append(filtered, b)
		}
	}
	_ = kept
	h.state.bindings = filtered
	if h.state.active != nil && *h.state.active == name {
		h.state.active = nil
	}
	removed := len(filtered) != before
	if removed {
		if err := h.save(h.state.bindings, h.state.active); err != nil {
			h.mu.Unlock()
			return false, err
		}
	}
	h.mu.Unlock()
	if removedBinding != nil {
		h.spawnRevokeRemote(removedBinding.Link.Relay, removedBinding.Link.Remote)
	}
	if removed {
		h.notifyChange()
	}
	return removed, nil
}

// ActivateAssistant 对齐 activate_assistant。
func (h *pairingHost) ActivateAssistant(name string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	found := false
	for _, b := range h.state.bindings {
		if b.Assistant == name {
			found = true
		}
	}
	if !found {
		return errors.New("该助理尚未连接，无法设为生效")
	}
	h.state.active = &name
	if err := h.save(h.state.bindings, &name); err != nil {
		return err
	}
	h.notifyChange()
	return nil
}

// Deactivate 对齐 deactivate。
func (h *pairingHost) Deactivate() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.active != nil {
		h.state.active = nil
		if err := h.save(h.state.bindings, nil); err != nil {
			return err
		}
		h.notifyChange()
	}
	return nil
}

func (h *pairingHost) confirm(link pairingLink, args map[string]any) (map[string]any, error) {
	name, ok := pairingAssistantArg(args)
	if !ok {
		return nil, errors.New("请在助理侧确认全功能访问并提供助理名称")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	s := &h.state
	s.revokeExpired()
	if s.lockedUntil > pairingNowMs() {
		seconds := (s.lockedUntil - pairingNowMs() + 999) / 1000
		return nil, fmt.Errorf("配对尝试次数过多，已锁定，请约 %d 秒后再试", seconds)
	}
	if s.invite == nil || !s.invite.link.equal(link) {
		s.registerFailedAttempt()
		return nil, errors.New(pairingInvalid)
	}
	paired := link
	if _, err := rand.Read(paired.Key[:]); err != nil {
		return nil, errors.New("系统随机数失败")
	}
	binding := pairingBinding{Link: paired, Assistant: name, Since: pairingNowMs()}
	filtered := make([]pairingBinding, 0, len(s.bindings)+1)
	for _, b := range s.bindings {
		if b.Assistant != name {
			filtered = append(filtered, b)
		}
	}
	s.bindings = append(filtered, binding)
	s.active = &binding.Assistant
	if err := h.save(s.bindings, s.active); err != nil {
		return nil, err
	}
	keyBytes := make([]int, 32)
	for i, b := range binding.Link.Key {
		keyBytes[i] = int(b)
	}
	reply := map[string]any{
		"key": keyBytes, "assistant": binding.Assistant,
		"since_ms": binding.Since, "active": true,
	}
	s.invite = nil
	s.approval = nil
	s.failedAttempts = 0
	s.lockedUntil = 0
	now := pairingNowMs()
	s.lastSeen = &now
	h.notifyChange()
	return reply, nil
}

func (h *pairingHost) authorized(link pairingLink) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range h.state.bindings {
		if b.Link.equal(link) {
			return true
		}
	}
	return false
}

// handle 对齐 Host::handle：pair 走审批+确认；其余校验绑定、
// 调用者自动成为生效助理、在途撤销即中断。
func (h *pairingHost) handle(ctx context.Context, link pairingLink, req map[string]any) (any, error) {
	method, _ := req["name"].(string)
	if method == "" {
		return nil, errors.New("缺少工具名")
	}
	args, _ := req["arguments"].(map[string]any)
	if args == nil {
		if req["arguments"] == nil {
			args = map[string]any{}
		} else {
			return nil, errors.New("工具参数无效")
		}
	}
	if method == "pair" {
		if err := h.requestApproval(link, args); err != nil {
			return nil, err
		}
		if err := h.waitApproval(ctx, link); err != nil {
			return nil, err
		}
		return h.confirm(link, args)
	}
	h.mu.Lock()
	var caller *string
	for i := range h.state.bindings {
		if h.state.bindings[i].Link.equal(link) {
			name := h.state.bindings[i].Assistant
			caller = &name
		}
	}
	if caller == nil {
		h.mu.Unlock()
		return nil, errors.New(pairingInvalid)
	}
	if h.state.active == nil || *h.state.active != *caller {
		h.state.active = caller
		bindings := append([]pairingBinding{}, h.state.bindings...)
		h.mu.Unlock()
		_ = h.save(bindings, caller)
		h.notifyChange()
		h.mu.Lock()
	}
	now := pairingNowMs()
	h.state.lastSeen = &now
	h.mu.Unlock()

	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := h.handler(ctx, method, args, caller)
		done <- result{value, err}
	}()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case r := <-done:
			if !h.authorized(link) {
				return nil, errors.New(pairingInvalid)
			}
			return r.value, r.err
		case <-ticker.C:
			if !h.authorized(link) {
				return nil, errors.New(pairingInvalid)
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (h *pairingHost) remotePairRetry(boxHex string, args map[string]any) (map[string]any, bool) {
	if confirm, _ := args["confirm"].(bool); !confirm {
		return nil, false
	}
	name, _ := args["assistant"].(string)
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, b := range h.state.bindings {
		if b.Assistant == name && b.Link.Remote != nil && b.Link.Remote.BoxHex == boxHex {
			keyBytes := make([]int, 32)
			for i, v := range b.Link.Key {
				keyBytes[i] = int(v)
			}
			return map[string]any{
				"key": keyBytes, "assistant": b.Assistant, "since_ms": b.Since,
				"active": h.state.active != nil && *h.state.active == b.Assistant,
			}, true
		}
	}
	return nil, false
}

// handleRemoteRequest 对齐 handle_remote_request。
func (h *pairingHost) handleRemoteRequest(ctx context.Context, addr, boxHex string, req map[string]any) (any, error) {
	method, _ := req["name"].(string)
	args, _ := req["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	if method == "pair" {
		if reply, ok := h.remotePairRetry(boxHex, args); ok {
			return reply, nil
		}
	}
	h.mu.Lock()
	h.state.revokeExpired()
	var link *pairingLink
	for _, l := range h.state.links() {
		if l.Remote != nil && l.Remote.BoxHex == boxHex {
			found := l
			link = &found
			break
		}
	}
	h.mu.Unlock()
	if link == nil {
		return nil, errors.New(pairingInvalid)
	}
	if method == "pair" {
		h.mu.Lock()
		pending := h.state.approval != nil && h.state.approval.link.equal(*link) &&
			(h.state.approval.decision == nil || *h.state.approval.decision)
		h.mu.Unlock()
		if !pending {
			if err := h.requestApproval(*link, args); err != nil {
				return nil, err
			}
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 130*time.Second)
				defer cancel()
				if h.waitApproval(bg, *link) == nil {
					if _, err := h.confirm(*link, args); err == nil {
						h.bindRemoteRoute(bg, addr, boxHex)
					}
				}
			}()
		}
		name, _ := args["assistant"].(string)
		return map[string]any{
			"pending":   true,
			"assistant": strings.TrimSpace(name),
			"message":   "已发出连接请求，请在研伴界面点「允许」后再次调用 pair 完成配对",
		}, nil
	}
	return h.handle(ctx, *link, req)
}

func (h *pairingHost) bindRemoteRoute(ctx context.Context, addr, boxHex string) {
	h.mu.Lock()
	var route *pairingRemoteRoute
	var assistant string
	for _, b := range h.state.bindings {
		if b.Link.Remote != nil && b.Link.Remote.BoxHex == boxHex {
			r := *b.Link.Remote
			route = &r
			assistant = b.Assistant
		}
	}
	h.mu.Unlock()
	if route != nil {
		_ = h.cloud.routeRegister(ctx, addr, route.RouteHash, route.BoxHex, 0, true, assistant)
		_ = h.cloud.routeBind(ctx, addr, route.RouteHash, route.BoxHex, assistant)
	}
}

// SyncPendingRemote 对齐 sync_pending_remote（启动自愈）。
func (h *pairingHost) SyncPendingRemote(ctx context.Context) error {
	type job struct {
		addr      string
		route     pairingRemoteRoute
		expires   uint64
		assistant *string
	}
	h.mu.Lock()
	h.state.revokeExpired()
	var jobs []job
	if h.state.invite != nil {
		l := h.state.invite.link
		if l.Relay != nil && l.Remote != nil && pairingCloudIsCloud(*l.Relay) {
			jobs = append(jobs, job{*l.Relay, *l.Remote, h.state.invite.expires, nil})
		}
	}
	for _, b := range h.state.bindings {
		if b.Link.Relay != nil && b.Link.Remote != nil && pairingCloudIsCloud(*b.Link.Relay) {
			name := b.Assistant
			jobs = append(jobs, job{*b.Link.Relay, *b.Link.Remote, 0, &name})
		}
	}
	h.mu.Unlock()
	var firstErr error
	for _, j := range jobs {
		var err error
		if j.assistant != nil {
			err = h.cloud.routeRegister(ctx, j.addr, j.route.RouteHash, j.route.BoxHex, 0, true, *j.assistant)
			if err == nil {
				err = h.cloud.routeBind(ctx, j.addr, j.route.RouteHash, j.route.BoxHex, *j.assistant)
			}
		} else {
			err = h.cloud.routeRegister(ctx, j.addr, j.route.RouteHash, j.route.BoxHex, j.expires, false, "")
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (h *pairingHost) serveRemoteFrame(ctx context.Context, addr, boxHex string, frame pairingCloudFrame) {
	decoded, err := base64.StdEncoding.DecodeString(frame.Data)
	if err != nil {
		return
	}
	var req map[string]any
	if json.Unmarshal(decoded, &req) != nil {
		return
	}
	reqID, _ := req["req_id"].(string)
	toolReq := map[string]any{"name": req["name"], "arguments": req["arguments"]}
	callCtx, cancel := context.WithTimeout(ctx, 310*time.Second)
	result, callErr := h.handleRemoteRequest(callCtx, addr, boxHex, toolReq)
	cancel()
	if callCtx.Err() == context.DeadlineExceeded && callErr != nil {
		callErr = errors.New("操作超时，请先查询状态")
	}
	var res map[string]any
	if callErr != nil {
		res = map[string]any{"req_id": reqID, "error": callErr.Error()}
	} else {
		res = map[string]any{"req_id": reqID, "result": result}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return
	}
	putCtx, putCancel := context.WithTimeout(ctx, 10*time.Second)
	defer putCancel()
	_ = h.cloud.put(putCtx, addr, boxHex, "h", frame.SID, 1, raw)
}

func (h *pairingHost) listenRemote(ctx context.Context, addr, boxHex string, stop <-chan struct{}) {
	for {
		frames, err := h.cloud.poll(ctx, addr, boxHex, "h")
		if err == nil {
			h.mu.Lock()
			found := false
			for _, ready := range h.state.remoteReady {
				if ready == boxHex {
					found = true
				}
			}
			if !found {
				h.state.remoteReady = append(h.state.remoteReady, boxHex)
			}
			h.mu.Unlock()
			if len(frames) > 0 {
				ids := make([]string, 0, len(frames))
				for _, frame := range frames {
					ids = append(ids, frame.ID)
					if strings.HasPrefix(frame.SID, "mcp") {
						go h.serveRemoteFrame(ctx, addr, boxHex, frame)
					}
				}
				_ = h.cloud.ack(ctx, addr, boxHex, ids)
			}
		} else {
			h.mu.Lock()
			kept := h.state.remoteReady[:0]
			for _, ready := range h.state.remoteReady {
				if ready != boxHex {
					kept = append(kept, ready)
				}
			}
			h.state.remoteReady = kept
			h.mu.Unlock()
		}
		select {
		case <-stop:
			h.mu.Lock()
			kept := h.state.remoteReady[:0]
			for _, ready := range h.state.remoteReady {
				if ready != boxHex {
					kept = append(kept, ready)
				}
			}
			h.state.remoteReady = kept
			h.mu.Unlock()
			return
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Start 对齐 Host::start：只监听云端远程 MCP 信箱。
func (h *pairingHost) Start(ctx context.Context) {
	for {
		go func() { _ = h.SyncPendingRemote(ctx) }()
		h.mu.Lock()
		h.state.revokeExpired()
		type remoteJob struct{ addr, boxHex string }
		var jobs []remoteJob
		for _, l := range h.state.links() {
			if l.Relay != nil && l.Remote != nil && pairingCloudIsCloud(*l.Relay) {
				jobs = append(jobs, remoteJob{*l.Relay, l.Remote.BoxHex})
			}
		}
		var expiry *uint64
		if h.state.invite != nil {
			e := h.state.invite.expires
			expiry = &e
		}
		h.mu.Unlock()
		stop := make(chan struct{})
		for _, job := range jobs {
			go h.listenRemote(ctx, job.addr, job.boxHex, stop)
		}
		if expiry != nil {
			wait := time.Duration(int64(*expiry)-int64(pairingNowMs())) * time.Millisecond
			if wait < 0 {
				wait = 0
			}
			select {
			case <-h.change:
			case <-time.After(wait):
				h.notifyChange()
			case <-ctx.Done():
				close(stop)
				return
			}
		} else {
			select {
			case <-h.change:
			case <-ctx.Done():
				close(stop)
				return
			}
		}
		close(stop)
	}
}

// pairingMCPTools 对齐 pairing/mcp.rs tools()（与云函数 lib/mcp.js 一致）。
func pairingMCPTools() []map[string]any {
	tool := func(name, desc string, props map[string]any, required []string) map[string]any {
		if required == nil {
			required = []string{}
		}
		return map[string]any{
			"name": name, "description": desc,
			"inputSchema": map[string]any{
				"type": "object", "properties": props,
				"required": required, "additionalProperties": false,
			},
		}
	}
	id := map[string]any{"type": "integer", "minimum": 1}
	text := map[string]any{"type": "string", "minLength": 1}
	textArray := map[string]any{"type": "array", "items": text}
	submit := map[string]any{
		"prompt": text, "request_id": text, "channel_id": text, "model": text,
		"expert_id": text, "skill_ids": textArray, "connector_ids": textArray,
		"library_item_ids": textArray,
	}
	next := map[string]any{}
	for k, v := range submit {
		next[k] = v
	}
	next["task_id"] = id
	return []map[string]any{
		tool("pair", "确认授予本助理研伴全部业务功能权限。仅在用户明确同意后提供助理名称并把 confirm 设为 true，不需要配对码、研伴没有邀请码。已通过专属远程 MCP URL 连接；首次调用会请用户在研伴界面点「允许」，点完后再次调用 pair 即完成配对。",
			map[string]any{"assistant": map[string]any{"type": "string", "maxLength": 48}, "confirm": map[string]any{"type": "boolean", "const": true}},
			[]string{"assistant", "confirm"}),
		tool("status", "验证当前配对并读取能力与版本", map[string]any{}, nil),
		tool("list_windows", "列出项目与任务窗口、状态、并发及排队数", map[string]any{}, nil),
		tool("new_window", "创建窗口并派发首条指令，返回 task_id。request_id 用于重复请求去重。", submit, []string{"prompt", "request_id"}),
		tool("send_instruction", "向指定窗口发送后续指令，沿用模型及选择，重试须用相同 request_id。", next, []string{"task_id", "prompt", "request_id"}),
		tool("read_result", "读取指定窗口的消息、结果和验收状态", map[string]any{"task_id": id}, []string{"task_id"}),
		tool("wait_complete", "短轮询等待窗口结束或暂停：单次最多等约 12 秒，超时返回仍在运行的当前状态（不是失败、不取消任务），重复调用续等。",
			map[string]any{"task_id": id, "timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": 12000}},
			[]string{"task_id"}),
		tool("collab_message_send", "助理小房间群聊：接入研伴的助理自动进房间。无 mentions 时全体可见；mentions 传成员名或 Owner/主人 只发给被点名者；只在你收到 @ 或处于当前工作轮次时回复。最终结果由 lead 发一条：result=true 且正文以 @主人 开头，不再刷屏汇报；内部不客套，涉及写入按需挂起审批。",
			map[string]any{"text": text, "to": map[string]any{"type": "string", "maxLength": 48}, "mentions": textArray, "result": map[string]any{"type": "boolean"}, "operation_id": map[string]any{"type": "string", "maxLength": 96}, "reply_to": map[string]any{"type": "integer", "minimum": 0}}, []string{"text"}),
		tool("collab_message_list", "读取助理小房间消息流、成员名单与协作规则 rules。since_id 传上次 latest_id 只读新消息。",
			map[string]any{"since_id": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200}}, nil),
		tool("collab_status", "查询多助理协作状态：成员、生效助理、协作任务、共享记忆、任务进度 progress、待审批 approvals 与协作规则 rules（含 @ 回复范围与 result 汇报约定）。", map[string]any{}, nil),
		tool("list_actions", "列出研伴当前支持的业务操作、开关和参数", map[string]any{}, nil),
		tool("action", "调用 list_actions 返回的操作。参数名用 snake_case，遵循研伴本机权限及确认约束。",
			map[string]any{"action": text, "params": map[string]any{"type": "object"}}, []string{"action", "params"}),
	}
}
