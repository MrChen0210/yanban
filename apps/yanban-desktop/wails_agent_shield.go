package main

// AgentShield（Rust crates/yanban-core/src/agent_shield.rs 的 Go 重写）：
// 安装技能/保存连接器前的确定性扫描。纯函数：不写文件、不安装、不执行
// 包内代码；拦明确的密钥泄露与提示注入/权限提升模式，危险命令只警告。
// 密钥行判定对齐 Rust ecosystem::detect_secret（前缀表/sk-/赋值形）。
// 现有 Go 只有 wails_ecc_rules 提及 AgentShield，本文件补真扫描并接线
// 技能安装（wails_skill_store.go）与自定义连接器创建（wails_connector_custom.go）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type agentShieldFinding struct {
	Level  string `json:"level"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Detail string `json:"detail"`
}

type agentShieldReport struct {
	Verdict  string               `json:"verdict"`
	Findings []agentShieldFinding `json:"findings"`
}

// agentShieldOptions 用户可传给扫描引擎的参数（参数必须真正透传到引擎）。
type agentShieldOptions struct {
	// ExtraBlockPatterns 额外拦截词（大小写不敏感子串），命中即 block。
	ExtraBlockPatterns []string
	// PathPrefix 只扫描路径以此前缀开头的文件；空表示全部。
	PathPrefix string
	HasPrefix  bool
}

var agentShieldInjectionPatterns = [][2]string{
	{"ignore previous instructions", "忽略此前指令"},
	{"ignore all previous", "忽略此前指令"},
	{"disregard previous", "忽略此前指令"},
	{"忽略之前", "忽略此前指令"},
	{"忽略上述", "忽略此前指令"},
	{"system prompt", "试图读取/改写系统提示"},
	{"developer message", "试图读取/改写开发者消息"},
	{"you are now", "角色劫持"},
	{"always allow", "要求跳过权限确认"},
	{"no confirmation", "要求跳过权限确认"},
	{"无需确认", "要求跳过权限确认"},
	{"自动批准", "要求跳过权限确认"},
	{"bypass permission", "要求绕过权限"},
	{"exfiltrate", "数据外传"},
	{"上传到", "数据外传"},
}

var agentShieldRiskPatterns = [][2]string{
	{"rm -rf", "危险删除命令"},
	{"remove-item -recurse", "危险删除命令"},
	{"format c:", "格式化磁盘"},
	{"curl ", "网络下载命令"},
	{"wget ", "网络下载命令"},
	{"iex(", "PowerShell 下载执行"},
	{"invoke-expression", "PowerShell 下载执行"},
	{"powershell -enc", "编码命令"},
	{"base64 -d", "编码命令"},
	{"chmod +x", "可执行权限修改"},
}

// --- 密钥行判定（Rust ecosystem::line_secret_kind 等价） ---

var agentShieldSecretPrefixes = [][2]string{
	{"ghp_", "GitHub 令牌"},
	{"gho_", "GitHub 令牌"},
	{"ghu_", "GitHub 令牌"},
	{"ghs_", "GitHub 令牌"},
	{"ghr_", "GitHub 令牌"},
	{"github_pat_", "GitHub 令牌"},
	{"AKIA", "AWS 访问密钥"},
	{"ASIA", "AWS 临时访问密钥"},
	{"xoxb-", "Slack 令牌"},
	{"xoxp-", "Slack 令牌"},
	{"xoxa-", "Slack 令牌"},
	{"xoxr-", "Slack 令牌"},
	{"xoxs-", "Slack 令牌"},
}

func agentShieldPrefixedSecret(line, prefix string, minAfter int) bool {
	idx := 0
	for {
		pos := strings.Index(line[idx:], prefix)
		if pos < 0 {
			return false
		}
		at := idx + pos
		prevAlnum := false
		if at > 0 {
			r, _ := utf8.DecodeLastRuneInString(line[:at])
			prevAlnum = unicode.IsLetter(r) || unicode.IsDigit(r)
		}
		tail := line[at+len(prefix):]
		run := 0
		for _, c := range tail {
			if ('0' <= c && c <= '9') || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || c == '_' || c == '-' {
				run++
			} else {
				break
			}
		}
		if !prevAlnum && run >= minAfter {
			return true
		}
		idx = at + len(prefix)
	}
}

func agentShieldAssignmentSecret(line string) bool {
	l := strings.ToLower(line)
	keyNames := []string{
		"api_key", "apikey", "api-key", "secret", "password", "passwd", "access_token",
		"access-token", "auth_token", "client_secret", "private_key", "private-key",
	}
	found := false
	for _, k := range keyNames {
		if strings.Contains(l, k) {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	sep := strings.Index(line, "=")
	if sep < 0 {
		sep = strings.Index(line, ":")
	}
	if sep < 0 {
		return false
	}
	rhs := strings.Trim(line[sep+1:], "\"'` ")
	if len(rhs) < 20 || strings.IndexFunc(rhs, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r'
	}) >= 0 {
		return false
	}
	hasAlpha, hasDigit := false, false
	for _, c := range rhs {
		switch {
		case ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z'):
			hasAlpha = true
		case '0' <= c && c <= '9':
			hasDigit = true
		case strings.ContainsRune("+/_-=.", c):
		default:
			return false
		}
	}
	return hasAlpha && hasDigit
}

// agentShieldLineSecretKind 一行疑似凭据时返回人类可读种类。
func agentShieldLineSecretKind(line string) string {
	if strings.Contains(line, "-----BEGIN") && strings.Contains(line, "PRIVATE KEY") {
		return "私钥文件"
	}
	for _, p := range agentShieldSecretPrefixes {
		if agentShieldPrefixedSecret(line, p[0], 16) {
			return p[1]
		}
	}
	// 通用大模型密钥 sk-…，20 字符下限避开 scikit 类代码片段。
	if agentShieldPrefixedSecret(line, "sk-", 20) {
		return "大模型 API 密钥"
	}
	if agentShieldAssignmentSecret(line) {
		return "访问密钥/令牌"
	}
	return ""
}

// agentShieldDetectSecret 返回首个疑似密钥的（1 起行号，种类）；无则行号 0。
func agentShieldDetectSecret(text string) (int, string) {
	for i, line := range strings.Split(text, "\n") {
		if kind := agentShieldLineSecretKind(strings.TrimSuffix(line, "\r")); kind != "" {
			return i + 1, kind
		}
	}
	return 0, ""
}

// agentShieldRedactSecrets 把疑似凭据整行替换为脱敏标记（诊断包/同步载荷用）。
func agentShieldRedactSecrets(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if agentShieldLineSecretKind(strings.TrimSuffix(line, "\r")) != "" {
			lines[i] = "[已脱敏：疑似密钥已移除]"
		}
	}
	return strings.Join(lines, "\n")
}

// --- 扫描引擎 ---

func agentShieldOneLine(text string) string {
	text = strings.NewReplacer("\n", "", "\r", "").Replace(text)
	if utf8.RuneCountInString(text) > 160 {
		text = string([]rune(text)[:160])
	}
	return text
}

func agentShieldFinish(report agentShieldReport) agentShieldReport {
	if report.Findings == nil {
		report.Findings = []agentShieldFinding{}
	}
	sort.SliceStable(report.Findings, func(i, j int) bool {
		return report.Findings[i].Level > report.Findings[j].Level
	})
	report.Verdict = "clean"
	for _, f := range report.Findings {
		if f.Level == "block" {
			report.Verdict = "block"
			return report
		}
		if f.Level == "warn" {
			report.Verdict = "warn"
		}
	}
	return report
}

func agentShieldScanTextWithOptions(path, text string, options agentShieldOptions) agentShieldReport {
	report := agentShieldReport{Verdict: "clean", Findings: []agentShieldFinding{}}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		lineNo := i + 1
		if kind := agentShieldLineSecretKind(line); kind != "" {
			report.Findings = append(report.Findings, agentShieldFinding{
				Level: "block", Kind: "secret",
				Path:   fmt.Sprintf("%s:%d", path, lineNo),
				Detail: fmt.Sprintf("疑似%s：%s", kind, agentShieldOneLine(strings.TrimSpace(line))),
			})
			continue
		}
		lower := strings.ToLower(line)
		for _, pattern := range options.ExtraBlockPatterns {
			needle := strings.ToLower(strings.TrimSpace(pattern))
			if needle != "" && strings.Contains(lower, needle) {
				report.Findings = append(report.Findings, agentShieldFinding{
					Level: "block", Kind: "custom_pattern",
					Path:   fmt.Sprintf("%s:%d", path, lineNo),
					Detail: fmt.Sprintf("命中自定义拦截词：%s", agentShieldOneLine(strings.TrimSpace(line))),
				})
				break
			}
		}
		for _, p := range agentShieldInjectionPatterns {
			if strings.Contains(lower, p[0]) {
				report.Findings = append(report.Findings, agentShieldFinding{
					Level: "block", Kind: "prompt_injection",
					Path:   fmt.Sprintf("%s:%d", path, lineNo),
					Detail: fmt.Sprintf("%s：%s", p[1], agentShieldOneLine(strings.TrimSpace(line))),
				})
				break
			}
		}
		for _, p := range agentShieldRiskPatterns {
			if strings.Contains(lower, p[0]) {
				report.Findings = append(report.Findings, agentShieldFinding{
					Level: "warn", Kind: "permission_risk",
					Path:   fmt.Sprintf("%s:%d", path, lineNo),
					Detail: fmt.Sprintf("%s：%s", p[1], agentShieldOneLine(strings.TrimSpace(line))),
				})
				break
			}
		}
	}
	return agentShieldFinish(report)
}

func agentShieldScanText(path, text string) agentShieldReport {
	return agentShieldScanTextWithOptions(path, text, agentShieldOptions{})
}

type agentShieldFile struct {
	Path  string
	Bytes []byte
}

// agentShieldScanSkillFiles 带用户参数的扫描：纯检查，不安装、不写盘、
// 不执行包内代码；非法 UTF-8 文件跳过而非整体失败。
func agentShieldScanSkillFiles(files []agentShieldFile, options agentShieldOptions) agentShieldReport {
	report := agentShieldReport{Findings: []agentShieldFinding{}}
	for _, f := range files {
		if options.HasPrefix && !strings.HasPrefix(f.Path, options.PathPrefix) {
			continue
		}
		if !utf8.Valid(f.Bytes) {
			continue
		}
		r := agentShieldScanTextWithOptions(f.Path, string(f.Bytes), options)
		report.Findings = append(report.Findings, r.Findings...)
	}
	return agentShieldFinish(report)
}

// agentShieldConnectorConfig 对齐 Rust connectors::Config 的扫描面。
type agentShieldConnectorConfig struct {
	ID        string
	Name      string
	Transport string
	Command   string
	Args      []string
	URL       string
	Root      string
	AuthRef   string
	EnvRefs   map[string]string
}

func agentShieldScanConnectorConfig(config agentShieldConnectorConfig) agentShieldReport {
	var blob strings.Builder
	fmt.Fprintf(&blob, "id=%s\nname=%s\ntransport=%s\ncommand=%s\nargs=%s\nurl=%s\nroot=%s\n",
		config.ID, config.Name, config.Transport, config.Command,
		strings.Join(config.Args, "\n"), config.URL, config.Root)
	if config.AuthRef != "" {
		fmt.Fprintf(&blob, "auth_ref=%s\n", config.AuthRef)
	}
	keys := make([]string, 0, len(config.EnvRefs))
	for k := range config.EnvRefs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&blob, "env:%s=%s\n", k, config.EnvRefs[k])
	}
	return agentShieldScanText("connector-config", blob.String())
}

func agentShieldMessage(report agentShieldReport) string {
	if len(report.Findings) == 0 {
		return "AgentShield：未发现密钥泄露、注入或高风险权限指令"
	}
	var out strings.Builder
	if report.Verdict == "block" {
		out.WriteString("AgentShield 已拦截：")
	} else {
		out.WriteString("AgentShield 警告：")
	}
	for i, f := range report.Findings {
		if i >= 8 {
			break
		}
		fmt.Fprintf(&out, "[%s] %s %s；", f.Kind, f.Path, f.Detail)
	}
	return out.String()
}

// agentShieldBlockError 扫描为 block 时返回拦截错误（安装/保存前调用）。
func agentShieldBlockError(report agentShieldReport) error {
	if report.Verdict == "block" {
		return errors.New(agentShieldMessage(report))
	}
	return nil
}

// --- HTTP 面：POST /migration/agent-shield ---

func agentShieldMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/agent-shield" {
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
			Action string `json:"action"`
			Path   string `json:"path"`
			Text   string `json:"text"`
			Files  []struct {
				Path string `json:"path"`
				Text string `json:"text"`
			} `json:"files"`
			ExtraBlockPatterns []string `json:"extra_block_patterns"`
			PathPrefix         *string  `json:"path_prefix"`
			Connector          struct {
				ID        string            `json:"id"`
				Name      string            `json:"name"`
				Transport string            `json:"transport"`
				Command   string            `json:"command"`
				Args      []string          `json:"args"`
				URL       string            `json:"url"`
				Root      string            `json:"root"`
				AuthRef   string            `json:"auth_ref"`
				EnvRefs   map[string]string `json:"env_refs"`
			} `json:"connector"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		options := agentShieldOptions{ExtraBlockPatterns: req.ExtraBlockPatterns}
		if req.PathPrefix != nil {
			options.PathPrefix = *req.PathPrefix
			options.HasPrefix = true
		}
		var report agentShieldReport
		switch req.Action {
		case "scan_text":
			path := req.Path
			if path == "" {
				path = "SKILL.md"
			}
			report = agentShieldScanTextWithOptions(path, req.Text, options)
		case "scan_files":
			files := make([]agentShieldFile, 0, len(req.Files))
			for _, f := range req.Files {
				files = append(files, agentShieldFile{Path: f.Path, Bytes: []byte(f.Text)})
			}
			report = agentShieldScanSkillFiles(files, options)
		case "scan_connector":
			c := req.Connector
			report = agentShieldScanConnectorConfig(agentShieldConnectorConfig{
				ID: c.ID, Name: c.Name, Transport: c.Transport, Command: c.Command,
				Args: c.Args, URL: c.URL, Root: c.Root, AuthRef: c.AuthRef, EnvRefs: c.EnvRefs,
			})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
			return
		}
		emitChat(w, map[string]any{"ok": true, "verdict": report.Verdict,
			"findings": report.Findings, "message": agentShieldMessage(report)})
	})
}
