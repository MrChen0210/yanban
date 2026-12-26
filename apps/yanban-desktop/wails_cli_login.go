package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// CLI 登录隔离：研伴给每个 CLI 独立授权目录，绝不写用户本机默认登录。
// Codex: CODEX_HOME + file 凭据存储（避开系统钥匙串共享槽）；
// Claude Code: CLAUDE_CONFIG_DIR；OpenCode: XDG data/config/state/cache；
// Antigravity: 独立 HOME/USERPROFILE/GEMINI_HOME + acp --gemini-dir。
// 登录进程后台隐藏运行（CREATE_NO_WINDOW），只打开浏览器，研伴内显示状态、
// 回填验证码，不弹 PowerShell/CMD 黑窗。

var cliStateDir string // main 注入研伴状态目录；为空时按默认配置目录推导

func cliAuthRoot() (string, error) {
	dir := cliStateDir
	if dir == "" {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(cfg, "cn.yanban.app")
	}
	root := filepath.Join(dir, "cli-auth")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	return root, nil
}

// cliIsolatedEnv 返回该 CLI 在研伴独立授权目录下运行的环境与登录参数。
func cliIsolatedEnv(spec cliSpec) ([]string, []string, error) {
	root, err := cliAuthRoot()
	if err != nil {
		return nil, nil, err
	}
	home := filepath.Join(root, spec.id)
	if err := os.MkdirAll(home, 0700); err != nil {
		return nil, nil, err
	}
	strip := map[string]bool{
		"CODEX_HOME": true, "CLAUDE_CONFIG_DIR": true,
		"XDG_DATA_HOME": true, "XDG_CONFIG_HOME": true,
		"XDG_STATE_HOME": true, "XDG_CACHE_HOME": true,
		"OPENCODE_CONFIG": true, "OPENCODE_CONFIG_DIR": true, "OPENCODE_CONFIG_CONTENT": true,
		"GEMINI_HOME": true, "ANTIGRAVITY_APP_DATA_DIR": true,
	}
	// 环境变量凭据会盖过浏览器登录、也可能把本机账号带进来，登录时一律剔除。
	for _, k := range []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN",
		"CLAUDE_CODE_OAUTH_TOKEN", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"CODEX_API_KEY", "CODEX_ACCESS_TOKEN",
	} {
		strip[k] = true
	}
	env := []string{}
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if !strip[strings.ToUpper(k)] {
			env = append(env, e)
		}
	}
	env = append(env, "NO_COLOR=1", "FORCE_COLOR=0", "TERM=dumb")
	args := spec.loginArgs
	switch spec.id {
	case "codex":
		if err := seedCodexFileCredentials(home); err != nil {
			return nil, nil, err
		}
		env = append(env, "CODEX_HOME="+home)
	case "claude":
		env = append(env, "CLAUDE_CONFIG_DIR="+home)
	case "opencode":
		for _, sub := range []string{"data", "config", "state", "cache"} {
			if err := os.MkdirAll(filepath.Join(home, sub), 0700); err != nil {
				return nil, nil, err
			}
		}
		env = append(env,
			"XDG_DATA_HOME="+filepath.Join(home, "data"),
			"XDG_CONFIG_HOME="+filepath.Join(home, "config"),
			"XDG_STATE_HOME="+filepath.Join(home, "state"),
			"XDG_CACHE_HOME="+filepath.Join(home, "cache"),
			"OPENCODE_CONFIG_DIR="+filepath.Join(home, "config", "opencode"),
		)
	case "antigravity":
		geminiDir := filepath.Join(home, ".gemini")
		for _, d := range []string{
			filepath.Join(geminiDir, "antigravity-cli"),
			filepath.Join(home, "AppData", "Roaming"),
			filepath.Join(home, "AppData", "Local"),
		} {
			if err := os.MkdirAll(d, 0700); err != nil {
				return nil, nil, err
			}
		}
		// 覆盖 HOME/USERPROFILE/APPDATA：agy 无 CODEX_HOME 等价变量，
		// 只能整套 profile 隔离；--gemini-dir 再把状态钉在研伴目录。
		env = filterEnvKeys(env, "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA")
		env = append(env,
			"HOME="+home, "USERPROFILE="+home,
			"APPDATA="+filepath.Join(home, "AppData", "Roaming"),
			"LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"),
			"GEMINI_HOME="+geminiDir,
			"ANTIGRAVITY_APP_DATA_DIR=antigravity-cli",
			// Windows 钥匙串是每用户单槽，不强制文件存储会挤掉本机 agy 登录。
			"AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1",
		)
		args = []string{"acp", "--login", "--gemini-dir", geminiDir, "--app-data-dir", "antigravity-cli"}
	}
	return env, args, nil
}

func filterEnvKeys(env []string, keys ...string) []string {
	drop := map[string]bool{}
	for _, k := range keys {
		drop[strings.ToUpper(k)] = true
	}
	out := env[:0]
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		if !drop[strings.ToUpper(k)] {
			out = append(out, e)
		}
	}
	return out
}

// seedCodexFileCredentials 强制 Codex 凭据落 CODEX_HOME/auth.json，
// 不进系统钥匙串共享槽，否则独立目录仍可能挤掉本机登录。
func seedCodexFileCredentials(home string) error {
	path := filepath.Join(home, "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text := string(raw)
	var add []string
	for _, key := range []string{"cli_auth_credentials_store", "mcp_oauth_credentials_store"} {
		if !regexp.MustCompile(`(?m)^\s*` + key + `\s*=`).MatchString(text) {
			add = append(add, key+` = "file"`)
		}
	}
	if len(add) == 0 {
		return nil
	}
	// 顶层键必须在任何 [table] 之前，统一前置。
	text = strings.Join(add, "\n") + "\n" + text
	return os.WriteFile(path, []byte(text), 0600)
}

type cliLoginSession struct {
	mu        sync.Mutex
	id        string
	cliID     string
	name      string
	state     string // running / succeeded / failed / cancelled
	message   string
	url       string
	output    string
	needsIn   bool
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	cancel    context.CancelFunc
	redact    []string
	startedAt time.Time
}

type cliLoginSnapshot struct {
	OK         bool   `json:"ok"`
	ID         string `json:"id"`
	CLIID      string `json:"cli_id"`
	Name       string `json:"name"`
	State      string `json:"state"`
	Message    string `json:"message"`
	URL        string `json:"url,omitempty"`
	Output     string `json:"output,omitempty"`
	NeedsInput bool   `json:"needs_input"`
	Isolated   bool   `json:"isolated"`
}

func (s *cliLoginSession) snapshot() cliLoginSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cliLoginSnapshot{
		OK: s.state != "failed", ID: s.id, CLIID: s.cliID, Name: s.name,
		State: s.state, Message: s.message, URL: s.url,
		Output: tailText(s.output, 1200), NeedsInput: s.needsIn && s.state == "running",
		Isolated: true,
	}
}

func tailText(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

var (
	cliLoginMu       sync.Mutex
	cliLoginSessions = map[string]*cliLoginSession{}
	cliLoginByCLI    = map[string]string{}
	ansiRe           = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|\x1b\\][^\a]*\a|\r")
	urlRe            = regexp.MustCompile(`https://[^\s"'<>]+`)
)

func newSessionID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// startCLILogin 后台隐藏启动登录：只打开浏览器，不弹黑窗，不碰本机默认授权。
func startCLILogin(spec cliSpec) (*cliLoginSession, error) {
	cliLoginMu.Lock()
	if id, ok := cliLoginByCLI[spec.id]; ok {
		if s := cliLoginSessions[id]; s != nil && s.snapshot().State == "running" {
			cliLoginMu.Unlock()
			return s, nil
		}
	}
	cliLoginMu.Unlock()

	path, err := cliLookPath(spec.cmd)
	if err != nil {
		return nil, fmt.Errorf("%s 尚未安装，请先点安装", spec.name)
	}
	env, args, err := cliIsolatedEnv(spec)
	if err != nil {
		return nil, fmt.Errorf("研伴独立授权目录创建失败：%w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	hideConsole(cmd) // CREATE_NO_WINDOW + HideWindow：全程无黑窗
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("%s 登录启动失败：%w", spec.name, err)
	}
	s := &cliLoginSession{
		id: newSessionID(), cliID: spec.id, name: spec.name, state: "running",
		message: "已在后台打开浏览器登录（研伴独立授权，不影响本机原登录），不会弹出黑窗。请在浏览器完成登录。",
		cmd:     cmd, stdin: stdin, cancel: cancel, startedAt: time.Now(),
	}
	cliLoginMu.Lock()
	cliLoginSessions[s.id] = s
	cliLoginByCLI[spec.id] = s.id
	cliLoginMu.Unlock()

	go s.pump(stdout)
	go s.pump(stderr)
	go func() {
		err := cmd.Wait()
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.state != "running" {
			return
		}
		s.needsIn = false
		if err == nil {
			s.state = "succeeded"
			s.message = spec.name + " 登录完成（研伴独立授权，本机原登录未受影响）。"
		} else if ctx.Err() == context.DeadlineExceeded {
			s.state = "failed"
			s.message = spec.name + " 登录超时，已停止后台进程。可重新点登录。"
		} else {
			s.state = "failed"
			s.message = spec.name + " 登录未完成：" + cliFirstLine(tailText(s.output, 400))
			if strings.TrimSpace(s.output) == "" {
				s.message = spec.name + " 登录未完成（" + err.Error() + "），可重新点登录。"
			}
		}
	}()
	return s, nil
}

func cliFirstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func (s *cliLoginSession) pump(r io.Reader) {
	reader := bufio.NewReader(r)
	buf := make([]byte, 1024)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			s.appendOutput(string(buf[:n]))
		}
		if err != nil {
			return
		}
	}
}

func (s *cliLoginSession) appendOutput(chunk string) {
	clean := ansiRe.ReplaceAllString(chunk, "")
	s.mu.Lock()
	for _, secret := range s.redact {
		if secret != "" {
			clean = strings.ReplaceAll(clean, secret, "•••")
		}
	}
	s.output = tailText(s.output+clean, 8000)
	if s.url == "" {
		if u := urlRe.FindString(s.output); u != "" {
			s.url = strings.TrimRight(u, ".,;:!?)\"]}")
		}
	}
	lower := strings.ToLower(s.output)
	// Antigravity：浏览器登录后页面给一串 key，须回填输入框。
	if s.cliID == "antigravity" && s.url != "" {
		s.needsIn = true
	}
	s.needsIn = s.needsIn || containsAny(lower,
		"paste code", "enter code", "authorization code", "verification code",
		"enter the code", "api key", "paste the", "请输入", "验证码", "授权码")
	if s.state == "running" && s.needsIn {
		if s.cliID == "antigravity" {
			s.message = "浏览器已打开。登录后页面会给一串 key，把它填回研伴输入框即可登录（不要关研伴）。"
		} else {
			s.message = "浏览器已打开。完成授权后，把页面显示的验证码填回研伴（不要关研伴）。"
		}
	}
	// Antigravity acp --login 登录后可能常驻 ACP 服务，见到成功标记即收尾。
	done := s.cliID == "antigravity" && containsAny(lower,
		"login successful", "signed in", "successfully logged in",
		"authentication successful", "已登录")
	if done && s.state == "running" {
		s.state = "succeeded"
		s.needsIn = false
		s.message = s.name + " 登录完成（研伴独立授权，本机原登录未受影响）。"
	}
	cmd := s.cmd
	s.mu.Unlock()
	if done && cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func cliLoginSessionByID(id string) *cliLoginSession {
	cliLoginMu.Lock()
	defer cliLoginMu.Unlock()
	if s := cliLoginSessions[id]; s != nil {
		return s
	}
	if sid, ok := cliLoginByCLI[id]; ok {
		return cliLoginSessions[sid]
	}
	return nil
}

func (s *cliLoginSession) sendInput(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("验证码不能为空")
	}
	s.mu.Lock()
	if s.state != "running" {
		s.mu.Unlock()
		return fmt.Errorf("登录已结束，请重新点登录")
	}
	s.redact = append(s.redact, text)
	s.needsIn = false
	s.message = "已提交，正在确认登录…"
	stdin := s.stdin
	s.mu.Unlock()
	_, err := io.WriteString(stdin, text+"\n")
	return err
}

func (s *cliLoginSession) cancelLogin() {
	s.mu.Lock()
	if s.state == "running" {
		s.state = "cancelled"
		s.needsIn = false
		s.message = "已取消登录，本机原登录未受影响。"
	}
	cmd, cancel := s.cmd, s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
