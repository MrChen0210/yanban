package main

// 连接器目录：内置连接器清单 + 启用开关 + 配置落盘（原子写），重启保持。
// 安全边界：密钥字段只存「是否已设置 + 尾号掩码」，明文既不落盘也不回传；
// 真调用连接器时密钥须另走系统安全存储（DPAPI/Secure Vault），本层只管目录与配置状态。
// 授权：能构造跳转 URL 的如实构造，缺配置（如 GitHub OAuth 缺 client_id）如实报错，不假装已授权。
import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// connectorField 配置字段定义：前端点卡片进配置页按此渲染表单。
type connectorField struct {
	Key         string   `json:"key"`
	Label       string   `json:"label"`
	Type        string   `json:"type"` // text|password|email|url|select
	Required    bool     `json:"required"`
	Secret      bool     `json:"secret"` // true 时只存已设置+掩码
	Placeholder string   `json:"placeholder,omitempty"`
	Help        string   `json:"help,omitempty"`
	Options     []string `json:"options,omitempty"` // select 用
}

// connectorDef 内置连接器定义（目录数据，不落盘）。
type connectorDef struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	AuthType    string           `json:"auth_type"` // oauth|token|custom-http|none
	Fields      []connectorField `json:"fields"`
	// Availability: available=已真接通可启用；coming_soon=即将推出，
	// 前端标明且后端拒绝启用/收集密钥（本地 1.3.24，腾讯文档业务
	// 工具已由服务器批次登记，现为 available）。
	Availability     string `json:"availability"`
	AvailabilityNote string `json:"availability_note,omitempty"`
	// BATCH13: 自定义 HTTP 连接器元数据（内置连接器为空）
	Custom     bool   `json:"custom,omitempty"`
	URL        string `json:"url,omitempty"`
	Method     string `json:"method,omitempty"`
	AuthHeader string `json:"auth_header,omitempty"`
	AuthPrefix string `json:"auth_prefix,omitempty"`
}

func (d connectorDef) comingSoon() bool { return d.Availability != "available" }

// connectorSecretState 密钥字段的落盘形态：只有是否已设置与尾号掩码。
type connectorSecretState struct {
	Set  bool   `json:"set"`
	Mask string `json:"mask,omitempty"` // 如 ••••wxyz（尾 4 位）
}

// connectorState 单个连接器的用户状态。
type connectorState struct {
	Enabled bool                            `json:"enabled"`
	Values  map[string]string               `json:"values"`  // 非密钥字段明文
	Secrets map[string]connectorSecretState `json:"secrets"` // 密钥字段只存状态
}

// connectorView 目录条目 + 用户状态（密钥只回状态，绝不回明文）。
type connectorView struct {
	connectorDef
	Enabled             bool                            `json:"enabled"`
	Configured          bool                            `json:"configured"` // 必填字段是否齐全
	Authorized          bool                            `json:"authorized"` // 只有真实凭据（Token/已保存密钥）就绪才为 true
	AuthorizationStatus string                          `json:"authorization_status"`
	NextStep            string                          `json:"next_step,omitempty"`
	Values              map[string]string               `json:"values"`
	Secrets             map[string]connectorSecretState `json:"secrets"`
	Tools               []connectorToolInfo             `json:"tools,omitempty"`
}

type connectorOAuthPending struct {
	ConnectorID string
	RedirectURI string
	ExpiresAtMS int64
}

type connectorStore struct {
	path   string // connectors-state.json
	mu     sync.Mutex
	now    func() time.Time
	getenv func(string) string // 测试注入；nil 时用 os.Getenv
	// 真实调用通道的可注入依赖（生产留空使用真实网络/TLS）。
	httpClient          *http.Client
	githubAPIBase       string
	githubDeviceCodeURL string
	githubTokenURL      string
	cloudbaseAPIBase    string
	tencentDocsAPIBase  string
	smtpDial            func(host string) (net.Conn, error)
	imapDial            func(host string) (net.Conn, error)
	oauthStates         map[string]connectorOAuthPending
	// BATCH8: 连接器运行时（超时/重试/熔断），懒初始化；测试可注入缩短参数。
	runtimeMu sync.Mutex
	// BATCH16: 全局权限偏好与任务级权限解析（生产由 main 注入）；审批存储用于 ask 写类工具挂起。
	prefs             *preferences
	approvals         *miniApprovalStore
	permissionForTask func(taskID string) (mode, source string)
	circuits          map[string]*connectorCircuitState
	callTimeout       time.Duration
	maxRetries        int
	maxRetriesSet     bool
	retryBackoff      time.Duration
	circuitThreshold  int
	circuitOpenFor    time.Duration
	runtimeNow        func() time.Time
	sleepFn           func(context.Context, time.Duration) error
	maxResponseBytes  int64
	// BATCH6: connectors-state.json 损坏隔离恢复标记
	recovered     bool
	recoveredFile string
}

func (s *connectorStore) recoveredStatus() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"recovered": s.recovered}
	if s.recovered && s.recoveredFile != "" {
		out["recovered_file"] = s.recoveredFile
	}
	return out
}

type connectorRequest struct {
	Action      string            `json:"action"` // list|toggle|configure|authorize|oauth_device_start|oauth_device_poll|oauth_callback|call_tool
	ID          string            `json:"id"`
	Enabled     *bool             `json:"enabled"` // toggle：缺省则翻转
	Values      map[string]string `json:"values"`  // configure：字段键->值，空串=清除
	Tool        string            `json:"tool"`
	Args        json.RawMessage   `json:"args"`
	TaskID      string            `json:"task_id,omitempty"`
	DeviceCode  string            `json:"device_code"`
	Code        string            `json:"code"`
	State       string            `json:"state"`
	RedirectURL string            `json:"redirect_url"`
}

// builtinConnectors 内置连接器：点卡片直接进配置，能授权的跳授权页。
var builtinConnectors = []connectorDef{
	{ID: "github", Name: "GitHub", AuthType: "oauth", Availability: "available",
		Description: "仓库、Issue 与 Release：查看研伴更新源、同步源码与发布版本。优先 OAuth 授权，Token 作兜底。",
		Fields: []connectorField{
			{Key: "client_id", Label: "OAuth Client ID", Type: "text",
				Placeholder: "Iv1.xxxxxxxxxxxxxxxx",
				Help:        "在 GitHub 建 OAuth App（启用 Device Flow）后填入；也可由环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID 提供。未配置时授权会如实报错。"},
			{Key: "client_secret", Label: "OAuth Client Secret（回调换令牌用）", Type: "password", Secret: true,
				Help: "走授权码回调 oauth_callback 时必需；Device Flow 或 Personal Access Token 兜底不需要。也可由环境变量 YANBAN_GITHUB_OAUTH_CLIENT_SECRET 提供。"},
			{Key: "redirect_uri", Label: "回调地址 Redirect URI", Type: "url", Placeholder: "https://…/callback",
				Help: "OAuth App 中登记的回调地址；走授权码回调时必填。"},
			{Key: "username", Label: "GitHub 用户名", Type: "text", Placeholder: "你的 GitHub 用户名"},
			{Key: "token", Label: "Personal Access Token（兜底 / OAuth 写入）", Type: "password", Secret: true,
				Help: "OAuth 不可用时的兜底，或由 OAuth 授权回调/Device Flow 自动写入。使用系统凭据库（DPAPI）加密保存，明文不落盘不回传。"},
			{Key: "refresh_token", Label: "OAuth 刷新令牌（自动写入）", Type: "password", Secret: true,
				Help: "GitHub OAuth（过期令牌模式）授权响应含 refresh_token 时自动写入并加密保存，供访问令牌过期后自动刷新。"},
		}},
	{ID: "tencent-docs", Name: "腾讯文档", AuthType: "oauth", Availability: "available",
		Description: "腾讯文档在线文档与表格：读取、整理与导出。走腾讯开放平台 OAuth 授权，不填密钥。",
		Fields: []connectorField{
			{Key: "app_id", Label: "腾讯开放平台 AppID", Type: "text",
				Help: "在腾讯开放平台创建应用并通过审核后获得；未配置时授权会如实报错。"},
			{Key: "open_id", Label: "OpenID（OAuth 回调自动回填）", Type: "text",
				Help: "腾讯文档 OpenID；授权回调令牌响应里的 user_id 会自动写入。调用业务 API 必需。"},
			{Key: "auth_url", Label: "授权端点 URL", Type: "url",
				Placeholder: "https://…",
				Help:        "开放平台应用审核通过后下发的授权端点；填好后授权动作按 app_id+state 构造跳转 URL。"},
			{Key: "token_url", Label: "令牌交换端点 URL", Type: "url",
				Placeholder: "https://…/oauth/token",
				Help:        "OAuth 回调 oauth_callback 用授权码换令牌的端点；未配置时回调会如实报缺配置。"},
			{Key: "client_secret", Label: "OAuth Client Secret", Type: "password", Secret: true,
				Help: "开放平台应用密钥；回调换令牌必需。使用系统凭据库（DPAPI）加密保存。"},
			{Key: "redirect_uri", Label: "回调地址 Redirect URI", Type: "url",
				Placeholder: "https://…/callback"},
			{Key: "access_token", Label: "OAuth 访问令牌（回调自动写入）", Type: "password", Secret: true,
				Help: "由 oauth_callback 授权码交换后自动写入并加密保存，一般无需手填。"},
			{Key: "refresh_token", Label: "OAuth 刷新令牌（回调自动写入）", Type: "password", Secret: true,
				Help: "由 oauth_callback 授权码交换后自动写入并加密保存。"},
		}},
	{ID: "qq-mail", Name: "QQ 邮箱", AuthType: "token", Availability: "available",
		Description: "QQ 邮箱 / IMAP 邮箱收发：支持 QQ 邮箱、腾讯企业邮箱（imap.exmail.qq.com / smtp.exmail.qq.com）与 163 邮箱，用授权码登录 IMAP/SMTP。",
		Fields: []connectorField{
			{Key: "email", Label: "邮箱地址", Type: "email", Required: true, Placeholder: "name@qq.com"},
			{Key: "auth_code", Label: "邮箱授权码", Type: "password", Required: true, Secret: true,
				Help: "QQ 邮箱设置里生成的授权码，不是 QQ 密码。使用系统凭据库（DPAPI）加密保存，明文不落盘不回传。"},
			{Key: "imap_host", Label: "IMAP 服务器", Type: "text", Placeholder: "imap.qq.com", Help: "QQ 邮箱默认 imap.qq.com；企业邮箱填 imap.exmail.qq.com，163 填 imap.163.com。"},
			{Key: "smtp_host", Label: "SMTP 服务器", Type: "text", Placeholder: "smtp.qq.com"},
		}},
	{ID: "tencent-ses", Name: "腾讯云 SES 邮件", AuthType: "token", Availability: "available",
		Description: "腾讯云邮件推送 SES 收发：noreply@mail.hebiace.xyz 发信与专属收件箱收信，密钥由云端保管，桌面只存加密访问令牌。",
		Fields: []connectorField{
			{Key: "access_token", Label: "邮箱访问令牌", Type: "password", Required: true, Secret: true,
				Help: "与云端 yanbanSesMail 环境变量 MAIL_ACCESS_TOKEN 配对的随机令牌；使用系统凭据库（DPAPI）加密保存，明文不落盘不回传。"},
			{Key: "from_address", Label: "默认发件人（可选）", Type: "text",
				Placeholder: "研伴 <noreply@mail.hebiace.xyz>", Help: "支持「昵称 <邮箱地址>」格式，留空使用云端默认（研伴 <noreply@mail.hebiace.xyz>）。"},
			{Key: "endpoint", Label: "收信云服务地址（可选）", Type: "url",
				Placeholder: defaultSesMailEndpoint, Help: "一般留空使用研伴默认 SES 云函数地址；自建部署时填写自己的 yanbanSesMail HTTP 地址。"},
		}},
	{ID: "tencent-cloudbase", Name: "腾讯云 CloudBase", AuthType: "token", Availability: "available",
		Description: "云开发环境：云函数、数据库与小程序后端（研伴微信登录/助理中继所在环境）。",
		Fields: []connectorField{
			{Key: "env_id", Label: "环境 ID", Type: "text", Required: true, Placeholder: "如 horizontal-louse"},
			{Key: "region", Label: "地域", Type: "select", Options: []string{"ap-shanghai", "ap-guangzhou", "ap-beijing", "ap-chengdu"},
				Help: "环境所在地域。"},
			{Key: "secret_id", Label: "SecretId", Type: "text", Required: true,
				Help: "腾讯云 API 密钥 ID（标识符，非密钥本体）。"},
			{Key: "secret_key", Label: "SecretKey", Type: "password", Required: true, Secret: true,
				Help: "腾讯云 API 密钥。使用系统凭据库（DPAPI）加密保存，明文不落盘不回传。"},
		}},
	// REA 逆向分析：开源项目 morluto/rea（MIT）的本地 MCP，研伴通过
	// npx -y rea-agents@<版本> mcp 真启动并握手（见 wails_rea.go）。
	// 只用于合法学习与自有/已授权软件分析；启用前必须先确认用途，
	// 因此 legal_ack 为必填——没确认就 configured=false、不能启用。
	{ID: "rea-reverse", Name: "REA 逆向分析（MCP）", AuthType: "none", Availability: "available",
		Description: "学逆向用：REA（Reverse Engineer Anything，morluto/rea，MIT）本地 MCP，分析自有或已授权软件的二进制/Electron/.NET/APK 等。点「检测工具」看本机缺什么，点「验证 MCP 连接」真握手。只限合法学习与自有软件分析。",
		Fields: []connectorField{
			{Key: "legal_ack", Label: "用途确认", Type: "select", Required: true,
				Options: []string{"仅分析自有/已授权软件（合法学习）"},
				Help:    "必须确认后才能启用。不用于绕过授权/DRM/付费墙，IDA/Hopper 等商业工具须自备合法授权。"},
			{Key: "rea_version", Label: "REA 版本", Type: "text", Placeholder: reaPinnedVersion,
				Help: "留空用实测固定版 " + reaPinnedVersion + "；只接受 x.y.z，来源只认 npm 包 rea-agents。"},
			{Key: "ghidra_dir", Label: "Ghidra 安装目录", Type: "text", Placeholder: "如 D:\\Tools\\ghidra_12.2_PUBLIC",
				Help: "原生反编译引擎（免费）；也可设环境变量 GHIDRA_INSTALL_DIR。需 Ghidra 12.x（≥12.2）+ 64 位 JDK 25+。"},
			{Key: "java_home", Label: "JAVA_HOME（JDK 目录）", Type: "text",
				Help: "Ghidra/JADX 用的 JDK 目录；留空则用系统 java。"},
			{Key: "ida_mcp_config", Label: "IDA MCP 注册 JSON 路径", Type: "text",
				Help: "已有合法 IDA 授权时填上游 IDA MCP 注册文件；也可设 REA_IDA_MCP_CONFIG。"},
			{Key: "jadx_jar", Label: "JADX MCP JAR 路径", Type: "text",
				Help: "分析 Android APK 时填 jadx-headless-mcp JAR 路径；也可设 REA_JADX_MCP_JAR。"},
			{Key: "kuna_command", Label: "Kuna 可执行文件路径", Type: "text",
				Help: "可选开源反编译引擎；也可设 REA_KUNA_COMMAND。"},
		}},
}

func connectorByID(id string) (connectorDef, bool) {
	for _, c := range builtinConnectors {
		if c.ID == id {
			return c, true
		}
	}
	return connectorDef{}, false
}

func (s *connectorStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
func (s *connectorStore) env(key string) string {
	if s.getenv != nil {
		return s.getenv(key)
	}
	return os.Getenv(key)
}

// read 读全部连接器状态；不存在返回空，未知连接器/字段残留剔除，损坏则报错不静默吞。
func (s *connectorStore) read() (map[string]connectorState, error) {
	empty := map[string]connectorState{}
	data, exists, recovered, backup, e := durableReadFile(s.path, 1024*1024, s.clock)
	if e != nil {
		return nil, e
	}
	if recovered {
		s.recovered = true
		s.recoveredFile = backup
		return empty, nil
	}
	if !exists {
		return empty, nil
	}
	var all map[string]connectorState
	if json.Unmarshal(data, &all) != nil || all == nil {
		bp, ie := durableIsolateCorrupt(s.path, s.clock)
		if ie != nil {
			return nil, ie
		}
		s.recovered = true
		s.recoveredFile = bp
		return empty, nil
	}
	for id, st := range all {
		def, ok, derr := s.connectorDefByID(id)
		if derr != nil {
			return nil, derr
		}
		if !ok {
			delete(all, id)
			continue
		}
		if st.Values == nil {
			st.Values = map[string]string{}
		}
		if st.Secrets == nil {
			st.Secrets = map[string]connectorSecretState{}
		}
		known := map[string]connectorField{}
		for _, fd := range def.Fields {
			known[fd.Key] = fd
		}
		for k := range st.Values {
			fd, ok := known[k]
			if !ok && !connectorInternalValueKey(k) {
				delete(st.Values, k)
				continue
			}
			if ok && fd.Secret {
				delete(st.Values, k) // 密钥字段绝不以明文形态留存
			}
		}
		for k := range st.Secrets {
			if fd, ok := known[k]; !ok || !fd.Secret {
				delete(st.Secrets, k)
			}
		}
		all[id] = st
	}
	return all, nil
}

// write 原子写：临时文件 + Sync + Rename（同 schedule/artifacts 模式）。
func (s *connectorStore) write(all map[string]connectorState) error {
	return durableWriteJSON(s.path, all, 0600)
}

// view 组装单个连接器视图；configured 按必填字段（密钥看是否已设置）判定。
func connectorViewOf(def connectorDef, st connectorState) connectorView {
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	// 没有任何已填值/已设置密钥时不算已配置，避免无必填字段的连接器假报可用。
	configured := len(st.Values) > 0
	for _, sec := range st.Secrets {
		if sec.Set {
			configured = true
		}
	}
	for _, fd := range def.Fields {
		if !fd.Required {
			continue
		}
		if fd.Secret {
			if !st.Secrets[fd.Key].Set {
				configured = false
			}
		} else if strings.TrimSpace(st.Values[fd.Key]) == "" {
			configured = false
		}
	}
	status, next := "not_configured", "先点「配置」填写并保存必填字段"
	authorized := false
	if configured {
		authorized, status, next = connectorAuthState(def, st)
	}
	publicValues := make(map[string]string, len(st.Values))
	for k, v := range st.Values {
		if !connectorInternalValueKey(k) {
			publicValues[k] = v
		}
	}
	tools := connectorToolsFor(def.ID)
	if def.Custom {
		tools = customConnectorTools()
	}
	return connectorView{connectorDef: def, Enabled: st.Enabled && !def.comingSoon(), Configured: configured,
		Authorized: authorized, AuthorizationStatus: status, NextStep: next,
		Values: publicValues, Secrets: st.Secrets, Tools: tools}
}

func (s *connectorStore) views(all map[string]connectorState) []connectorView {
	out := []connectorView{}
	for _, def := range builtinConnectors {
		out = append(out, connectorViewOf(def, all[def.ID]))
	}
	if custom, e := s.customDefs(); e == nil {
		for _, def := range custom {
			out = append(out, connectorViewOf(def, all[def.ID]))
		}
	}
	return out
}

// secretMask 尾号掩码：只留最后 4 个字符，短密钥全掩。
func secretMask(v string) string {
	r := []rune(v)
	if len(r) <= 4 {
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

// validateFieldValue 按字段定义校验单个配置值（空串表示清除，恒合法）。
func validateFieldValue(fd connectorField, v string) bool {
	if v == "" {
		return true
	}
	if len(v) > 4096 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return false
	}
	switch fd.Type {
	case "email":
		addr, e := mail.ParseAddress(v)
		return e == nil && addr.Address == v && strings.Contains(v, "@")
	case "url":
		u, e := url.Parse(v)
		return e == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
	case "select":
		for _, o := range fd.Options {
			if v == o {
				return true
			}
		}
		return false
	}
	return utf8.ValidString(v)
}

func (s *connectorStore) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/connectors" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		var q connectorRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		// 真实网络/授权动作不持有连接器存储锁，避免阻塞目录查询。
		switch q.Action {
		case "oauth_device_start":
			s.handleOAuthDeviceStart(w, r.Context(), q)
			return
		case "oauth_device_poll":
			s.handleOAuthDevicePoll(w, r.Context(), q)
			return
		case "oauth_callback":
			s.handleOAuthCallback(w, r.Context(), q)
			return
		case "call_tool":
			s.handleCallTool(w, r.Context(), q)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		all, creds, e := s.readAll()
		if e != nil {
			http.Error(w, "connectors storage unavailable", 500)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		// fail 结构化报错：前端能直接把 reason/文案给用户看，不假装成功。
		fail := func(code int, reason, msg string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "reason": reason, "error": msg})
		}
		save := func(oldCreds map[string]map[string]string) bool {
			if e = s.persistConfigLocked(all, creds, oldCreds); e != nil {
				fail(500, "save_failed", "无法保存连接器状态或凭据："+e.Error())
				return false
			}
			return true
		}
		if q.Action == "list" {
			emit(map[string]any{"connectors": s.views(all)})
			return
		}
		def, ok, lerr := s.connectorDefByID(q.ID)
		if lerr != nil {
			fail(500, "storage_unavailable", "自定义连接器存储不可用："+lerr.Error())
			return
		}
		if !ok {
			http.Error(w, "connector not found", 404)
			return
		}
		st := all[def.ID]
		if st.Values == nil {
			st.Values = map[string]string{}
		}
		if st.Secrets == nil {
			st.Secrets = map[string]connectorSecretState{}
		}
		switch q.Action {
		case "toggle":
			want := !st.Enabled
			if q.Enabled != nil {
				want = *q.Enabled
			}
			if want && def.comingSoon() {
				fail(409, "coming_soon", def.AvailabilityNote)
				return
			}
			if want && !connectorViewOf(def, st).Configured {
				fail(409, "not_configured", "还没配置好，不能启用：先点「配置」填完必填项并保存。")
				return
			}
			st.Enabled = want
			all[def.ID] = st
			if save(cloneConnectorCreds(creds)) {
				emit(map[string]any{"connector": connectorViewOf(def, st)})
			}
		case "configure":
			oldCreds := cloneConnectorCreds(creds)
			next, secretUpdates, reason, msg := s.configureState(def, st, q.Values)
			if reason != "" {
				fail(400, reason, msg)
				return
			}
			if len(secretUpdates) > 0 {
				if creds[def.ID] == nil {
					creds[def.ID] = map[string]string{}
				}
				for k, v := range secretUpdates {
					if v == "" {
						delete(creds[def.ID], k)
					} else {
						creds[def.ID][k] = v
					}
				}
				if len(creds[def.ID]) == 0 {
					delete(creds, def.ID)
				}
			}
			st = next
			all[def.ID] = st
			if save(oldCreds) {
				emit(map[string]any{"connector": connectorViewOf(def, st)})
			}
		case "delete":
			if def.Custom {
				// 自定义连接器删除定义 + 状态 + 凭据（当前持 s.mu，使用 *Locked 辅助避免重入锁）。
				if e2 := s.removeCustomRecordsLocked(def.ID); e2 != nil {
					fail(500, "delete_failed", "删除自定义连接器失败："+e2.Error())
					return
				}
				oldCreds := cloneConnectorCreds(creds)
				delete(all, def.ID)
				delete(creds, def.ID)
				if save(oldCreds) {
					emit(map[string]any{"ok": true, "deleted": def.ID, "connectors": s.views(all)})
				}
				return
			}
			oldCreds := cloneConnectorCreds(creds)
			delete(all, def.ID)
			delete(creds, def.ID)
			if save(oldCreds) {
				emit(map[string]any{"ok": true, "deleted": def.ID, "connectors": s.views(all)})
			}
		case "authorize":
			s.authorize(def, st, emit, fail)
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}

// configureState applies validated field values to a connector state without
// touching disk. Empty string clears a field. Secret values are returned in
// secretUpdates for DPAPI storage; state only keeps set+mask.
func (s *connectorStore) configureState(def connectorDef, st connectorState, values map[string]string) (connectorState, map[string]string, string, string) {
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	secretUpdates := map[string]string{}
	fields := map[string]connectorField{}
	for _, fd := range def.Fields {
		fields[fd.Key] = fd
	}
	for k, v := range values {
		fd, known := fields[k]
		if !known {
			return st, nil, "unknown_field", fmt.Sprintf("连接器 %s 没有配置字段 %q", def.Name, k)
		}
		v = strings.TrimSpace(v)
		if !validateFieldValue(fd, v) {
			return st, nil, "invalid_value", fmt.Sprintf("字段「%s」的值不合法", fd.Label)
		}
		if fd.Secret {
			if v == "" {
				delete(st.Secrets, k)
				secretUpdates[k] = ""
			} else if def.comingSoon() {
				return st, nil, "coming_soon_secret",
					fmt.Sprintf("「%s」即将推出，暂不收集密钥：%s", def.Name, def.AvailabilityNote)
			} else {
				st.Secrets[k] = connectorSecretState{Set: true, Mask: secretMask(v)}
				secretUpdates[k] = v
			}
		} else if v == "" {
			delete(st.Values, k)
		} else {
			st.Values[k] = v
		}
	}
	for _, key := range []string{"token", "access_token", "refresh_token"} {
		if _, ok := secretUpdates[key]; ok {
			delete(st.Values, connectorTokenExpiresKey)
			delete(st.Values, connectorAuthSourceKey)
		}
	}
	return st, secretUpdates, "", ""
}

// authIntent constructs an OAuth authorize URL when enough configuration is
// present. It never claims an authorization was completed.
func (s *connectorStore) authIntent(def connectorDef, st connectorState) (authorizeURL, state, reason, msg string) {
	var stateBytes [16]byte
	if _, e := rand.Read(stateBytes[:]); e != nil {
		return "", "", "state_unavailable", "无法生成授权 state，请重试"
	}
	state = hex.EncodeToString(stateBytes[:])
	switch def.ID {
	case "github":
		clientID := strings.TrimSpace(st.Values["client_id"])
		if clientID == "" {
			clientID = strings.TrimSpace(s.env("YANBAN_GITHUB_OAUTH_CLIENT_ID"))
		}
		if clientID == "" {
			return "", "", "missing_client_id",
				"GitHub OAuth 未配置：请先在 GitHub 创建 OAuth App（启用 Device Flow），把 Client ID 填到连接器配置或环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID；在此之前可用 Token 兜底。"
		}
		u := "https://github.com/login/oauth/authorize?" + url.Values{
			"client_id": {clientID}, "scope": {"repo read:user"}, "state": {state},
		}.Encode()
		return u, state, "", ""
	case "tencent-docs":
		appID := strings.TrimSpace(st.Values["app_id"])
		if appID == "" {
			return "", "", "missing_app_id",
				"腾讯文档 OAuth 未配置：请先在腾讯开放平台创建应用并通过审核，把 AppID 填到连接器配置。"
		}
		authURL := strings.TrimSpace(st.Values["auth_url"])
		if authURL == "" {
			return "", "", "missing_auth_url",
				"腾讯文档授权端点未配置：请把开放平台下发的授权端点 URL 填到连接器配置后再授权。"
		}
		u, e := url.Parse(authURL)
		if e != nil || u.Host == "" {
			return "", "", "invalid_auth_url", "授权端点 URL 不合法，请检查连接器配置。"
		}
		qs := u.Query()
		qs.Set("client_id", appID)
		qs.Set("app_id", appID)
		qs.Set("response_type", "code")
		qs.Set("state", state)
		if redirect := strings.TrimSpace(st.Values["redirect_uri"]); redirect != "" {
			qs.Set("redirect_uri", redirect)
		}
		u.RawQuery = qs.Encode()
		return u.String(), state, "", ""
	default:
		return "", "", "no_oauth_flow",
			fmt.Sprintf("%s 使用 %s 方式接入，没有跳转授权页；请在连接器配置里填写所需字段后启用。", def.Name, def.AuthType)
	}
}

// authorize 构造授权跳转 URL；缺配置如实报错（409 + reason），不伪造已授权状态。
func (s *connectorStore) authorize(def connectorDef, st connectorState,
	emit func(any), fail func(int, string, string)) {
	u, state, reason, msg := s.authIntent(def, st)
	if reason != "" {
		status := 409
		if reason == "invalid_auth_url" {
			status = 400
		}
		fail(status, reason, msg)
		return
	}
	emit(map[string]any{"ok": true, "auth_type": "oauth", "authorize_url": u, "state": state,
		"next_step": "在浏览器完成授权后，把回调地址或 code+state 交给 oauth_callback 换取令牌；未完成前连接器保持 pending_authorization"})
	s.recordOAuthStateLocked(state, def.ID, strings.TrimSpace(st.Values["redirect_uri"]))
}

// snapshot returns all connector views using a locked read.
func (s *connectorStore) snapshot() ([]connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, _, e := s.readAll()
	if e != nil {
		return nil, e
	}
	return s.views(all), nil
}

// configure persists a configuration update for id and returns the new view.
func (s *connectorStore) configure(id string, values map[string]string) (connectorView, string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil {
		return connectorView{}, "storage_unavailable", "custom connector storage unavailable", lerr
	}
	if !ok {
		return connectorView{}, "not_found", "connector not found", errors.New("connector not found")
	}
	all, creds, e := s.readAll()
	if e != nil {
		return connectorView{}, "storage_unavailable", "connectors storage unavailable", e
	}
	st := all[def.ID]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	oldCreds := cloneConnectorCreds(creds)
	st, secretUpdates, reason, msg := s.configureState(def, st, values)
	if reason != "" {
		return connectorView{}, reason, msg, nil
	}
	if len(secretUpdates) > 0 {
		if creds[def.ID] == nil {
			creds[def.ID] = map[string]string{}
		}
		for k, v := range secretUpdates {
			if v == "" {
				delete(creds[def.ID], k)
			} else {
				creds[def.ID][k] = v
			}
		}
		if len(creds[def.ID]) == 0 {
			delete(creds, def.ID)
		}
	}
	all[def.ID] = st
	if e := s.persistConfigLocked(all, creds, oldCreds); e != nil {
		return connectorView{}, "save_failed", "could not save connectors state", e
	}
	return connectorViewOf(def, st), "", "", nil
}

// setEnabled persists the local enabled switch; enabling requires configured.
func (s *connectorStore) setEnabled(id string, want bool) (connectorView, string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil {
		return connectorView{}, "storage_unavailable", "custom connector storage unavailable", lerr
	}
	if !ok {
		return connectorView{}, "not_found", "connector not found", errors.New("connector not found")
	}
	all, creds, e := s.readAll()
	if e != nil {
		return connectorView{}, "storage_unavailable", "connectors storage unavailable", e
	}
	st := all[def.ID]
	if st.Values == nil {
		st.Values = map[string]string{}
	}
	if st.Secrets == nil {
		st.Secrets = map[string]connectorSecretState{}
	}
	if want && !connectorViewOf(def, st).Configured {
		return connectorView{}, "not_configured", "还没配置好，不能启用：先点「配置」填完必填项并保存。", nil
	}
	st.Enabled = want
	all[def.ID] = st
	if e := s.persistConfigLocked(all, creds, cloneConnectorCreds(creds)); e != nil {
		return connectorView{}, "save_failed", "could not save connectors state", e
	}
	return connectorViewOf(def, st), "", "", nil
}

// deleteState removes saved configuration and returns the fresh catalog.
func (s *connectorStore) deleteState(id string) ([]connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok, lerr := s.connectorDefByID(id); lerr != nil || !ok {
		if lerr != nil {
			return nil, lerr
		}
		return nil, errors.New("connector not found")
	}
	all, creds, e := s.readAll()
	if e != nil {
		return nil, e
	}
	oldCreds := cloneConnectorCreds(creds)
	if strings.HasPrefix(id, "custom-") {
		if e := s.removeCustomRecordsLocked(id); e != nil {
			return nil, e
		}
	}
	delete(all, id)
	delete(creds, id)
	if e := s.persistConfigLocked(all, creds, oldCreds); e != nil {
		return nil, e
	}
	return s.views(all), nil
}

// authInfo returns the current view and OAuth intent (if any) for id.
func (s *connectorStore) authInfo(id string) (connectorView, string, string, string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	def, ok, lerr := s.connectorDefByID(id)
	if lerr != nil {
		return connectorView{}, "", "", "storage_unavailable", "custom connector storage unavailable", lerr
	}
	if !ok {
		return connectorView{}, "", "", "not_found", "connector not found", errors.New("connector not found")
	}
	all, _, e := s.readAll()
	if e != nil {
		return connectorView{}, "", "", "storage_unavailable", "connectors storage unavailable", e
	}
	st := all[def.ID]
	view := connectorViewOf(def, st)
	if !view.Configured {
		return view, "", "", "not_configured", "先配置连接器必填字段并保存", nil
	}
	if view.Authorized {
		return view, "", "", "", "", nil
	}
	u, state, reason, msg := s.authIntent(def, st)
	if reason == "" && state != "" {
		s.recordOAuthStateLocked(state, def.ID, strings.TrimSpace(st.Values["redirect_uri"]))
	}
	return view, u, state, reason, msg, nil
}
