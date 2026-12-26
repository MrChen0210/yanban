package main

// 连接器目录：内置连接器清单 + 配置落盘（原子写），重启保持。
// 现状（2026-12-26 主人反馈「功能也没用」后核实）：GitHub/腾讯文档/
// QQ 邮箱/CloudBase 四个连接器都没有真正接通数据调用（无工具执行、
// 无 OAuth 回调换 token、密钥无安全存储），标 availability=coming_soon
// （即将推出）：可以提前保存非密钥配置、可以真打开授权页，但不许启用、
// 不收集密钥、不显示「已连接」。
// 例外：REA 逆向分析（rea-reverse）已真接通——工具检测与 MCP stdio
// 握手在 wails_rea.go 实测通过，标 available；启用前须先确认合法用途。
// 某个连接器真接通时把 Availability 改为 available 并补真调用，再放开启用。
// 安全边界：密钥字段只存「是否已设置 + 尾号掩码」，明文既不落盘也不回传；
// coming_soon 期间直接拒绝接收密钥明文，免得用户白填一份被丢弃的凭据。
// 授权：能构造跳转 URL 的如实构造，缺配置（如 GitHub OAuth 缺 client_id）如实报错，不假装已授权。
import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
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
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	AuthType    string `json:"auth_type"` // oauth|token|none
	// Availability: available=已真接通可启用；coming_soon=即将推出，
	// 前端必须明标、后端拒绝启用与接收密钥，不装假连接。
	Availability     string           `json:"availability"`
	AvailabilityNote string           `json:"availability_note,omitempty"`
	Fields           []connectorField `json:"fields"`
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
	Enabled    bool                            `json:"enabled"`
	Configured bool                            `json:"configured"` // 必填字段是否齐全
	Values     map[string]string               `json:"values"`
	Secrets    map[string]connectorSecretState `json:"secrets"`
}

type connectorStore struct {
	path   string // connectors-state.json
	mu     sync.Mutex
	now    func() time.Time
	getenv func(string) string // 测试注入；nil 时用 os.Getenv
}

type connectorRequest struct {
	Action  string            `json:"action"` // list|toggle|configure|authorize
	ID      string            `json:"id"`
	Enabled *bool             `json:"enabled"` // toggle：缺省则翻转
	Values  map[string]string `json:"values"`  // configure：字段键->值，空串=清除
}

// builtinConnectors 内置连接器：点卡片直接进配置，能授权的跳授权页。
var builtinConnectors = []connectorDef{
	{ID: "github", Name: "GitHub", AuthType: "oauth", Availability: "coming_soon",
		AvailabilityNote: "即将推出：可以先填 Client ID 并打开 GitHub 授权页，但研伴尚未接通授权回调与仓库工具，授权后暂不能同步数据。",
		Description:      "仓库、Issue 与 Release：查看研伴更新源、同步源码与发布版本。优先 OAuth 授权，Token 作兜底。",
		Fields: []connectorField{
			{Key: "client_id", Label: "OAuth Client ID", Type: "text",
				Placeholder: "Iv1.xxxxxxxxxxxxxxxx",
				Help:        "在 GitHub 建 OAuth App（启用 Device Flow）后填入；也可由环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID 提供。未配置时授权会如实报错。"},
			{Key: "username", Label: "GitHub 用户名", Type: "text", Placeholder: "你的 GitHub 用户名"},
			{Key: "token", Label: "Personal Access Token（兜底）", Type: "password", Secret: true,
				Help: "即将推出，暂不收集：接通安全存储后再填写，现在填了也不会保存。"},
		}},
	{ID: "tencent-docs", Name: "腾讯文档", AuthType: "oauth", Availability: "coming_soon",
		AvailabilityNote: "即将推出：腾讯开放平台应用尚未申请审核通过，文档读取与编辑工具未接通；配好 AppID 与授权端点后可先打开授权页验证。",
		Description:      "腾讯文档在线文档与表格：读取、整理与导出。走腾讯开放平台 OAuth 授权，不填密钥。",
		Fields: []connectorField{
			{Key: "app_id", Label: "腾讯开放平台 AppID", Type: "text",
				Help: "在腾讯开放平台创建应用并通过审核后获得；未配置时授权会如实报错。"},
			{Key: "auth_url", Label: "授权端点 URL", Type: "url",
				Placeholder: "https://…",
				Help:        "开放平台应用审核通过后下发的授权端点；填好后授权动作按 app_id+state 构造跳转 URL。"},
			{Key: "redirect_uri", Label: "回调地址 Redirect URI", Type: "url",
				Placeholder: "https://…/callback"},
		}},
	{ID: "qq-mail", Name: "QQ 邮箱", AuthType: "token", Availability: "coming_soon",
		AvailabilityNote: "即将推出：授权码安全存储与 IMAP/SMTP 收发尚未接通，现在不要填写授权码，填了也不会保存。",
		Description:      "QQ 邮箱收发：验证码与版本更新通知等邮件往来。用授权码（非 QQ 密码）登录 IMAP/SMTP。",
		Fields: []connectorField{
			{Key: "email", Label: "邮箱地址", Type: "email", Required: true, Placeholder: "name@qq.com"},
			{Key: "auth_code", Label: "邮箱授权码", Type: "password", Required: true, Secret: true,
				Help: "即将推出，暂不收集：接通安全存储后再填 QQ 邮箱授权码（不是 QQ 密码）。"},
			{Key: "imap_host", Label: "IMAP 服务器", Type: "text", Placeholder: "imap.qq.com"},
			{Key: "smtp_host", Label: "SMTP 服务器", Type: "text", Placeholder: "smtp.qq.com"},
		}},
	{ID: "tencent-cloudbase", Name: "腾讯云 CloudBase", AuthType: "token", Availability: "coming_soon",
		AvailabilityNote: "即将推出：云函数/数据库调用尚未接通，可以先保存环境 ID 等非密钥配置；SecretKey 暂不收集，填了也不会保存。",
		Description:      "云开发环境：云函数、数据库与小程序后端（研伴微信登录/助理中继所在环境）。",
		Fields: []connectorField{
			{Key: "env_id", Label: "环境 ID", Type: "text", Required: true, Placeholder: "如 horizontal-louse"},
			{Key: "region", Label: "地域", Type: "select", Options: []string{"ap-shanghai", "ap-guangzhou", "ap-beijing", "ap-chengdu"},
				Help: "环境所在地域。"},
			{Key: "secret_id", Label: "SecretId", Type: "text", Required: true,
				Help: "腾讯云 API 密钥 ID（标识符，非密钥本体）。"},
			{Key: "secret_key", Label: "SecretKey", Type: "password", Required: true, Secret: true,
				Help: "即将推出，暂不收集：接通安全存储后再填写腾讯云 API 密钥。"},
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
	f, e := os.Open(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return empty, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 1024*1024+1))
	if e != nil {
		return nil, e
	}
	var all map[string]connectorState
	if len(data) > 1024*1024 || json.Unmarshal(data, &all) != nil || all == nil {
		return nil, errors.New("invalid connectors state")
	}
	for id, st := range all {
		def, ok := connectorByID(id)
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
			if fd, ok := known[k]; !ok || fd.Secret {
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
	dir := filepath.Dir(s.path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".connectors-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if e = enc.Encode(all); e == nil {
		e = f.Sync()
	}
	if c := f.Close(); e == nil {
		e = c
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), s.path)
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
	// 旧版本可能存过「已启用」：没真接通的连接器一律不回已启用，免得假状态复活。
	return connectorView{connectorDef: def, Enabled: st.Enabled && !def.comingSoon(),
		Configured: configured, Values: st.Values, Secrets: st.Secrets}
}

func (s *connectorStore) views(all map[string]connectorState) []connectorView {
	out := []connectorView{}
	for _, def := range builtinConnectors {
		out = append(out, connectorViewOf(def, all[def.ID]))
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
		s.mu.Lock()
		defer s.mu.Unlock()
		all, e := s.read()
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
		save := func() bool {
			if e = s.write(all); e != nil {
				http.Error(w, "could not save connectors state", 500)
				return false
			}
			return true
		}
		if q.Action == "list" {
			emit(map[string]any{"connectors": s.views(all)})
			return
		}
		def, ok := connectorByID(q.ID)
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
				// 没真接通就不许点出「已启用」：配置可以先存，启用等接通。
				fail(409, "coming_soon", def.AvailabilityNote)
				return
			}
			if want && !connectorViewOf(def, st).Configured {
				fail(409, "not_configured", "还没配置好，不能启用：先点「配置」填完必填项并保存。")
				return
			}
			st.Enabled = want
			all[def.ID] = st
			if save() {
				emit(map[string]any{"connector": connectorViewOf(def, st)})
			}
		case "configure":
			fields := map[string]connectorField{}
			for _, fd := range def.Fields {
				fields[fd.Key] = fd
			}
			for k, v := range q.Values {
				fd, known := fields[k]
				if !known {
					fail(400, "unknown_field", fmt.Sprintf("连接器 %s 没有配置字段 %q", def.Name, k))
					return
				}
				v = strings.TrimSpace(v)
				if !validateFieldValue(fd, v) {
					fail(400, "invalid_value", fmt.Sprintf("字段「%s」的值不合法", fd.Label))
					return
				}
				if fd.Secret {
					if v == "" {
						delete(st.Secrets, k)
					} else if def.comingSoon() {
						// 还没接通安全存储与真调用：不收密钥明文，
						// 免得用户以为填了就能用、其实被丢弃。
						fail(409, "coming_soon_secret",
							fmt.Sprintf("「%s」即将推出，暂不收集密钥：%s", def.Name, def.AvailabilityNote))
						return
					} else {
						// 明文到此为止：只落已设置+掩码。
						st.Secrets[k] = connectorSecretState{Set: true, Mask: secretMask(v)}
					}
				} else if v == "" {
					delete(st.Values, k)
				} else {
					st.Values[k] = v
				}
			}
			all[def.ID] = st
			if save() {
				emit(map[string]any{"connector": connectorViewOf(def, st)})
			}
		case "authorize":
			s.authorize(def, st, emit, fail)
		default:
			http.Error(w, fmt.Sprintf("unknown action %q", q.Action), 400)
		}
	})
}

// authorize 构造授权跳转 URL；缺配置如实报错（409 + reason），不伪造已授权状态。
func (s *connectorStore) authorize(def connectorDef, st connectorState,
	emit func(any), fail func(int, string, string)) {
	var stateBytes [16]byte
	if _, e := rand.Read(stateBytes[:]); e != nil {
		fail(500, "state_unavailable", "无法生成授权 state，请重试")
		return
	}
	state := hex.EncodeToString(stateBytes[:])
	switch def.ID {
	case "github":
		clientID := strings.TrimSpace(st.Values["client_id"])
		if clientID == "" {
			clientID = strings.TrimSpace(s.env("YANBAN_GITHUB_OAUTH_CLIENT_ID"))
		}
		if clientID == "" {
			fail(409, "missing_client_id",
				"GitHub OAuth 未配置：请先在 GitHub 创建 OAuth App（启用 Device Flow），把 Client ID 填到连接器配置或环境变量 YANBAN_GITHUB_OAUTH_CLIENT_ID；在此之前可用 Token 兜底。")
			return
		}
		u := "https://github.com/login/oauth/authorize?" + url.Values{
			"client_id": {clientID}, "scope": {"repo read:user"}, "state": {state},
		}.Encode()
		emit(map[string]any{"ok": true, "auth_type": "oauth", "authorize_url": u, "state": state,
			"availability": def.Availability, "note": def.AvailabilityNote})
	case "tencent-docs":
		appID := strings.TrimSpace(st.Values["app_id"])
		if appID == "" {
			fail(409, "missing_app_id",
				"腾讯文档 OAuth 未配置：请先在腾讯开放平台创建应用并通过审核，把 AppID 填到连接器配置。")
			return
		}
		authURL := strings.TrimSpace(st.Values["auth_url"])
		if authURL == "" {
			fail(409, "missing_auth_url",
				"腾讯文档授权端点未配置：请把开放平台下发的授权端点 URL 填到连接器配置后再授权。")
			return
		}
		u, e := url.Parse(authURL)
		if e != nil || u.Host == "" {
			fail(400, "invalid_auth_url", "授权端点 URL 不合法，请检查连接器配置。")
			return
		}
		qs := u.Query()
		qs.Set("app_id", appID)
		qs.Set("state", state)
		if redirect := strings.TrimSpace(st.Values["redirect_uri"]); redirect != "" {
			qs.Set("redirect_uri", redirect)
		}
		u.RawQuery = qs.Encode()
		emit(map[string]any{"ok": true, "auth_type": "oauth", "authorize_url": u.String(), "state": state,
			"availability": def.Availability, "note": def.AvailabilityNote})
	default:
		// token/none 型没有跳转授权：明确告诉前端走配置页填值。
		fail(409, "no_oauth_flow",
			fmt.Sprintf("%s 使用 %s 方式接入，没有跳转授权页；请在连接器配置里填写所需字段后启用。", def.Name, def.AuthType))
	}
}
