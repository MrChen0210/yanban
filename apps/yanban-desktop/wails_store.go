package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// settings 是设置页全部字段的落盘形状（task6-bridge 的 prefs 契约）。
// 此前 Go 版只有 appearance/font_scale/permission/ECC 六个字段，
// preferences_set 又没有映射，设置页大面积开关点了不落盘、重启即丢。
// 布尔字段用指针区分「旧存档/部分 PUT 没带」（nil = 默认值）与显式关闭。
type settings struct {
	Appearance string `json:"appearance"`
	FontScale  int    `json:"font_scale"`
	// BATCH16: 全局权限档（allow_all / ask / readonly）；旧文件缺失时按默认 allow_all 读取。
	Permission string `json:"permission"`
	// ECC 内置常驻规则开关（见 wails_ecc_rules.go）。
	ECCSecurity *bool `json:"ecc_security_review"`
	ECCLearning *bool `json:"ecc_continuous_learning"`
	ECCResearch *bool `json:"ecc_research_first"`

	Language        string `json:"language"`
	LinkOpen        string `json:"link_open"`
	FileOpen        string `json:"file_open"`
	LockRun         string `json:"lock_run"`
	ProxyMode       string `json:"proxy_mode"`
	ProxyURL        string `json:"proxy_url"`
	NotifySound     string `json:"notification_sound"`
	Accent          string `json:"accent"`
	CloseBehavior   string `json:"close_behavior"`
	PersStyle       string `json:"pers_style"`
	PersCall        string `json:"pers_call"`
	PersName        string `json:"pers_name"`
	PersInstruction string `json:"pers_instruction"`
	// 本地预测模型档位（2b/0.8b，Rust settings pers_local_model_tier）。
	PersLocalModelTier string `json:"pers_local_model_tier"`
	PersPersona        string `json:"pers_persona"`
	LongTermMemory     string `json:"long_term_memory"`
	Nickname           string `json:"nickname"`
	Email              string `json:"email"`
	FlowQueue          string `json:"flow_queue"`
	FlowDisplay        string `json:"flow_display"`
	RemotePluginVer    string `json:"remote_plugin_version"`

	PreventSleep    *bool `json:"prevent_sleep"`
	AutoStart       *bool `json:"auto_start"`
	AutoInstall     *bool `json:"auto_install_skills"`
	SkillAutoUpdate *bool `json:"skill_auto_update"`
	KitAutoUpdate   *bool `json:"kit_auto_update"`
	RecommendExpert *bool `json:"recommend_experts"`
	TimedTaskNotify *bool `json:"timed_task_notify"`
	PersHomeRec     *bool `json:"pers_home_recommend"`
	PersFollowRec   *bool `json:"pers_follow_recommend"`
	MemCloud        *bool `json:"mem_cloud"`
	MemLocal        *bool `json:"mem_local"`
	AgentEconomy    *bool `json:"agent_economy"`
	AgentControl    *bool `json:"agent_control"`
	AgentTeam       *bool `json:"agent_team"`
	AgentSearch     *bool `json:"agent_search"`
	FlowWelcome     *bool `json:"flow_welcome"`
	FlowFileDiff    *bool `json:"flow_file_diff"`
	BrowserPlugin   *bool `json:"browser_plugin"`
	BrowserRestore  *bool `json:"browser_restore_tabs"`
	DeviceRemote    *bool `json:"device_remote"`
	RemotePlugin    *bool `json:"remote_plugin"`

	AgentBlockedApps []string `json:"agent_blocked_apps"`
}

// boolDefaults 与 index.html wbGeneral 的出厂默认一致。
func (v *settings) boolFields() []struct {
	dst **bool
	def bool
} {
	return []struct {
		dst **bool
		def bool
	}{
		{&v.ECCSecurity, true}, {&v.ECCLearning, true}, {&v.ECCResearch, true},
		{&v.PreventSleep, true}, {&v.AutoStart, false}, {&v.AutoInstall, false},
		{&v.SkillAutoUpdate, true}, {&v.KitAutoUpdate, true}, {&v.RecommendExpert, true},
		{&v.TimedTaskNotify, true}, {&v.PersHomeRec, true}, {&v.PersFollowRec, true},
		{&v.MemCloud, true}, {&v.MemLocal, true}, {&v.AgentEconomy, true},
		{&v.AgentControl, true}, {&v.AgentTeam, true}, {&v.AgentSearch, true},
		{&v.FlowWelcome, true}, {&v.FlowFileDiff, false}, {&v.BrowserPlugin, true},
		{&v.BrowserRestore, true}, {&v.DeviceRemote, true}, {&v.RemotePlugin, true},
	}
}

// normalizeSettings 把缺失字段补成默认值，GET 永远返回完整明确的值，
// 设置页不用猜默认态；旧存档（只有六字段）读出来即补齐。
func normalizeSettings(v *settings) {
	if v.Appearance == "" {
		v.Appearance = "system"
	}
	if v.FontScale == 0 {
		v.FontScale = 3
	}
	if v.Permission == "" {
		v.Permission = permAllowAll
	}
	for _, f := range v.boolFields() {
		if *f.dst == nil {
			def := f.def
			*f.dst = &def
		}
	}
	defaults := []struct {
		dst *string
		def string
	}{
		{&v.Language, "zh-CN"}, {&v.LinkOpen, "smart"}, {&v.FileOpen, "one_type"},
		{&v.LockRun, "off"}, {&v.ProxyMode, "direct"}, {&v.NotifySound, "crisp"},
		{&v.Accent, "dai"}, {&v.CloseBehavior, "ask"}, {&v.PersStyle, "default"},
		{&v.PersName, "研伴"}, {&v.FlowQueue, "queue"}, {&v.FlowDisplay, "concise"},
		{&v.RemotePluginVer, "1.1.0.98"}, {&v.PersLocalModelTier, "2b"},
	}
	for _, d := range defaults {
		if *d.dst == "" {
			*d.dst = d.def
		}
	}
	if v.AgentBlockedApps == nil {
		v.AgentBlockedApps = []string{}
	}
}

// normalizeECC 保留旧入口（ECC 规则读取方在用）。
func normalizeECC(v *settings) { normalizeSettings(v) }

var settingsEnums = map[string]map[string]bool{
	"appearance":            {"light": true, "dark": true, "system": true},
	"language":              {"zh-CN": true, "en": true},
	"link_open":             {"smart": true, "browser": true, "in_app": true, "ask": true},
	"file_open":             {"one_type": true, "all": true, "none": true},
	"lock_run":              {"off": true, "allow": true},
	"proxy_mode":            {"direct": true, "system": true, "manual": true},
	"notification_sound":    {"off": true, "crisp": true, "soft": true, "bell": true},
	"accent":                {"dai": true, "lake": true, "pine": true, "crimson": true, "amber": true, "violet": true},
	"close_behavior":        {"ask": true, "tray": true, "quit": true},
	"pers_style":            {"default": true, "concise": true, "detailed": true, "lively": true, "rigorous": true},
	"flow_queue":            {"queue": true, "immediate": true},
	"flow_display":          {"concise": true, "detailed": true},
	"pers_local_model_tier": {"2b": true, "0.8b": true},
}

func valid(v settings) bool {
	enums := []struct{ key, val string }{
		{"appearance", v.Appearance}, {"language", v.Language}, {"link_open", v.LinkOpen},
		{"file_open", v.FileOpen}, {"lock_run", v.LockRun}, {"proxy_mode", v.ProxyMode},
		{"notification_sound", v.NotifySound}, {"accent", v.Accent},
		{"close_behavior", v.CloseBehavior}, {"pers_style", v.PersStyle},
		{"flow_queue", v.FlowQueue}, {"flow_display", v.FlowDisplay},
		{"pers_local_model_tier", v.PersLocalModelTier},
	}
	for _, e := range enums {
		if e.val != "" && !settingsEnums[e.key][e.val] {
			return false
		}
	}
	if v.FontScale < 0 || v.FontScale > 6 {
		return false
	}
	if v.Permission != "" {
		n, ok := normalizePermission(v.Permission)
		if !ok || n != v.Permission {
			return false
		}
	}
	texts := []struct {
		val string
		max int
	}{
		{v.ProxyURL, 512}, {v.PersCall, 60}, {v.PersName, 60}, {v.Nickname, 60},
		{v.Email, 120}, {v.RemotePluginVer, 40},
		{v.PersInstruction, 20000}, {v.PersPersona, 20000}, {v.LongTermMemory, 50000},
	}
	for _, t := range texts {
		if utf8.RuneCountInString(t.val) > t.max || strings.IndexFunc(t.val, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\t'
		}) >= 0 {
			return false
		}
	}
	if v.ProxyMode == "manual" && v.ProxyURL != "" &&
		!strings.HasPrefix(v.ProxyURL, "http://") && !strings.HasPrefix(v.ProxyURL, "https://") &&
		!strings.HasPrefix(v.ProxyURL, "socks5://") {
		return false
	}
	if len(v.AgentBlockedApps) > 200 {
		return false
	}
	for _, name := range v.AgentBlockedApps {
		if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 80 {
			return false
		}
	}
	return true
}

type preferences struct {
	path string
	mu   sync.Mutex
	// BATCH7: fail-closed 损坏拷贝备份标记。
	recoveredBackup bool
	recoveredFile   string
	backupErr       string
}

func (p *preferences) failCorrupt(primary error) error {
	p.recoveredBackup = false
	p.recoveredFile = ""
	p.backupErr = ""
	bp, be := durableBackupCorrupt(p.path, nil)
	if be != nil {
		p.backupErr = be.Error()
		return fmt.Errorf("%v；损坏文件备份失败：%v", primary, be)
	}
	p.recoveredBackup = true
	p.recoveredFile = bp
	return primary
}

func (p *preferences) recoveryStatus() map[string]any {
	out := map[string]any{"recovered_backup": p.recoveredBackup}
	if p.recoveredFile != "" {
		out["recovered_file"] = p.recoveredFile
	}
	if p.backupErr != "" {
		out["recovered_backup_error"] = p.backupErr
	}
	return out
}

func (p *preferences) read() (settings, error) {
	var v settings
	data, e := os.ReadFile(p.path)
	if errors.Is(e, os.ErrNotExist) {
		normalizeSettings(&v)
		return v, nil
	}
	if e != nil {
		return v, e
	}
	bad := errors.New("invalid settings data")
	if e = json.Unmarshal(data, &v); e != nil {
		return v, p.failCorrupt(bad)
	}
	if v.Permission != "" {
		if n, ok := normalizePermission(v.Permission); ok {
			v.Permission = n
		} else {
			return v, p.failCorrupt(bad)
		}
	}
	if !valid(v) {
		return v, p.failCorrupt(bad)
	}
	p.recoveredBackup = false
	p.recoveredFile = ""
	p.backupErr = ""
	normalizeSettings(&v)
	return v, nil
}
func (p *preferences) write(v settings) error {
	normalizeSettings(&v)
	return durableWriteJSON(p.path, v, 0600)
}

// permissionMode 返回当前全局权限档；文件缺失/旧格式默认 allow_all，配置损坏时 fail-closed 为只读。
func (p *preferences) permissionMode() (string, error) {
	if p == nil {
		return permAllowAll, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v, e := p.read()
	if e != nil {
		return permReadonly, e
	}
	n, ok := normalizePermission(v.Permission)
	if !ok {
		return permReadonly, errors.New("invalid permission")
	}
	return n, nil
}

// setPermission 只修改 permission 字段并原子持久化，不动其他设置。
func (p *preferences) setPermission(mode string) (string, error) {
	n, ok := normalizePermission(mode)
	if !ok {
		return "", errors.New("invalid permission")
	}
	if p == nil {
		return n, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	v, e := p.read()
	if e != nil {
		return "", e
	}
	v.Permission = n
	if e := p.write(v); e != nil {
		return "", e
	}
	return n, nil
}

// settingsPatch 是 PUT 的部分合并形状：指针字段区分「没带」与「带了零值」，
// 旧前端只提交 appearance/font_scale 时其余设置原样保留，不被冲掉。
type settingsPatch struct {
	Appearance         *string   `json:"appearance"`
	FontScale          *int      `json:"font_scale"`
	Permission         *string   `json:"permission"`
	PermissionMode     *string   `json:"permission_mode"`
	ECCSecurity        *bool     `json:"ecc_security_review"`
	ECCLearning        *bool     `json:"ecc_continuous_learning"`
	ECCResearch        *bool     `json:"ecc_research_first"`
	Language           *string   `json:"language"`
	LinkOpen           *string   `json:"link_open"`
	FileOpen           *string   `json:"file_open"`
	LockRun            *string   `json:"lock_run"`
	ProxyMode          *string   `json:"proxy_mode"`
	ProxyURL           *string   `json:"proxy_url"`
	NotifySound        *string   `json:"notification_sound"`
	Accent             *string   `json:"accent"`
	CloseBehavior      *string   `json:"close_behavior"`
	PersStyle          *string   `json:"pers_style"`
	PersCall           *string   `json:"pers_call"`
	PersName           *string   `json:"pers_name"`
	PersInstruction    *string   `json:"pers_instruction"`
	PersLocalModelTier *string   `json:"pers_local_model_tier"`
	PersPersona        *string   `json:"pers_persona"`
	LongTermMemory     *string   `json:"long_term_memory"`
	Nickname           *string   `json:"nickname"`
	Email              *string   `json:"email"`
	FlowQueue          *string   `json:"flow_queue"`
	FlowDisplay        *string   `json:"flow_display"`
	RemotePluginVer    *string   `json:"remote_plugin_version"`
	PreventSleep       *bool     `json:"prevent_sleep"`
	AutoStart          *bool     `json:"auto_start"`
	AutoInstall        *bool     `json:"auto_install_skills"`
	SkillAutoUpdate    *bool     `json:"skill_auto_update"`
	KitAutoUpdate      *bool     `json:"kit_auto_update"`
	RecommendExpert    *bool     `json:"recommend_experts"`
	TimedTaskNotify    *bool     `json:"timed_task_notify"`
	PersHomeRec        *bool     `json:"pers_home_recommend"`
	PersFollowRec      *bool     `json:"pers_follow_recommend"`
	MemCloud           *bool     `json:"mem_cloud"`
	MemLocal           *bool     `json:"mem_local"`
	AgentEconomy       *bool     `json:"agent_economy"`
	AgentControl       *bool     `json:"agent_control"`
	AgentTeam          *bool     `json:"agent_team"`
	AgentSearch        *bool     `json:"agent_search"`
	FlowWelcome        *bool     `json:"flow_welcome"`
	FlowFileDiff       *bool     `json:"flow_file_diff"`
	BrowserPlugin      *bool     `json:"browser_plugin"`
	BrowserRestore     *bool     `json:"browser_restore_tabs"`
	DeviceRemote       *bool     `json:"device_remote"`
	RemotePlugin       *bool     `json:"remote_plugin"`
	AgentBlocked       *[]string `json:"agent_blocked_apps"`
}

func (in *settingsPatch) apply(v *settings) error {
	strs := []struct {
		src *string
		dst *string
	}{
		{in.Appearance, &v.Appearance}, {in.Language, &v.Language}, {in.LinkOpen, &v.LinkOpen},
		{in.FileOpen, &v.FileOpen}, {in.LockRun, &v.LockRun}, {in.ProxyMode, &v.ProxyMode},
		{in.ProxyURL, &v.ProxyURL}, {in.NotifySound, &v.NotifySound}, {in.Accent, &v.Accent},
		{in.CloseBehavior, &v.CloseBehavior}, {in.PersStyle, &v.PersStyle},
		{in.PersCall, &v.PersCall}, {in.PersName, &v.PersName},
		{in.PersInstruction, &v.PersInstruction}, {in.PersPersona, &v.PersPersona},
		{in.LongTermMemory, &v.LongTermMemory}, {in.Nickname, &v.Nickname},
		{in.Email, &v.Email}, {in.FlowQueue, &v.FlowQueue}, {in.FlowDisplay, &v.FlowDisplay},
		{in.RemotePluginVer, &v.RemotePluginVer}, {in.PersLocalModelTier, &v.PersLocalModelTier},
	}
	for _, s := range strs {
		if s.src != nil {
			*s.dst = *s.src
		}
	}
	bools := []struct {
		src *bool
		dst **bool
	}{
		{in.ECCSecurity, &v.ECCSecurity}, {in.ECCLearning, &v.ECCLearning}, {in.ECCResearch, &v.ECCResearch},
		{in.PreventSleep, &v.PreventSleep}, {in.AutoStart, &v.AutoStart}, {in.AutoInstall, &v.AutoInstall},
		{in.SkillAutoUpdate, &v.SkillAutoUpdate}, {in.KitAutoUpdate, &v.KitAutoUpdate},
		{in.RecommendExpert, &v.RecommendExpert}, {in.TimedTaskNotify, &v.TimedTaskNotify},
		{in.PersHomeRec, &v.PersHomeRec}, {in.PersFollowRec, &v.PersFollowRec},
		{in.MemCloud, &v.MemCloud}, {in.MemLocal, &v.MemLocal},
		{in.AgentEconomy, &v.AgentEconomy}, {in.AgentControl, &v.AgentControl},
		{in.AgentTeam, &v.AgentTeam}, {in.AgentSearch, &v.AgentSearch},
		{in.FlowWelcome, &v.FlowWelcome}, {in.FlowFileDiff, &v.FlowFileDiff},
		{in.BrowserPlugin, &v.BrowserPlugin}, {in.BrowserRestore, &v.BrowserRestore},
		{in.DeviceRemote, &v.DeviceRemote}, {in.RemotePlugin, &v.RemotePlugin},
	}
	for _, b := range bools {
		if b.src != nil {
			val := *b.src
			*b.dst = &val
		}
	}
	if in.FontScale != nil {
		// 显式提交的 font_scale 须为 1–6 档；0 只允许出现在旧存档缺字段时
		// （read 路径 valid 放行、normalize 补默认 3），PUT 带 0 是非法值拒绝，
		// 不能被 normalize 静默改成默认档冒充保存成功。
		if *in.FontScale < 1 || *in.FontScale > 6 {
			return errors.New("invalid font_scale")
		}
		v.FontScale = *in.FontScale
	}
	permRaw := ""
	if in.Permission != nil && strings.TrimSpace(*in.Permission) != "" {
		permRaw = *in.Permission
	} else if in.PermissionMode != nil && strings.TrimSpace(*in.PermissionMode) != "" {
		permRaw = *in.PermissionMode
	}
	if strings.TrimSpace(permRaw) != "" {
		n, ok := normalizePermission(permRaw)
		if !ok {
			return errors.New("invalid permission")
		}
		v.Permission = n
	}
	if in.AgentBlocked != nil {
		v.AgentBlockedApps = append([]string{}, (*in.AgentBlocked)...)
	}
	return nil
}

func (p *preferences) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/permission" {
			w.Header().Set("Cache-Control", "no-store")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", 403)
				return
			}
			switch r.Method {
			case "GET":
				mode, e := p.permissionMode()
				if e != nil {
					presetRecoveryFail(w, "permission storage unavailable", p.recoveryStatus())
					return
				}
				emitChat(w, permissionView(mode))
			case "POST":
				media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if media != "application/json" {
					http.Error(w, "expected JSON", 415)
					return
				}
				defer r.Body.Close()
				var q struct {
					Permission     string `json:"permission"`
					Mode           string `json:"mode"`
					PermissionMode string `json:"permission_mode"`
				}
				d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
				d.DisallowUnknownFields()
				if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
					http.Error(w, "invalid request", 400)
					return
				}
				raw := strings.TrimSpace(q.Permission)
				if raw == "" {
					raw = strings.TrimSpace(q.Mode)
				}
				if raw == "" {
					raw = strings.TrimSpace(q.PermissionMode)
				}
				if _, ok := normalizePermission(raw); !ok {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(400)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": false, "error_code": "invalid_permission", "permission": raw,
						"message":   "权限档仅支持 allow_all（全部允许）、ask（操作前确认）、readonly（只读）",
						"next_step": "请重新选择权限档后重试",
					})
					return
				}
				mode, e := p.setPermission(raw)
				if e != nil {
					presetRecoveryFail(w, "permission storage unavailable", p.recoveryStatus())
					return
				}
				emitChat(w, permissionView(mode))
			default:
				w.Header().Set("Allow", "GET, POST")
				http.Error(w, "method not allowed", 405)
			}
			return
		}
		if r.URL.Path != "/migration/preferences" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		p.mu.Lock()
		defer p.mu.Unlock()
		var v settings
		var e error
		switch r.Method {
		case "GET":
			v, e = p.read()
		case "PUT":
			media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if media != "application/json" {
				http.Error(w, "expected JSON", 415)
				return
			}
			defer r.Body.Close()
			var in settingsPatch
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
			d.DisallowUnknownFields()
			if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid settings", 400)
				return
			}
			v, e = p.read()
			if e != nil {
				break
			}
			if e = in.apply(&v); e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			if !valid(v) {
				http.Error(w, "invalid settings", 400)
				return
			}
			e = p.write(v)
			if e == nil {
				normalizeSettings(&v)
			}
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", 405)
			return
		}
		if e != nil {
			presetRecoveryFail(w, "settings storage unavailable", p.recoveryStatus())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		// 同时返回 permission（持久字段）与 permission_mode（前端偏好读取别名）。
		_ = json.NewEncoder(w).Encode(struct {
			settings
			PermissionMode string `json:"permission_mode"`
		}{v, v.Permission})
	})
}
