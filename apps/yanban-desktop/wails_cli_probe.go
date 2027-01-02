package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// 本机 CLI 提供方：检测 / 一键后台安装 / 无黑窗登录 / 独立授权目录 / 真模型目录。
// 只保留主人实际使用的三家：Codex CLI、Claude Code、Antigravity CLI(agy)。
// Pi、OpenCode 的后端入口已删除。
type supportedCLI struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Detected      bool       `json:"detected"`
	Version       string     `json:"version,omitempty"`
	Login         string     `json:"login"`                 // logged_in | not_logged_in | unknown | not_installed
	NextAction    string     `json:"next_action,omitempty"` // install | login | retry_probe | refresh_models
	NextStep      string     `json:"next_step,omitempty"`   // 人话下一步说明
	Detail        string     `json:"detail,omitempty"`
	Models        []cliModel `json:"models"`
	HasKey        bool       `json:"has_key"`
	KeyBackfilled bool       `json:"key_backfilled,omitempty"`
	KeySource     string     `json:"key_source,omitempty"`
	Installed     bool       `json:"installed"`
	Usable        bool       `json:"usable"`
}

type cliModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Efforts 非空表示该 CLI 把思考档位编码在模型名后缀里（Antigravity CLI：
	// gemini-4-neon-low/-medium/-high/-xhigh）。同一基础模型只返回一条模型展示，
	// 档位由「思考强度」滑杆选择，对话时按所选档位拼回带后缀的变体模型 ID。
	Efforts       []modelEffort `json:"efforts,omitempty"`
	DefaultEffort string        `json:"default_effort,omitempty"`
	// Codex Fast 加速：Codex CLI 模型目录自带的 service_tiers / additional_speed_tiers 原样透传。
	ServiceTiers         []serviceTierMeta `json:"service_tiers,omitempty"`
	AdditionalSpeedTiers []string          `json:"additional_speed_tiers,omitempty"`
}

type cliSpec struct {
	id, name, cmd string
	npmPackage    string // 非空走 npm 全局安装；空走官方安装脚本
	loginArgs     []string
}

var cliSpecs = []cliSpec{
	{id: "codex", name: "Codex CLI", cmd: "codex", npmPackage: "@openai/codex", loginArgs: []string{"login"}},
	{id: "claude", name: "Claude Code", cmd: "claude", npmPackage: "@anthropic-ai/claude-code", loginArgs: []string{"auth", "login"}},
	{id: "antigravity", name: "Antigravity CLI", cmd: "agy", loginArgs: []string{"login", "--no-browser"}},
}

func cliSpecByID(id string) (cliSpec, bool) {
	for _, s := range cliSpecs {
		if s.id == id {
			return s, true
		}
	}
	return cliSpec{}, false
}

// cliLookPath 在 PATH 与各官方安装目录里找命令（刚装完 PATH 未刷新也能检测到）。
func cliLookPath(cmd string) (string, error) {
	if p, err := exec.LookPath(cmd); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	var dirs []string
	if appData := os.Getenv("APPDATA"); appData != "" {
		dirs = append(dirs, filepath.Join(appData, "npm"))
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "agy", "bin"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	exts := []string{""}
	if runtime.GOOS == "windows" {
		if cmd == "agy" {
			exts = []string{".exe", ".cmd", ".bat", ""}
		} else {
			exts = []string{".cmd", ".exe", ".bat", ""}
		}
	}
	for _, d := range dirs {
		for _, ext := range exts {
			p := filepath.Join(d, cmd+ext)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

// cliProbe performs detection only (fast, no subprocess). Kept for callers
// that just need install state; full status including login/models is in cliManager.
func cliProbe(look func(string) (string, error)) []supportedCLI {
	if look == nil {
		look = cliLookPath
	}
	out := make([]supportedCLI, 0, len(cliSpecs))
	for _, s := range cliSpecs {
		path, e := look(s.cmd)
		detected := e == nil && filepath.IsAbs(path)
		login := "not_installed"
		if detected {
			login = "unknown"
		}
		row := supportedCLI{ID: s.id, Name: s.name, Detected: detected, Installed: detected, Login: login, Models: []cliModel{}}
		if detected {
			row.NextAction, row.NextStep = "retry_probe", "调用 cli_status 探测登录状态与真实模型"
		} else {
			row.NextAction, row.NextStep = "install", "点击安装 "+s.name
		}
		out = append(out, row)
	}
	return out
}

func runInstallCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := hiddenCommand(ctx, name, args...)
	cmd.Stdin = nil
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > 2000 {
		text = text[len(text)-2000:]
	}
	if err != nil {
		return text, fmt.Errorf("%s 执行失败：%w", name, err)
	}
	return text, nil
}

// ensureNPM 缺 Node.js/npm 时用 winget 装官方 Node.js LTS，返回 npm 路径。
func ensureNPM(ctx context.Context) (string, error) {
	if p, err := exec.LookPath("npm"); err == nil {
		return p, nil
	}
	if runtime.GOOS != "windows" {
		return "", fmt.Errorf("未检测到 Node.js/npm，请先安装 Node.js LTS 后再点安装")
	}
	winget, err := exec.LookPath("winget")
	if err != nil {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			cand := filepath.Join(local, "Microsoft", "WindowsApps", "winget.exe")
			if _, e := os.Stat(cand); e == nil {
				winget, err = cand, nil
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("未检测到 Node.js/npm，且系统没有 winget，无法自动安装；请先安装 Node.js LTS 后再点安装")
	}
	if _, err := runInstallCommand(ctx, winget, "install", "--id", "OpenJS.NodeJS.LTS", "-e",
		"--accept-package-agreements", "--accept-source-agreements", "--silent"); err != nil {
		return "", fmt.Errorf("自动安装 Node.js LTS 失败（%v），请手动安装 Node.js 后重试", err)
	}
	for _, cand := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "nodejs", "npm.cmd"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "nodejs", "npm.cmd"),
	} {
		if _, e := os.Stat(cand); e == nil {
			return cand, nil
		}
	}
	if p, err := exec.LookPath("npm"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("Node.js 已安装但没找到 npm，请重启研伴后再点安装")
}

func cliInstall(ctx context.Context, spec cliSpec) (string, error) {
	if spec.npmPackage != "" {
		npm, err := ensureNPM(ctx)
		if err != nil {
			return "", err
		}
		return runInstallCommand(ctx, npm, "install", "-g", spec.npmPackage)
	}
	// Antigravity：Google 官方清单 + 校验下载 + 隐藏环境设置（见 wails_cli_install.go）。
	return cliInstallAntigravity(ctx)
}

// ---------------- manager ----------------

type cliManager struct {
	authRoot string
	look     func(string) (string, error)

	mu       sync.Mutex
	cache    map[string]supportedCLI
	cacheAt  time.Time
	sessions map[string]*cliLoginSession

	// BATCH15: 登录轮询与超时（测试可缩短）。
	loginTimeout time.Duration
	loginPoll    time.Duration
	// 登录凭据文件快轮询间隔（只 stat 授权目录，不开子进程）与
	// 登录状态进程探测的节流间隔（避免每轮轮询都起 CLI 子进程）。
	loginFastPoll    time.Duration
	loginProcessPoll time.Duration

	// 全量探测去重：并发请求共享同一次探测，避免重复起一批 CLI 子进程；
	// gen 在 invalidate 时递增，旧探测结果不写回已失效的缓存。
	inflight chan struct{}
	gen      uint64

	// 单个 CLI 的行级时间戳与后台刷新去重：持久化快照/内存缓存命中后立即返回，
	// 过期或缺失的 CLI 由后台并行探测补齐，慢 CLI（Antigravity 联网取目录约数秒）
	// 不再阻塞 Codex 等已就绪结果。
	cacheRowAt  map[string]time.Time
	cacheLoaded bool
	refreshing  map[string]bool

	// 最近一次 Antigravity 探测到的合并模型（基础模型 ID → 带 Efforts 的条目）。
	// 对话时用它把「基础模型 + 思考档位」还原成 agy 认识的具体变体模型 ID。
	agyModels map[string]cliModel
}

const (
	// cliProbeTTL 是 CLI 状态/模型行的缓存有效期；过期后仍先返回旧快照并后台刷新。
	cliProbeTTL = 10 * time.Minute
	// cliColdProbeBudget 是完全没有缓存时单次列表请求愿意等待的最长时间，
	// 超过后先返回已完成的 CLI（如 Codex 约 0.1–0.2 秒），其余在后台补完并持久化。
	cliColdProbeBudget = 400 * time.Millisecond
	// cliStatusCacheVersion 是磁盘快照格式版本。
	cliStatusCacheVersion = 1
)

func defaultCLIAuthRoot() string {
	if v := strings.TrimSpace(os.Getenv("YANBAN_CLI_AUTH_DIR")); v != "" {
		return v
	}
	dir, e := os.UserConfigDir()
	if e != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "cn.yanban.app", "cli-auth")
}

func newCLIManager(authRoot string, look func(string) (string, error)) *cliManager {
	if look == nil {
		look = cliLookPath
	}
	if authRoot == "" {
		authRoot = defaultCLIAuthRoot()
	}
	return &cliManager{authRoot: authRoot, look: look, cache: map[string]supportedCLI{}, sessions: map[string]*cliLoginSession{},
		cacheRowAt: map[string]time.Time{}, refreshing: map[string]bool{},
		loginTimeout: 3 * time.Minute, loginPoll: 750 * time.Millisecond,
		loginFastPoll: 120 * time.Millisecond, loginProcessPoll: 1200 * time.Millisecond}
}

func (m *cliManager) homeDir(id string) string { return filepath.Join(m.authRoot, id) }
func (m *cliManager) workDir(id string) string {
	dir := filepath.Join(m.homeDir(id), "workspace")
	_ = os.MkdirAll(dir, 0700)
	return dir
}

// isolatedEnv builds a child environment with a private authorization
// directory per CLI so 研伴登录/配置不挤占用户本机 CLI 的登录状态。
func (m *cliManager) isolatedEnv(id string) []string {
	home := m.homeDir(id)
	_ = os.MkdirAll(home, 0700)
	block := map[string]bool{
		"CLAUDE_CONFIG_DIR": true, "CODEX_HOME": true, "YANBAN_CLI_ISOLATED": true,
	}
	if id == "antigravity" {
		for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
			block[k] = true
		}
	}
	env := []string{}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if block[strings.ToUpper(k)] {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "YANBAN_CLI_ISOLATED=1")
	switch id {
	case "claude":
		dir := filepath.Join(home, "config")
		_ = os.MkdirAll(dir, 0700)
		env = append(env, "CLAUDE_CONFIG_DIR="+dir)
	case "codex":
		dir := filepath.Join(home, "config")
		_ = os.MkdirAll(dir, 0700)
		env = append(env, "CODEX_HOME="+dir)
	case "antigravity":
		env = append(env,
			"HOME="+home,
			"USERPROFILE="+home,
			"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
			"APPDATA="+filepath.Join(home, "AppData", "Roaming"),
			"LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"),
			"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		)
		_ = os.MkdirAll(filepath.Join(home, "AppData", "Roaming"), 0700)
		_ = os.MkdirAll(filepath.Join(home, "AppData", "Local"), 0700)
	}
	// 设置·模型里配置的环境变量最后注入（覆盖同名系统变量；
	// 隔离目录类变量在保存时已被拒绝，不会挤掉本机登录）。
	for _, e := range m.cliConfig(id).Env {
		env = append(env, e.Key+"="+e.Value)
	}
	return env
}

func runHiddenOutput(ctx context.Context, exe string, args []string, env []string, dir string, timeout time.Duration) (string, int, error) {
	return runHiddenOutputMax(ctx, exe, args, env, dir, timeout, 128<<10)
}

func runHiddenOutputMax(ctx context.Context, exe string, args []string, env []string, dir string, timeout time.Duration, maxOut int) (string, int, error) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := hiddenCommand(cctx, exe, args...)
	if env != nil {
		cmd.Env = env
	}
	if dir != "" {
		cmd.Dir = dir
	}
	var out strings.Builder
	cmd.Stdout = &limitedWriter{w: &out, n: maxOut}
	cmd.Stderr = &limitedWriter{w: &out, n: 16 << 10}
	cmd.Stdin = nil
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return strings.TrimSpace(out.String()), code, err
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	n, err := l.w.Write(p)
	l.n -= n
	return n, err
}

var cliVersionRe = regexp.MustCompile(`[0-9]+\.[0-9]+(\.[0-9]+)?([-+][A-Za-z0-9._-]+)?`)
var cliURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)
var claudeAliasRe = regexp.MustCompile(`'([a-z][a-z0-9._-]{1,30})'`)
var modelIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{1,99}$`)

func sanitizeVersion(out string) string {
	if m := cliVersionRe.FindString(out); m != "" {
		return m
	}
	line := strings.Split(strings.TrimSpace(out), "\n")[0]
	if len(line) > 60 {
		line = line[:60]
	}
	return strings.TrimSpace(line)
}

func parseCodexModels(out string) []cliModel {
	var payload struct {
		Models []struct {
			Slug                 string            `json:"slug"`
			DisplayName          string            `json:"display_name"`
			Visibility           string            `json:"visibility"`
			ServiceTiers         []serviceTierMeta `json:"service_tiers"`
			AdditionalSpeedTiers []string          `json:"additional_speed_tiers"`
		} `json:"models"`
	}
	if json.Unmarshal([]byte(out), &payload) != nil {
		return []cliModel{}
	}
	res := []cliModel{}
	seen := map[string]bool{}
	for _, row := range payload.Models {
		id := strings.TrimSpace(row.Slug)
		if id == "" || len(id) > 100 || seen[id] || strings.ContainsAny(id, "\r\n") {
			continue
		}
		if row.Visibility != "" && row.Visibility != "list" {
			continue
		}
		seen[id] = true
		name := strings.TrimSpace(row.DisplayName)
		if name == "" {
			name = id
		}
		res = append(res, cliModel{ID: id, Name: name, ServiceTiers: normalizeServiceTierMetas(row.ServiceTiers), AdditionalSpeedTiers: normalizeStringList(row.AdditionalSpeedTiers)})
		if len(res) >= 64 {
			break
		}
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].ID < res[j].ID })
	return res
}

func parseClaudeAliases(help string) []cliModel {
	res := []cliModel{}
	seen := map[string]bool{}
	idx := strings.Index(help, "--model")
	if idx < 0 {
		return res
	}
	section := help[idx:]
	if len(section) > 700 {
		section = section[:700]
	}
	// Only accept aliases explicitly named in the --model help description
	// (the help text wraps "e.g." and the alias list onto separate lines).
	if e := strings.Index(section, "e.g."); e >= 0 {
		frag := section[e:]
		runes := []rune(frag)
		if len(runes) > 300 {
			frag = string(runes[:300])
		}
		for _, m := range claudeAliasRe.FindAllStringSubmatch(frag, -1) {
			id := m[1]
			if seen[id] || len(res) >= 12 {
				continue
			}
			seen[id] = true
			res = append(res, cliModel{ID: id, Name: id})
		}
	}
	return res
}

// agyEffortSuffixes 是 Antigravity CLI 在模型名末尾追加的思考档位后缀（按档位从高到低匹配，防止误截断）。
var agyEffortSuffixes = []string{"xhigh", "medium", "high", "low"}

// agyEffortParenRe 去掉显示名末尾的 "(High)"/"(XHigh)"/"(Medium)"/"(Low)" 括号标注。
var agyEffortParenRe = regexp.MustCompile(`(?i)\s*\((?:low|medium|high|xhigh|extra[ -]?high|minimal|max)\)\s*$`)

// splitAgyEffortSuffix 把 "gemini-4-neon-high" 拆成基础模型 "gemini-4-neon" 与档位 "high"。
// 不以档位后缀结尾的模型（如 Orchestrator）返回 ok=false，表示它没有档位变体。
func splitAgyEffortSuffix(id string) (base, level string, ok bool) {
	for _, lv := range agyEffortSuffixes {
		suffix := "-" + lv
		if strings.HasSuffix(id, suffix) && len(id) > len(suffix) {
			return strings.TrimSuffix(id, suffix), lv, true
		}
	}
	return id, "", false
}

// antigravityModel 返回最近一次 Antigravity 探测到的合并模型条目，传基础模型 ID
// 或旧版带档位后缀的变体模型 ID 都能找到（用于对话时解析档位与拼回变体名）。
func (m *cliManager) antigravityModel(model string) (cliModel, bool) {
	if m == nil {
		return cliModel{}, false
	}
	base, _, _ := splitAgyEffortSuffix(strings.TrimSpace(model))
	m.mu.Lock()
	mm, ok := m.agyModels[base]
	m.mu.Unlock()
	return mm, ok
}

// parseAgyModels 解析 `agy models` 输出。Antigravity 把同一模型的思考档位拆成
// 多个模型名（gemini-4-neon-low/-medium/-high/-xhigh，显示名带 "(High)" 等标注）。
// 这里按基础模型合并：目录里每个模型只出现一次，可用档位写进 Efforts 供
// 「思考强度」滑杆使用；没有档位后缀的模型（Orchestrator 等）原样单列。
func parseAgyModels(out string) []cliModel {
	type agyGroup struct {
		id      string
		display string
		levels  []string
		seen    map[string]bool
	}
	groups := map[string]*agyGroup{}
	order := []string{}
	skip := map[string]bool{"model": true, "models": true, "available": true, "name": true, "id": true, "usage": true, "no": true, "not": true}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		id := strings.TrimRight(fields[0], ",:")
		if skip[strings.ToLower(id)] || !modelIDRe.MatchString(id) {
			continue
		}
		if !strings.ContainsAny(id, "-._") && !strings.ContainsAny(id, "0123456789") {
			continue
		}
		rest := ""
		if len(fields) > 1 {
			rest = strings.TrimLeft(strings.TrimSpace(strings.Join(fields[1:], " ")), "-–—: ")
			if len([]rune(rest)) > 80 {
				rest = ""
			}
		}
		base, level, hasLevel := splitAgyEffortSuffix(id)
		display := strings.TrimSpace(agyEffortParenRe.ReplaceAllString(rest, ""))
		if hasLevel {
			g := groups[base]
			if g == nil {
				g = &agyGroup{id: base, seen: map[string]bool{}}
				groups[base] = g
				order = append(order, base)
			}
			if g.display == "" && display != "" {
				g.display = display
			}
			if !g.seen[level] {
				g.seen[level] = true
				g.levels = append(g.levels, level)
			}
			continue
		}
		if _, dup := groups[id]; dup {
			continue
		}
		name := display
		if name == "" {
			name = id
		}
		groups[id] = &agyGroup{id: id, display: name}
		order = append(order, id)
	}
	res := []cliModel{}
	for _, key := range order {
		if len(res) >= 64 {
			break
		}
		g := groups[key]
		m := cliModel{ID: g.id, Name: g.display}
		if m.Name == "" {
			m.Name = g.id
		}
		if len(g.levels) > 0 {
			ids := append([]string{}, g.levels...)
			sort.SliceStable(ids, func(i, j int) bool { return effortRank(ids[i]) < effortRank(ids[j]) })
			def := defaultEffortFromIDs(ids)
			m.Efforts = makeModelEfforts(ids, def, nil)
			m.DefaultEffort = def
		}
		res = append(res, m)
	}
	return res
}

// probe returns the real, subprocess-verified status of one CLI. If the
// binary is missing, Detected/Installed/Usable are false and nothing else is
// claimed; no model list is invented.
func (m *cliManager) probe(ctx context.Context, spec cliSpec) supportedCLI {
	res := supportedCLI{ID: spec.id, Name: spec.name, Login: "not_installed", Models: []cliModel{},
		NextAction: "install", NextStep: "点击安装 " + spec.name}
	path, e := m.resolvePath(spec)
	if e != nil || !filepath.IsAbs(path) {
		return res
	}
	res.Detected, res.Installed, res.Login = true, true, "unknown"
	res.NextAction, res.NextStep = "retry_probe", "重新探测登录状态"
	env := m.isolatedEnv(spec.id)
	dir := m.workDir(spec.id)
	// 版本、登录状态、模型目录（或 --help）三个子进程互不依赖，全部并行：
	// Windows 下 .cmd 经 cmd.exe 再拉起 node 的冷启动每个约 0.3–1.5 秒，
	// 串行时一次探测等于三者相加，并行后只取决于最慢的一个。
	var (
		verOut                 string
		statusOut, modelsOut   string
		statusCode, modelsCode int
		statusErr, modelsErr   error
		wg                     sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		verOut, _, _ = runHiddenOutput(ctx, path, []string{"--version"}, env, dir, 8*time.Second)
	}()
	switch spec.id {
	case "codex":
		wg.Add(2)
		go func() {
			defer wg.Done()
			statusOut, statusCode, statusErr = runHiddenOutput(ctx, path, []string{"login", "status"}, env, dir, 10*time.Second)
		}()
		go func() {
			defer wg.Done()
			// codex debug models 输出约 1MB 的完整模型目录，读取上限单独放宽到 8MB。
			modelsOut, modelsCode, modelsErr = runHiddenOutputMax(ctx, path, []string{"debug", "models"}, env, dir, 20*time.Second, 8<<20)
		}()
	case "claude":
		wg.Add(2)
		go func() {
			defer wg.Done()
			statusOut, statusCode, statusErr = runHiddenOutput(ctx, path, []string{"auth", "status"}, env, dir, 10*time.Second)
		}()
		go func() {
			defer wg.Done()
			modelsOut, modelsCode, modelsErr = runHiddenOutput(ctx, path, []string{"--help"}, env, dir, 10*time.Second)
		}()
	case "antigravity":
		wg.Add(2)
		go func() {
			defer wg.Done()
			statusOut, statusCode, statusErr = runHiddenOutput(ctx, path, []string{"login", "--status"}, env, dir, 10*time.Second)
		}()
		go func() {
			defer wg.Done()
			modelsOut, modelsCode, modelsErr = runHiddenOutput(ctx, path, []string{"models"}, env, dir, 12*time.Second)
		}()
	}
	wg.Wait()
	res.Version = sanitizeVersion(verOut)
	switch spec.id {
	case "codex":
		lower := strings.ToLower(statusOut)
		if statusErr == nil && (strings.Contains(lower, "logged in") || strings.Contains(lower, "chatgpt") || statusCode == 0) && !strings.Contains(lower, "not logged in") {
			res.Login = "logged_in"
		} else {
			res.Login = "not_logged_in"
			if statusErr != nil && statusCode != 1 {
				res.Detail = "登录状态检查失败"
			}
		}
		if modelsErr == nil {
			res.Models = parseCodexModels(modelsOut)
		}
	case "claude":
		start := strings.Index(statusOut, "{")
		if start >= 0 {
			var st struct {
				LoggedIn bool `json:"loggedIn"`
			}
			if json.Unmarshal([]byte(statusOut[start:]), &st) == nil {
				if st.LoggedIn {
					res.Login = "logged_in"
				} else {
					res.Login = "not_logged_in"
				}
			}
		}
		res.Models = parseClaudeAliases(modelsOut)
	case "antigravity":
		if statusErr == nil && statusCode == 0 {
			res.Login = "logged_in"
		} else if statusErr == nil || statusCode == 1 {
			res.Login = "not_logged_in"
		}
		if modelsErr == nil && modelsCode == 0 {
			res.Models = parseAgyModels(modelsOut)
			if res.Login == "unknown" && len(res.Models) > 0 {
				res.Login = "logged_in"
			}
		}
		if tok := m.readAntigravityToken(); tok != "" {
			if e := m.saveCLIKey(spec.id, tok); e == nil {
				res.HasKey, res.KeyBackfilled, res.KeySource = true, true, "antigravity-login"
			}
		} else if k, _ := m.loadCLIKey(spec.id); k != "" {
			res.HasKey, res.KeyBackfilled, res.KeySource = true, true, "antigravity-login"
		}
	}
	if res.Login == "logged_in" {
		res.Usable = true
	}
	if res.Detail == "" {
		switch res.Login {
		case "not_logged_in":
			res.Detail = "尚未登录，请点登录并在浏览器完成授权"
		case "logged_in":
			if len(res.Models) == 0 {
				res.Detail = "已登录，但未读取到真实模型目录"
			} else {
				res.Detail = "已登录，可使用 " + itoa(len(res.Models)) + " 个真实模型"
			}
		case "unknown":
			res.Detail = "未能确认登录状态"
		}
	}
	// 下一步动作只给真实可操作项；未登录/未安装/状态未知明确区分，不伪造已登录。
	switch res.Login {
	case "not_installed":
		res.NextAction, res.NextStep = "install", "点击安装 "+spec.name
	case "not_logged_in":
		res.NextAction, res.NextStep = "login", "点击登录并在浏览器完成授权"
	case "unknown":
		res.NextAction, res.NextStep = "retry_probe", "稍后重新检测登录状态"
	case "logged_in":
		if len(res.Models) == 0 {
			res.NextAction, res.NextStep = "refresh_models", "已登录但未读取到模型目录，请重新探测或检查 CLI 版本"
		} else {
			res.NextAction, res.NextStep = "", ""
		}
	}
	if len(res.Models) > 0 && res.Login != "logged_in" {
		res.Detail = "已检测到真实模型目录，但登录状态未确认，请重新探测"
	}
	if res.Models == nil {
		res.Models = []cliModel{}
	}
	if spec.id == "antigravity" {
		// 记住本次真实探测到的模型档位，供对话时按思考档位选具体变体模型。
		snap := make(map[string]cliModel, len(res.Models))
		for _, cm := range res.Models {
			snap[cm.ID] = cm
		}
		m.mu.Lock()
		m.agyModels = snap
		m.mu.Unlock()
	}
	return res
}

func (m *cliManager) cachedListLocked() []supportedCLI {
	out := make([]supportedCLI, 0, len(cliSpecs))
	for _, s := range cliSpecs {
		row, ok := m.cache[s.id]
		if !ok {
			continue
		}
		if row.Models == nil {
			row.Models = []cliModel{}
		}
		out = append(out, row)
	}
	return out
}

func (m *cliManager) rowTimeLocked(id string) time.Time {
	if t, ok := m.cacheRowAt[id]; ok && !t.IsZero() {
		return t
	}
	return m.cacheAt
}

// storeProbeRow 把单次探测结果写入缓存/磁盘快照；只覆盖该 CLI，不影响其它通道。
func (m *cliManager) storeProbeRow(row supportedCLI) {
	if row.ID == "" {
		return
	}
	if row.Models == nil {
		row.Models = []cliModel{}
	}
	m.mu.Lock()
	if m.cache == nil {
		m.cache = map[string]supportedCLI{}
	}
	if m.cacheRowAt == nil {
		m.cacheRowAt = map[string]time.Time{}
	}
	now := time.Now()
	m.cache[row.ID] = row
	m.cacheRowAt[row.ID] = now
	m.cacheAt = now
	m.persistCacheLocked()
	m.mu.Unlock()
}

// startProbeAsync 在后台探测单个 CLI 并写入缓存；同一 CLI 同时只跑一次。
func (m *cliManager) startProbeAsync(spec cliSpec) {
	m.mu.Lock()
	if m.refreshing == nil {
		m.refreshing = map[string]bool{}
	}
	if m.refreshing[spec.id] {
		m.mu.Unlock()
		return
	}
	m.refreshing[spec.id] = true
	gen := m.gen
	m.mu.Unlock()
	go func() {
		row := m.probe(context.Background(), spec)
		if row.Models == nil {
			row.Models = []cliModel{}
		}
		m.mu.Lock()
		if m.gen == gen {
			if m.cache == nil {
				m.cache = map[string]supportedCLI{}
			}
			if m.cacheRowAt == nil {
				m.cacheRowAt = map[string]time.Time{}
			}
			now := time.Now()
			m.cache[spec.id] = row
			m.cacheRowAt[spec.id] = now
			m.cacheAt = now
			m.persistCacheLocked()
		}
		delete(m.refreshing, spec.id)
		m.mu.Unlock()
	}()
}

// pendingIDs 返回仍在后台探测或尚无缓存的 CLI（目录接口据此提示前端稍后自动刷新）。
func (m *cliManager) pendingIDs() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for _, s := range cliSpecs {
		if m.refreshing[s.id] {
			out = append(out, s.id)
			continue
		}
		if _, ok := m.cache[s.id]; !ok {
			out = append(out, s.id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (m *cliManager) cachePath() string {
	if m == nil || strings.TrimSpace(m.authRoot) == "" {
		return ""
	}
	return filepath.Join(m.authRoot, "cli-status-cache.json")
}

// loadCacheLocked 从磁盘快照恢复 CLI 状态/模型目录（只含状态与公开模型元数据，无凭据）。
// 应用重启后首次打开模型弹层/设置页直接命中快照，不再等待慢 CLI 子进程。
func (m *cliManager) loadCacheLocked() {
	m.cacheLoaded = true
	p := m.cachePath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil || len(raw) == 0 || len(raw) > 8<<20 {
		return
	}
	var snap struct {
		Version   int              `json:"version"`
		SavedAtMS int64            `json:"saved_at_ms"`
		Rows      []supportedCLI   `json:"rows"`
		RowAtMS   map[string]int64 `json:"row_at_ms,omitempty"`
	}
	if json.Unmarshal(raw, &snap) != nil || snap.Version != cliStatusCacheVersion || len(snap.Rows) == 0 || snap.SavedAtMS <= 0 {
		return
	}
	savedAt := time.UnixMilli(snap.SavedAtMS)
	if time.Since(savedAt) > 30*24*time.Hour {
		return
	}
	if m.cache == nil {
		m.cache = map[string]supportedCLI{}
	}
	if m.cacheRowAt == nil {
		m.cacheRowAt = map[string]time.Time{}
	}
	loaded := 0
	for _, row := range snap.Rows {
		if _, ok := cliSpecByID(row.ID); !ok {
			continue
		}
		if _, exists := m.cache[row.ID]; exists {
			continue
		}
		if row.Models == nil {
			row.Models = []cliModel{}
		}
		m.cache[row.ID] = row
		t := savedAt
		if ms, ok := snap.RowAtMS[row.ID]; ok && ms > 0 {
			t = time.UnixMilli(ms)
		}
		m.cacheRowAt[row.ID] = t
		loaded++
		if row.ID == "antigravity" && len(row.Models) > 0 {
			snapModels := make(map[string]cliModel, len(row.Models))
			for _, cm := range row.Models {
				snapModels[cm.ID] = cm
			}
			m.agyModels = snapModels
		}
	}
	if loaded > 0 && m.cacheAt.IsZero() {
		m.cacheAt = savedAt
	}
}

// persistCacheLocked 原子写入磁盘快照；失败不影响内存缓存。
func (m *cliManager) persistCacheLocked() {
	p := m.cachePath()
	if p == "" || len(m.cache) == 0 {
		return
	}
	snap := struct {
		Version   int              `json:"version"`
		SavedAtMS int64            `json:"saved_at_ms"`
		Rows      []supportedCLI   `json:"rows"`
		RowAtMS   map[string]int64 `json:"row_at_ms,omitempty"`
	}{Version: cliStatusCacheVersion, Rows: []supportedCLI{}, RowAtMS: map[string]int64{}}
	for _, spec := range cliSpecs {
		row, ok := m.cache[spec.id]
		if !ok {
			continue
		}
		if row.Models == nil {
			row.Models = []cliModel{}
		}
		snap.Rows = append(snap.Rows, row)
		if t, ok := m.cacheRowAt[spec.id]; ok && !t.IsZero() {
			snap.RowAtMS[spec.id] = t.UnixMilli()
		}
	}
	if len(snap.Rows) == 0 {
		return
	}
	if m.cacheAt.IsZero() {
		snap.SavedAtMS = time.Now().UnixMilli()
	} else {
		snap.SavedAtMS = m.cacheAt.UnixMilli()
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(p), 0700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0600) != nil {
		return
	}
	_ = os.Rename(tmp, p)
}

// list 返回各 CLI 状态。
//   - refresh=true：显式同步重探全部（“重新检测”/测试注入），各 CLI 并行；
//   - refresh=false：有内存或磁盘快照就立即返回（过期/缺失项后台刷新，不阻塞），
//     完全没有缓存时最多等 cliColdProbeBudget，先返回已完成的 CLI，其余后台补齐。
func (m *cliManager) list(ctx context.Context, refresh bool) []supportedCLI {
	m.mu.Lock()
	if !m.cacheLoaded {
		m.loadCacheLocked()
	}
	if refresh {
		m.mu.Unlock()
		return m.refreshAllSync(ctx)
	}
	now := time.Now()
	if len(m.cache) > 0 {
		out := m.cachedListLocked()
		var stale []cliSpec
		for _, spec := range cliSpecs {
			if _, ok := m.cache[spec.id]; !ok {
				stale = append(stale, spec)
				continue
			}
			if now.Sub(m.rowTimeLocked(spec.id)) >= cliProbeTTL {
				stale = append(stale, spec)
			}
		}
		m.mu.Unlock()
		for _, spec := range stale {
			m.startProbeAsync(spec)
		}
		return out
	}
	m.mu.Unlock()
	return m.coldProbe(ctx)
}

// coldProbe 处理完全无缓存的首次冷启动：并行探测，最多等 cliColdProbeBudget，
// 已完成的行立即返回并落盘，未完成的继续在后台写回缓存。
func (m *cliManager) coldProbe(ctx context.Context) []supportedCLI {
	m.mu.Lock()
	if m.cache == nil {
		m.cache = map[string]supportedCLI{}
	}
	if m.cacheRowAt == nil {
		m.cacheRowAt = map[string]time.Time{}
	}
	if m.refreshing == nil {
		m.refreshing = map[string]bool{}
	}
	type coldJob struct {
		spec cliSpec
		gen  uint64
	}
	jobs := make([]coldJob, 0, len(cliSpecs))
	for _, spec := range cliSpecs {
		if m.refreshing[spec.id] {
			continue
		}
		m.refreshing[spec.id] = true
		jobs = append(jobs, coldJob{spec: spec, gen: m.gen})
	}
	m.mu.Unlock()

	done := make(chan struct{}, len(jobs))
	var wg sync.WaitGroup
	pctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	for _, j := range jobs {
		wg.Add(1)
		go func(j coldJob) {
			defer wg.Done()
			row := m.probe(pctx, j.spec)
			if row.Models == nil {
				row.Models = []cliModel{}
			}
			m.mu.Lock()
			if m.gen == j.gen {
				now := time.Now()
				m.cache[j.spec.id] = row
				m.cacheRowAt[j.spec.id] = now
				m.cacheAt = now
				m.persistCacheLocked()
			}
			delete(m.refreshing, j.spec.id)
			m.mu.Unlock()
			done <- struct{}{}
		}(j)
	}
	if len(jobs) > 0 {
		go func() {
			wg.Wait()
			cancel()
		}()
	} else {
		cancel()
	}
	remaining := len(jobs)
	if remaining > 0 {
		timer := time.NewTimer(cliColdProbeBudget)
	waitLoop:
		for remaining > 0 {
			select {
			case <-done:
				remaining--
			case <-timer.C:
				break waitLoop
			case <-ctx.Done():
				break waitLoop
			}
		}
		timer.Stop()
	}
	m.mu.Lock()
	out := m.cachedListLocked()
	m.mu.Unlock()
	return out
}

// refreshAllSync 同步并行重探所有 CLI（显式刷新/测试用），逐行写回缓存与磁盘快照。
func (m *cliManager) refreshAllSync(ctx context.Context) []supportedCLI {
	for {
		m.mu.Lock()
		if m.inflight != nil {
			wait := m.inflight
			m.mu.Unlock()
			select {
			case <-wait:
			case <-ctx.Done():
			}
			if ctx.Err() != nil {
				m.mu.Lock()
				out := m.cachedListLocked()
				m.mu.Unlock()
				return out
			}
			continue
		}
		wait := make(chan struct{})
		m.inflight = wait
		startGen := m.gen
		if m.cache == nil {
			m.cache = map[string]supportedCLI{}
		}
		if m.cacheRowAt == nil {
			m.cacheRowAt = map[string]time.Time{}
		}
		m.mu.Unlock()

		out := make([]supportedCLI, len(cliSpecs))
		var wg sync.WaitGroup
		for i, spec := range cliSpecs {
			wg.Add(1)
			go func(i int, spec cliSpec) {
				defer wg.Done()
				row := m.probe(ctx, spec)
				if row.Models == nil {
					row.Models = []cliModel{}
				}
				out[i] = row
				m.mu.Lock()
				if m.gen == startGen {
					now := time.Now()
					m.cache[row.ID] = row
					m.cacheRowAt[row.ID] = now
					m.cacheAt = now
					m.persistCacheLocked()
				}
				m.mu.Unlock()
			}(i, spec)
		}
		wg.Wait()

		m.mu.Lock()
		if m.gen == startGen {
			m.cacheAt = time.Now()
			m.persistCacheLocked()
		}
		m.inflight = nil
		close(wait)
		m.mu.Unlock()
		return out
	}
}

func (m *cliManager) invalidate() {
	m.mu.Lock()
	m.cache = map[string]supportedCLI{}
	m.cacheRowAt = map[string]time.Time{}
	m.cacheAt = time.Time{}
	m.cacheLoaded = true
	m.gen++
	p := m.cachePath()
	m.mu.Unlock()
	if p != "" {
		_ = os.Remove(p)
	}
}

func (m *cliManager) get(id string) (supportedCLI, bool) {
	for _, row := range m.list(context.Background(), false) {
		if row.ID == id {
			return row, true
		}
	}
	return supportedCLI{}, false
}

// ---------------- CLI credential backfill (DPAPI) ----------------

func (m *cliManager) keysPath() string { return filepath.Join(m.authRoot, "cli-keys.dpapi") }

func (m *cliManager) loadCLIKeys() (map[string]string, error) {
	out := map[string]string{}
	raw, e := os.ReadFile(m.keysPath())
	if errors.Is(e, os.ErrNotExist) {
		return out, nil
	}
	if e != nil || len(raw) > 65536 {
		return nil, errors.New("cli credential storage unreadable")
	}
	plain, e := providerProtect(raw, false)
	if e != nil {
		return nil, e
	}
	defer clear(plain)
	if json.Unmarshal(plain, &out) != nil {
		return nil, errors.New("invalid cli credential storage")
	}
	return out, nil
}

func (m *cliManager) saveCLIKey(id, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 8192 || strings.ContainsAny(key, "\r\n") {
		return errors.New("invalid cli credential")
	}
	all, e := m.loadCLIKeys()
	if e != nil {
		all = map[string]string{}
	}
	all[id] = key
	plain, e := json.Marshal(all)
	if e != nil {
		return e
	}
	defer clear(plain)
	enc, e := providerProtect(plain, true)
	if e != nil {
		return e
	}
	return durableAtomicWrite(m.keysPath(), enc, 0600)
}

func (m *cliManager) loadCLIKey(id string) (string, error) {
	all, e := m.loadCLIKeys()
	if e != nil {
		return "", e
	}
	return all[id], nil
}

const antigravityTokenFile = "antigravity-oauth-token"

// readAntigravityToken extracts the credential written by agy after login
// from the isolated authorization home so it can be backfilled into the
// encrypted CLI credential store. Only boolean presence is ever exposed.
func (m *cliManager) readAntigravityToken() string {
	candidates := m.antigravityTokenCandidates()
	for _, p := range candidates {
		st, e := os.Stat(p)
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 64*1024 {
			continue
		}
		b, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(b))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var v any
			if json.Unmarshal(b, &v) == nil {
				if tok := findTokenInJSON(v); tok != "" {
					return tok
				}
			}
			continue
		}
		if !strings.ContainsAny(trimmed, " \r\n\t") && len(trimmed) >= 8 && len(trimmed) <= 8192 {
			return trimmed
		}
	}
	return ""
}

func findTokenInJSON(v any) string {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range []string{"access_token", "accessToken", "api_key", "apikey", "apiKey", "token", "id_token", "idToken"} {
			if s, ok := t[k].(string); ok && len(strings.TrimSpace(s)) >= 8 && len(strings.TrimSpace(s)) <= 8192 {
				return strings.TrimSpace(s)
			}
		}
		for _, val := range t {
			if tok := findTokenInJSON(val); tok != "" {
				return tok
			}
		}
	case []any:
		for _, val := range t {
			if tok := findTokenInJSON(val); tok != "" {
				return tok
			}
		}
	}
	return ""
}

// ---------------- headless login sessions ----------------

type cliLoginSession struct {
	ID     string
	CLI    string
	spec   cliSpec
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	cancel context.CancelFunc

	mu      sync.Mutex
	lines   []string
	url     string
	state   string // pending | logged_in | failed | cancelled | timeout
	message string
	done    chan struct{}
	started time.Time

	expiresAt time.Time
	timeoutS  int
	timer     *time.Timer
	// BATCH15: 轮询/退出协程只允许一个负责收尾，避免重复探测或覆盖结果。
	claimed  bool
	nextAct  string
	nextStep string
	// 首次捕获登录链接后由后端主动拉起系统浏览器（只拉一次）。
	browserOpened bool
	// wake 用于用户提交授权码/登录码后立即唤醒轮询协程做一次检查，不再干等下一拍。
	wake chan struct{}
}

// cliOpenBrowserFunc 是打开系统默认浏览器的接缝：生产走 openSystemBrowserURL，
// 测试替换成桩函数，避免真机弹窗。
var cliOpenBrowserFunc = openSystemBrowserURL

// openSystemBrowserURL 用系统默认浏览器打开 http/https 链接。
// 登录子进程在隐藏无终端环境下运行，Antigravity 又明确带 --no-browser，
// 它们只把授权链接打到输出里；WebView 自身不能打开系统浏览器，所以由后端兜底。
func openSystemBrowserURL(rawURL string) error {
	rawURL, err := safeLoginBrowserURL(rawURL)
	if err != nil {
		return err
	}
	// go test 下绝不真弹浏览器。
	if flag.Lookup("test.v") != nil {
		return nil
	}
	return launchLoginBrowser(rawURL)
}

// safeLoginBrowserURL 只放行 http/https 链接，避免把 file:// 等协议交给系统协议处理器。
func safeLoginBrowserURL(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("仅支持打开 http/https 链接")
	}
	return rawURL, nil
}

// openBrowserOnce 在首次拿到登录/授权链接时主动用系统浏览器打开一次，
// 避免「授权页已打开」文案与实际没有浏览器窗口不一致。
func (s *cliLoginSession) openBrowserOnce(rawURL string) {
	s.mu.Lock()
	if s.browserOpened || s.state != "pending" {
		s.mu.Unlock()
		return
	}
	s.browserOpened = true
	s.mu.Unlock()
	if err := cliOpenBrowserFunc(rawURL); err != nil {
		s.mu.Lock()
		if s.state == "pending" {
			s.browserOpened = false
		}
		s.mu.Unlock()
	}
}

func (s *cliLoginSession) stopTimer() {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()
}

func newSessionID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *cliLoginSession) view() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := s.message
	if msg == "" && s.state == "pending" {
		msg = "请在浏览器打开登录链接完成授权" + map[bool]string{true: "，如提示粘贴授权码请把授权码填回研伴", false: ""}[s.CLI != "codex"]
	}
	act, step := s.nextAct, s.nextStep
	if act == "" && s.state == "pending" {
		act, step = "wait_for_browser", "在浏览器完成授权后会自动完成；如已完成仍未跳转，请点击“重新检测”"
	}
	// 前端（models-ui/wails-cli）认 running/succeeded 与 id/url/output/
	// needs_input 别名；服务器批次认 pending/logged_in 与 login_url。
	// 两套都给：state 用前端词汇，server_state 保留原状态。
	uiState := s.state
	switch s.state {
	case "pending":
		uiState = "running"
	case "logged_in":
		uiState = "succeeded"
	}
	tail := s.tailLocked(6)
	out := map[string]any{
		"ok": s.state != "failed", "id": s.ID,
		"session_id": s.ID, "cli": s.CLI, "cli_id": s.CLI, "name": s.spec.name,
		"state": uiState, "server_state": s.state,
		"login_url": s.url, "url": s.url,
		"message": msg, "output": tail, "output_tail": tail,
		"needs_input":     s.CLI == "antigravity" && s.url != "" && s.state == "pending",
		"timeout_seconds": s.timeoutS, "next_action": act, "next_step": step,
		"isolated_auth": true, "isolated": true,
	}
	if !s.expiresAt.IsZero() {
		out["expires_at_ms"] = s.expiresAt.UnixMilli()
	}
	return out
}

func (s *cliLoginSession) tryClaim() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claimed || s.state != "pending" {
		return false
	}
	s.claimed = true
	return true
}

func (s *cliLoginSession) finish(state, message, nextAction, nextStep string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state != "pending" {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.state, s.message, s.nextAct, s.nextStep = state, message, nextAction, nextStep
}

func (s *cliLoginSession) successMessage(status supportedCLI) string {
	if s.CLI == "antigravity" && status.KeyBackfilled {
		return "登录成功，已回填 Antigravity 凭据"
	}
	if status.Detected && status.Version != "" {
		return "登录成功（" + status.Version + "）"
	}
	return "登录成功"
}

func (s *cliLoginSession) tailLocked(n int) string {
	if n > len(s.lines) {
		n = len(s.lines)
	}
	return strings.Join(s.lines[len(s.lines)-n:], "\n")
}

func (s *cliLoginSession) addLine(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) < 200 {
		s.lines = append(s.lines, line)
		if len(s.lines) == 200 {
			s.lines = append(s.lines[100:], "")
		}
	}
	if s.url == "" {
		if m := cliURLRe.FindString(line); m != "" {
			s.url = strings.TrimRight(m, ".,;)")
		}
	}
}

func (m *cliManager) startLogin(ctx context.Context, id string) (map[string]any, error) {
	spec, ok := cliSpecByID(id)
	if !ok {
		return nil, errors.New("unsupported cli")
	}
	path, e := m.resolvePath(spec)
	if e != nil || path == "" {
		return nil, fmt.Errorf("%s 尚未安装，请先点安装", spec.name)
	}
	m.mu.Lock()
	for sid, old := range m.sessions {
		if old.CLI == id && old.isRunning() {
			old.cancelSession()
		}
		delete(m.sessions, sid)
	}
	timeout := m.loginTimeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	m.mu.Unlock()

	// BATCH15: 授权目录在启动时固定并显式传给 CLI（CODEX_HOME / CLAUDE_CONFIG_DIR / HOME），
	// 轮询只读同一个独立目录；不读也不写用户本机默认登录目录。
	// 用可取消 context + 自管超时定时器：超时时先 taskkill /T /F 整棵进程树再取消，
	// 避免 CommandContext 先杀 cmd.exe 包装器导致 ping 等孙进程成为孤儿。
	lctx, cancel := context.WithCancel(context.Background())
	cmd := hiddenCommand(lctx, path, spec.loginArgs...)
	cmd.Env = m.isolatedEnv(id)
	cmd.Dir = m.workDir(id)
	stdin, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		return nil, errors.New("cannot prepare login input")
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		cancel()
		return nil, errors.New("cannot capture login output")
	}
	stderr, e := cmd.StderrPipe()
	if e != nil {
		cancel()
		return nil, errors.New("cannot capture login output")
	}
	sess := &cliLoginSession{ID: newSessionID(), CLI: id, spec: spec, cmd: cmd, stdin: stdin, cancel: cancel,
		state: "pending", done: make(chan struct{}), started: time.Now(),
		expiresAt: time.Now().Add(timeout), timeoutS: int(timeout / time.Second),
		wake: make(chan struct{}, 1)}
	if e := cmd.Start(); e != nil {
		cancel()
		return nil, errors.New("cannot start login process")
	}
	sess.timer = time.AfterFunc(timeout, func() {
		killTree(cmd)
		cancel()
	})
	m.mu.Lock()
	m.sessions[sess.ID] = sess
	m.mu.Unlock()

	urlCh := make(chan struct{}, 1)
	scan := func(r io.Reader) {
		br := bufio.NewReaderSize(r, 8192)
		for {
			line, err := br.ReadString('\n')
			if line != "" {
				before := func() string { sess.mu.Lock(); defer sess.mu.Unlock(); return sess.url }()
				sess.addLine(line)
				after := func() string { sess.mu.Lock(); defer sess.mu.Unlock(); return sess.url }()
				if before == "" && after != "" {
					sess.openBrowserOnce(after)
					select {
					case urlCh <- struct{}{}:
					default:
					}
				}
			}
			if err != nil {
				return
			}
		}
	}
	go scan(stdout)
	go scan(stderr)
	go func() {
		err := cmd.Wait()
		ctxErr := lctx.Err()
		timedOut := time.Now().After(sess.expiresAt) || ctxErr == context.DeadlineExceeded
		sess.stopTimer()
		close(sess.done)
		cancel()
		exitCode := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				exitCode = ee.ExitCode()
			} else {
				exitCode = -1
			}
		}
		if !sess.tryClaim() {
			return
		}
		cause := ctxErr
		if timedOut {
			cause = context.DeadlineExceeded
		}
		m.finishLoginAfterExit(sess, spec, cause, exitCode)
	}()
	// BATCH15: 不等登录进程退出——浏览器授权完成后 CLI 会写独立目录凭据，
	// 轮询真读该目录/真跑轻量登录状态命令，检测到立即收尾并回填。
	go m.watchLoginSession(lctx, sess, spec)
	// Wait briefly for the provider's sign-in URL so the desktop can show a
	// clickable link without any console window. 不等太久：链接通常几百毫秒内
	// 就打印出来，没等到也不阻塞「点登录」的反馈，后续轮询会补上 URL。
	select {
	case <-urlCh:
	case <-sess.done:
	case <-time.After(1200 * time.Millisecond):
	case <-ctx.Done():
	}
	return sess.view(), nil
}

// finishLoginAfterExit 在登录子进程结束后（或轮询确认进程已结束）做完整探测并给出明确终态。
// 调用前必须已 tryClaim 成功。
func (m *cliManager) finishLoginAfterExit(sess *cliLoginSession, spec cliSpec, cause error, exitCode int) {
	status := m.probe(context.Background(), spec)
	if status.Login == "logged_in" {
		m.storeProbeRow(status)
		sess.finish("logged_in", sess.successMessage(status), "", "")
		return
	}
	if cause == context.DeadlineExceeded || time.Now().After(sess.expiresAt) {
		sess.finish("timeout", "登录超时（"+itoa(sess.timeoutS)+" 秒内未检测到授权凭据），请重新登录；如已在浏览器完成授权，可点击“重新检测”", "retry_login", "重新发起登录，或确认浏览器已完成授权后点击“重新检测”")
		return
	}
	msg := "登录未完成"
	if exitCode != 0 {
		msg += "（退出码 " + itoa(exitCode) + "）"
	} else if cause != nil {
		msg += "（" + cause.Error() + "）"
	}
	if status.Detail != "" {
		msg += "：" + status.Detail
	}
	sess.finish("failed", msg, "recheck_login", "点击“重新检测”确认登录状态，或重新发起登录")
}

// watchLoginSession 在登录进程仍存活时轮询独立授权目录与轻量登录状态；检测到凭据
// 即停止本次登录子进程并完成探测、回填。超时由 context 与 Wait 协程统一给出明确状态。
//
// 性能要点：
//   - 凭据文件检查（stat + 读小文件）每 120ms 一次，开销可忽略，凭据一落盘即命中；
//   - 会起 CLI 子进程的 loginOnlyLoggedIn 降频到约 1.2 秒一次，只在文件检查连续未命中时补查；
//   - 用户提交授权码/登录码（sess.wake）后立即强制跑一次两项检查，不等下一拍；
//   - 收尾只等登录子进程退出 600ms，随后并行 probe 最多 3 次。
func (m *cliManager) watchLoginSession(lctx context.Context, sess *cliLoginSession, spec cliSpec) {
	poll := m.loginPoll
	if poll <= 0 {
		poll = 750 * time.Millisecond
	}
	fast := m.loginFastPoll
	if fast <= 0 {
		fast = 120 * time.Millisecond
	}
	procEvery := m.loginProcessPoll
	if procEvery <= 0 {
		procEvery = 1200 * time.Millisecond
	}
	// 调用方显式调快了 loginPoll（测试夹具）：保持旧语义，文件与进程检查都跟随该间隔。
	if poll < 750*time.Millisecond {
		fast, procEvery = poll, poll
	}
	if fast > poll {
		fast = poll
	}
	t := time.NewTicker(fast)
	defer t.Stop()
	lastProc := time.Time{}
	forceProc := false
	for {
		select {
		case <-sess.done:
			return
		case <-lctx.Done():
			return
		case <-sess.wake:
			forceProc = true
		case <-t.C:
			if time.Since(lastProc) >= procEvery {
				forceProc = true
			}
		}
		if !sess.tryClaim() {
			return
		}
		detected := m.credentialFresh(spec.id, sess.started)
		if !detected && forceProc {
			lastProc = time.Now()
			pctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			detected = m.loginOnlyLoggedIn(pctx, spec)
			cancel()
		}
		forceProc = false
		if !detected {
			// 未检测到：释放 claim，继续下一轮轮询；若登录进程恰在探测期间退出，
			// 由 Wait 协程或本协程（二选一 tryClaim）完成收尾，避免状态永远停在 pending。
			sess.mu.Lock()
			if sess.state == "pending" && sess.claimed {
				sess.claimed = false
			}
			sess.mu.Unlock()
			select {
			case <-sess.done:
				if sess.tryClaim() {
					m.finishLoginAfterExit(sess, spec, nil, 0)
				}
				return
			default:
			}
			continue
		}
		sess.mu.Lock()
		if sess.state == "pending" {
			sess.message = "已检测到登录凭据，正在确认登录状态…"
		}
		sess.mu.Unlock()
		// 凭据已落盘：终止我们启动的登录子进程（可能仍在等待浏览器回调），释放文件锁后做完整探测。
		killTree(sess.cmd)
		select {
		case <-sess.done:
		case <-time.After(600 * time.Millisecond):
		}
		var status supportedCLI
		for i := 0; i < 3; i++ {
			status = m.probe(context.Background(), spec)
			if status.Login == "logged_in" {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if status.Login == "logged_in" {
			m.storeProbeRow(status)
			sess.finish("logged_in", sess.successMessage(status), "", "")
			return
		}
		// 已看到真实凭据但状态命令仍未确认：不假报成功，给出可复检的明确失败。
		msg := "检测到独立授权目录出现登录凭据，但登录状态校验未通过"
		if status.Detail != "" {
			msg += "：" + status.Detail
		}
		sess.finish("failed", msg, "recheck_login", "点击“重新检测”确认登录状态，或重新发起登录")
		return
	}
}

func (m *cliManager) antigravityTokenCandidates() []string {
	home := m.homeDir("antigravity")
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", antigravityTokenFile),
		filepath.Join(home, ".gemini", "antigravity-cli", "credentials.json"),
		filepath.Join(home, ".gemini", "antigravity-cli", "oauth_creds.json"),
		filepath.Join(home, ".gemini", "antigravity-cli", "auth.json"),
	}
}

// credentialFresh 只读独立授权目录中的凭据文件，且要求修改时间不早于本次登录开始前 2 秒，
// 避免旧的独立目录凭据把“重新登录”误判成立即成功。绝不读取用户本机默认目录。
func (m *cliManager) credentialFresh(id string, since time.Time) bool {
	var candidates []string
	switch id {
	case "codex":
		candidates = []string{filepath.Join(m.homeDir("codex"), "config", "auth.json")}
	case "claude":
		candidates = []string{filepath.Join(m.homeDir("claude"), "config", ".credentials.json")}
	case "antigravity":
		candidates = m.antigravityTokenCandidates()
	default:
		return false
	}
	for _, p := range candidates {
		st, e := os.Stat(p)
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 64*1024 {
			continue
		}
		if st.ModTime().Before(since.Add(-2 * time.Second)) {
			continue
		}
		if id == "antigravity" {
			if m.readAntigravityToken() != "" {
				return true
			}
			continue
		}
		b, e := os.ReadFile(p)
		if e != nil {
			continue
		}
		trimmed := strings.TrimSpace(string(b))
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var v any
			if json.Unmarshal(b, &v) == nil && findTokenInJSON(v) != "" {
				return true
			}
			continue
		}
		if id == "codex" && len(trimmed) >= 8 {
			return true
		}
	}
	return false
}

// loginOnlyLoggedIn 是轻量登录状态探测（不拉模型目录），供登录轮询与重新检测复用。
func (m *cliManager) loginOnlyLoggedIn(ctx context.Context, spec cliSpec) bool {
	path, e := m.resolvePath(spec)
	if e != nil || path == "" {
		return false
	}
	env := m.isolatedEnv(spec.id)
	dir := m.workDir(spec.id)
	switch spec.id {
	case "codex":
		out, code, err := runHiddenOutput(ctx, path, []string{"login", "status"}, env, dir, 4*time.Second)
		lower := strings.ToLower(out)
		return err == nil && code == 0 && !strings.Contains(lower, "not logged in") &&
			(strings.Contains(lower, "logged in") || strings.Contains(lower, "chatgpt") || strings.Contains(lower, "api key"))
	case "claude":
		out, _, err := runHiddenOutput(ctx, path, []string{"auth", "status"}, env, dir, 4*time.Second)
		if err != nil {
			return false
		}
		if start := strings.Index(out, "{"); start >= 0 {
			var st struct {
				LoggedIn bool `json:"loggedIn"`
			}
			if json.Unmarshal([]byte(out[start:]), &st) == nil {
				return st.LoggedIn
			}
		}
		return false
	case "antigravity":
		if m.readAntigravityToken() != "" {
			return true
		}
		_, code, err := runHiddenOutput(ctx, path, []string{"login", "--status"}, env, dir, 4*time.Second)
		return err == nil && code == 0
	}
	return false
}

// recheck 是“重新检测”后端 action：强制刷新状态缓存，真跑探测；若当前有对应登录会话会
// 读独立目录并更新会话结果。未登录时返回明确 login/next_action/next_step，不假报成功。
func (m *cliManager) recheck(ctx context.Context, id string) (map[string]any, error) {
	if id == "" {
		rows := m.list(ctx, true)
		return map[string]any{"ok": true, "clis": rows}, nil
	}
	spec, ok := cliSpecByID(id)
	if !ok {
		return nil, errors.New("unsupported cli")
	}
	status := m.probe(ctx, spec)
	m.storeProbeRow(status)
	out := map[string]any{
		"ok": true, "id": id, "cli": status, "login": status.Login, "detected": status.Detected,
		"usable": status.Usable, "next_action": status.NextAction, "next_step": status.NextStep,
	}
	if s := m.session(id, ""); s != nil {
		if status.Login == "logged_in" {
			// 复检发现已登录：结束等待并把会话置为成功（供前端立即停止转圈）。
			// 即使轮询协程已抢占 claim，也允许复检先给出确定终态，避免前端继续转圈。
			s.mu.Lock()
			if s.state == "pending" {
				s.claimed = true
				s.state = "logged_in"
				s.message = s.successMessage(status)
				s.nextAct, s.nextStep = "", ""
			}
			s.mu.Unlock()
			killTree(s.cmd)
			s.cancel()
		}
		out["session"] = s.view()
	}
	return out, nil
}

func (s *cliLoginSession) isRunning() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *cliLoginSession) cancelSession() {
	s.mu.Lock()
	if s.state == "pending" {
		s.state = "cancelled"
		s.message = "已取消登录"
	}
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()
	s.cancel()
	killTree(s.cmd)
}

func (m *cliManager) session(id, sessionID string) *cliLoginSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sessionID != "" {
		return m.sessions[sessionID]
	}
	// 前端契约把会话 ID 直接放在 id 字段（status/input/cancel 同名），
	// 先按会话 ID 精确匹配，再退回按 CLI 名找最新会话。
	if id != "" {
		if s := m.sessions[id]; s != nil {
			return s
		}
	}
	var latest *cliLoginSession
	for _, s := range m.sessions {
		if (id == "" || s.CLI == id) && (latest == nil || s.started.After(latest.started)) {
			latest = s
		}
	}
	return latest
}

func (m *cliManager) loginInput(id, sessionID, text string) (map[string]any, error) {
	s := m.session(id, sessionID)
	if s == nil {
		return nil, errors.New("no active login session")
	}
	if !s.isRunning() {
		return s.view(), nil
	}
	if strings.ContainsAny(text, "\r\n") || len(text) > 8192 {
		return nil, errors.New("invalid login input")
	}
	if _, e := io.WriteString(s.stdin, text+"\n"); e != nil {
		return nil, errors.New("could not send login input")
	}
	// 不再固定干等 1.5 秒：写入后立即唤醒轮询协程去查凭据，接口马上返回，
	// 前端马上进入快速轮询，省掉提交后的整段空窗。
	if s.wake != nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return s.view(), nil
}

func (m *cliManager) cancelLogin(id, sessionID string) bool {
	s := m.session(id, sessionID)
	if s == nil {
		return false
	}
	s.cancelSession()
	return true
}

// ---------------- HTTP middleware ----------------

func cliDiscovery(next http.Handler, look func(string) (string, error)) http.Handler {
	return cliDiscoveryWithManager(next, newCLIManager("", look))
}

func cliDiscoveryWithManager(next http.Handler, m *cliManager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/migration/cli") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", 403)
			return
		}
		switch r.URL.Path {
		case "/migration/cli":
			if r.Method != "GET" {
				http.Error(w, "GET required", 405)
				return
			}
			refresh := r.URL.Query().Get("refresh") == "1"
			_ = json.NewEncoder(w).Encode(m.list(r.Context(), refresh))
		case "/migration/cli/recheck":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			var body struct {
				Action string `json:"action"`
				ID     string `json:"id"`
			}
			if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&body); err != nil && err != io.EOF {
				http.Error(w, "invalid request", 400)
				return
			}
			if body.Action != "" && strings.ToLower(strings.TrimSpace(body.Action)) != "recheck" {
				http.Error(w, "unknown action", 400)
				return
			}
			id := strings.ToLower(strings.TrimSpace(body.ID))
			out, err := m.recheck(r.Context(), id)
			if err != nil {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(out)
		case "/migration/cli/install":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			id, ok := decodeCLIID(w, r)
			if !ok {
				return
			}
			spec, ok := cliSpecByID(id)
			if !ok {
				http.Error(w, "不支持的 CLI", 400)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
			defer cancel()
			out, err := cliInstall(ctx, spec)
			m.invalidate()
			if err != nil {
				w.WriteHeader(500)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": spec.name + " 自动安装失败：" + err.Error(), "detail": out})
				return
			}
			status := m.probe(r.Context(), spec)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "detected": status.Detected, "cli": status,
				"message": spec.name + " 已安装，请点登录完成授权。"})
		case "/migration/cli/login":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			id, ok := decodeCLIID(w, r)
			if !ok {
				return
			}
			view, err := m.startLogin(r.Context(), id)
			if err != nil {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(view)
		case "/migration/cli/login/input":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			var body struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
				Text      string `json:"text"`
				Code      string `json:"code"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			text := body.Text
			if text == "" {
				text = body.Code
			}
			view, err := m.loginInput(body.ID, body.SessionID, text)
			if err != nil {
				http.Error(w, err.Error(), 409)
				return
			}
			_ = json.NewEncoder(w).Encode(view)
		case "/migration/cli/login/cancel":
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			var body struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			ok := m.cancelLogin(body.ID, body.SessionID)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": ok})
		case "/migration/cli/login/open":
			// 前端「重新打开登录页」：WebView 不能直接开系统浏览器，统一由后端拉起。
			if r.Method != "POST" {
				http.Error(w, "POST required", 405)
				return
			}
			var body struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
				URL       string `json:"url"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			raw := strings.TrimSpace(body.URL)
			s := m.session(body.ID, body.SessionID)
			if s == nil && body.ID != "" {
				s = m.session("", body.ID)
			}
			if s != nil {
				s.mu.Lock()
				u := s.url
				s.mu.Unlock()
				if u != "" {
					raw = u
				}
			}
			raw, err := safeLoginBrowserURL(raw)
			if err == nil {
				err = cliOpenBrowserFunc(raw)
			}
			if err != nil {
				w.WriteHeader(409)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "opened": true, "url": raw})
		case "/migration/cli/login/status":
			if r.Method != "GET" {
				http.Error(w, "GET required", 405)
				return
			}
			s := m.session(r.URL.Query().Get("id"), r.URL.Query().Get("session_id"))
			if s == nil {
				http.Error(w, "no login session", 404)
				return
			}
			_ = json.NewEncoder(w).Encode(s.view())
		case "/migration/cli/config":
			// 提供方实例配置：GET 读全部（密钥不回显），POST 合并保存一个。
			if r.Method == http.MethodGet {
				all, err := m.readCLIConfigs()
				if err != nil {
					w.WriteHeader(500)
					_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": "提供方配置存储不可用"})
					return
				}
				views := map[string]cliProviderConfig{}
				for id, cfg := range all.Providers {
					views[id] = cliConfigView(cfg)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "providers": views})
				return
			}
			if r.Method != http.MethodPost {
				http.Error(w, "GET or POST required", 405)
				return
			}
			if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			var body struct {
				ID string `json:"id"`
				cliConfigPatch
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
			dec.DisallowUnknownFields()
			if dec.Decode(&body) != nil {
				http.Error(w, "invalid request", 400)
				return
			}
			view, err := m.updateCLIConfig(strings.ToLower(strings.TrimSpace(body.ID)), body.cliConfigPatch)
			if err != nil {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "message": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "config": view})
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func decodeCLIID(w http.ResponseWriter, r *http.Request) (string, bool) {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "" && ct != "application/json" {
		http.Error(w, "expected JSON", 415)
		return "", false
	}
	var body struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		http.Error(w, "请求格式不对", 400)
		return "", false
	}
	body.ID = strings.TrimSpace(strings.ToLower(body.ID))
	if body.ID == "" {
		http.Error(w, "missing id", 400)
		return "", false
	}
	return body.ID, true
}

// cliLoginSnapshot 是本地 1.3.24 前端契约的登录会话快照形状。
type cliLoginSnapshot struct {
	OK         bool   `json:"ok"`
	ID         string `json:"id"`
	SessionID  string `json:"session_id"`
	CLIID      string `json:"cli_id"`
	CLI        string `json:"cli"`
	Name       string `json:"name"`
	State      string `json:"state"`
	Message    string `json:"message"`
	URL        string `json:"url,omitempty"`
	LoginURL   string `json:"login_url,omitempty"`
	Output     string `json:"output,omitempty"`
	OutputTail string `json:"output_tail,omitempty"`
	NeedsInput bool   `json:"needs_input"`
	Isolated   bool   `json:"isolated"`
}

func (s *cliLoginSession) snapshot() cliLoginSnapshot {
	v := s.view()
	str := func(k string) string { x, _ := v[k].(string); return x }
	return cliLoginSnapshot{
		OK: v["ok"] == true, ID: s.ID, SessionID: s.ID,
		CLIID: s.CLI, CLI: s.CLI, Name: str("name"),
		State: str("state"), Message: str("message"),
		URL: s.url, LoginURL: s.url,
		Output: str("output"), OutputTail: str("output_tail"),
		NeedsInput: v["needs_input"] == true, Isolated: true,
	}
}
