package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

func (d *miniQRDesktop) accountKey() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec, ok := d.saved()
	if !ok || rec.User == nil || rec.User.ID == "" || rec.Expiry <= time.Now().UnixMilli() {
		return "local"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(rec.User.ID)))
}

type botRequest struct {
	BotID            string `json:"bot_id"`
	TemplateID       string `json:"template_id"`
	Goal             string `json:"goal"`
	Role             string `json:"role"`
	Model            string `json:"model"`
	ModelName        string `json:"modelName"`
	ModelNameSnake   string `json:"model_name"`
	ProviderKey      string `json:"providerKey"`
	ProviderKeySnake string `json:"provider_key"`
	Effort           string `json:"effort"`
	Prompt           string `json:"prompt"`
	Soul             string `json:"soul"`
	Tone             int    `json:"tone"`
	// Bot 级绑定（camelCase 主字段，兼容 snake_case 别名）；指针用于区分“未提交”与显式清空。
	Skills             []string          `json:"skills"`
	ExpertType         *string           `json:"expertType"`
	ExpertID           *string           `json:"expertId"`
	ExpertName         *string           `json:"expertName"`
	ExpertPersona      *string           `json:"expertPersona"`
	ExpertTypeSnake    *string           `json:"expert_type"`
	ExpertIDSnake      *string           `json:"expert_id"`
	ExpertNameSnake    *string           `json:"expert_name"`
	ExpertPersonaSnake *string           `json:"expert_persona"`
	Manager            string            `json:"manager"`
	Permission         string            `json:"permission"`
	MaxTokens          int64             `json:"max_tokens"`
	MaxDispatches      int               `json:"max_dispatches"`
	RequestID          string            `json:"request_id"`
	RoleModels         map[string]string `json:"role_models"`
	// 执行策略与来源模板（Bot 工坊）：指针区分「未提交」与显式清空。
	Workdir     *string `json:"workdir"`
	Agent       *string `json:"agent"`
	TemplateRef *string `json:"templateId"`
}

func (q botRequest) modelName() string {
	if strings.TrimSpace(q.ModelName) != "" {
		return strings.TrimSpace(q.ModelName)
	}
	return strings.TrimSpace(q.ModelNameSnake)
}

func (q botRequest) providerKey() string {
	if strings.TrimSpace(q.ProviderKey) != "" {
		return strings.TrimSpace(q.ProviderKey)
	}
	return strings.TrimSpace(q.ProviderKeySnake)
}

func firstBotStringPtr(vals ...*string) (string, bool) {
	for _, v := range vals {
		if v != nil {
			return strings.TrimSpace(*v), true
		}
	}
	return "", false
}

func (q botRequest) expertTypeVal() (string, bool) {
	return firstBotStringPtr(q.ExpertType, q.ExpertTypeSnake)
}
func (q botRequest) expertIDVal() (string, bool) {
	return firstBotStringPtr(q.ExpertID, q.ExpertIDSnake)
}
func (q botRequest) expertNameVal() (string, bool) {
	return firstBotStringPtr(q.ExpertName, q.ExpertNameSnake)
}
func (q botRequest) expertPersonaVal() (string, bool) {
	return firstBotStringPtr(q.ExpertPersona, q.ExpertPersonaSnake)
}
func (q botRequest) hasExpertFields() bool {
	for _, fn := range []func() (string, bool){q.expertTypeVal, q.expertIDVal, q.expertNameVal, q.expertPersonaVal} {
		if _, ok := fn(); ok {
			return true
		}
	}
	return false
}

func normalizeBotSkills(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] || len([]rune(v)) > 80 {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) >= 64 {
			break
		}
	}
	return out
}

func normalizeBotExpertBinding(typ, id, name, persona string) (string, string, string, string) {
	typ = strings.ToLower(strings.TrimSpace(typ))
	id, name, persona = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(persona)
	if typ != "expert" && typ != "team" {
		return "", "", "", ""
	}
	if id == "" && name == "" {
		return "", "", "", ""
	}
	if len([]rune(id)) > 128 {
		id = string([]rune(id)[:128])
	}
	if len([]rune(name)) > 128 {
		name = string([]rune(name)[:128])
	}
	if typ == "team" {
		persona = ""
	} else if len([]rune(persona)) > 2000 {
		persona = string([]rune(persona)[:2000])
	}
	return typ, id, name, persona
}

type projectBot struct {
	ID            string   `json:"bot_id"`
	AliasID       string   `json:"id,omitempty"`
	Project       string   `json:"project_id"`
	Template      string   `json:"template_id"`
	Name          string   `json:"name"`
	Role          string   `json:"role"`
	Manager       string   `json:"manager"`
	Model         string   `json:"model"`
	ModelName     string   `json:"modelName,omitempty"`
	ProviderKey   string   `json:"providerKey,omitempty"`
	Effort        string   `json:"effort,omitempty"`
	Prompt        string   `json:"prompt,omitempty"`
	Soul          string   `json:"soul,omitempty"`
	Tone          int      `json:"tone,omitempty"`
	Skills        []string `json:"skills,omitempty"`
	ExpertType    string   `json:"expertType,omitempty"`
	ExpertID      string   `json:"expertId,omitempty"`
	ExpertName    string   `json:"expertName,omitempty"`
	ExpertPersona string   `json:"expertPersona,omitempty"`
	Goal          string   `json:"goal"`
	Source        string   `json:"source"`
	Permission    string   `json:"permission"`
	Workdir       string   `json:"workdir,omitempty"`
	Agent         string   `json:"agent,omitempty"`
	TemplateRef   string   `json:"templateId,omitempty"`
	MaxTokens     int64    `json:"max_tokens"`
	MaxDispatches int      `json:"max_dispatches"`
	Dispatched    int      `json:"dispatched"`
	Tokens        int64    `json:"provider_tokens"`
	UsageUnknown  bool     `json:"usage_unknown"`
	Status        string   `json:"status"`
	Output        string   `json:"output,omitempty"`
	Error         string   `json:"error,omitempty"`
	NeedsModel    bool     `json:"needs_model"`
	Acknowledged  []string `json:"acknowledged_unknown,omitempty"`
	ExplicitModel bool     `json:"explicit_model"`
	Requests      []string `json:"request_ids,omitempty"`
}

func publicProjectBot(b projectBot) projectBot {
	b.AliasID = b.ID
	if b.ModelName == "" && b.Model != "" {
		b.ModelName = projectBotShortModel(b.Model)
	}
	b.Permission = projectBotPermissionOut(b.Permission)
	return b
}

// projectBotPermissionOut 把内部权限档（allow_all/ask/readonly）映射回前端三态枚举
// readonly/confirm/full，避免前端 normalizeBotRecord 白名单把回读值兜底成 confirm。
func projectBotPermissionOut(v string) string {
	if n, ok := normalizePermission(v); ok {
		switch n {
		case permAllowAll:
			return "full"
		case permReadonly:
			return "readonly"
		default:
			return "confirm"
		}
	}
	if strings.TrimSpace(v) == "" {
		return "confirm"
	}
	return strings.TrimSpace(v)
}

func normalizeBotWorkdir(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsRune(v, 0) || len([]rune(v)) > 500 {
		return ""
	}
	return v
}

// normalizeBotAgent 返回 ""/builtin/claude/codex/antigravity；非法值返回 "invalid"。
func normalizeBotAgent(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		return ""
	case "builtin", "claude", "codex", "antigravity":
		return strings.ToLower(strings.TrimSpace(v))
	}
	return "invalid"
}

type projectBotFile struct {
	Bots     []projectBot                 `json:"bots"`
	Mappings map[string]map[string]string `json:"role_models"`
}
type projectBots struct {
	mu      sync.Mutex
	root    string
	eco     *ecosystemService
	account func() string
	active  map[string]bool
}

func newProjectBots(root string, eco *ecosystemService, account func() string) *projectBots {
	return &projectBots{root: root, eco: eco, account: account, active: map[string]bool{}}
}
func (b *projectBots) load(path string) (projectBotFile, error) {
	data, err := os.ReadFile(path)
	f := projectBotFile{Bots: []projectBot{}, Mappings: map[string]map[string]string{}}
	if os.IsNotExist(err) {
		return f, nil
	}
	if err != nil || len(data) > 32<<20 || json.Unmarshal(data, &f) != nil || f.Mappings == nil || f.Bots == nil {
		return f, errors.New("项目助理记录不可读")
	}
	for i := range f.Bots {
		bot := &f.Bots[i]
		bot.AliasID = bot.ID
		if bot.ModelName == "" && bot.Model != "" {
			bot.ModelName = projectBotShortModel(bot.Model)
		}
		if bot.Status == "running" && !b.active[bot.ID] {
			bot.Status = "interrupted"
			bot.Error = "上次运行中断，用量待核实"
			bot.UsageUnknown = true
		}
	}
	return f, nil
}
func saveBotFile(path string, f projectBotFile) error {
	data, err := json.Marshal(f)
	if err != nil || len(data) > 32<<20 {
		return errors.New("项目助理记录超限")
	}
	return durableAtomicWrite(path, data, 0600)
}

func (b *projectBots) serve(w http.ResponseWriter, r *http.Request, q projectRequest) {
	user := b.account()
	path := filepath.Join(b.root, "project-bots-"+user+".json")
	if q.TemplateID == "" {
		q.TemplateID = "default"
	}
	if !projectNameValid(q.TemplateID) {
		writeJSONError(w, 400, "invalid_template", "模板 ID 无效")
		return
	}
	models, err := b.eco.delegation.connectedModels(r.Context())
	if err != nil && q.Action != "bot_list" && q.Action != "bot_delete" {
		writeJSONError(w, 503, "models_unavailable", err.Error())
		return
	}
	if b.account() != user {
		writeJSONError(w, 409, "account_changed", "账号已变化")
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	f, err := b.load(path)
	if err != nil {
		writeJSONError(w, 500, "bot_storage_error", err.Error())
		return
	}
	mapping := f.Mappings[q.TemplateID]
	if mapping == nil {
		mapping = map[string]string{}
	}
	idx := -1
	var count int
	var spent int64
	for i, bot := range f.Bots {
		if bot.Project != q.ID {
			continue
		}
		count += bot.Dispatched
		spent += bot.Tokens
		if bot.ID == q.BotID {
			idx = i
		}
	}
	cfg, _ := b.eco.delegation.currentConfig(delegationTaskRequest{})
	if q.Action == "bot_dispatch" && (q.Goal != "" || q.Model != "" || q.Role != "" || q.Name != "" || q.Permission != "" || q.MaxTokens != 0 || q.MaxDispatches != 0 || q.Manager != "" || q.RoleModels != nil) {
		writeJSONError(w, 400, "invalid_request", "派活不能覆盖 Bot 设置，请先编辑")
		return
	}
	if q.MaxTokens == 0 {
		q.MaxTokens = cfg.MaxTokens
	}
	if q.MaxDispatches == 0 {
		q.MaxDispatches = cfg.MaxDispatches
	}
	if q.MaxTokens < 1 || q.MaxTokens > cfg.MaxTokens || q.MaxDispatches < 1 || q.MaxDispatches > cfg.MaxDispatches {
		writeJSONError(w, 400, "invalid_limit", "用量上限超出派活配置")
		return
	}
	// 未提交 permission 时新建默认只读；编辑沿用旧权限（见下方 bot_save 编辑分支）。
	perm := permReadonly
	if strings.TrimSpace(q.Permission) != "" {
		n, ok := normalizePermission(q.Permission)
		if !ok {
			writeJSONError(w, 400, "invalid_permission", "权限档无效")
			return
		}
		perm = n
	}
	respond := func() {
		count, spent = 0, 0
		for _, bot := range f.Bots {
			if bot.Project == q.ID {
				count += bot.Dispatched
				spent += bot.Tokens
			}
		}
		rows := []projectBot{}
		stale := []string{}
		for role, model := range mapping {
			if !models[model] {
				stale = append(stale, role)
			}
		}
		sort.Strings(stale)
		for _, bot := range f.Bots {
			if bot.Project == q.ID {
				bot.NeedsModel = !models[bot.Model]
				rows = append(rows, publicProjectBot(bot))
			}
		}
		emitChat(w, map[string]any{"ok": true, "account_key": user, "bots": rows, "template_id": q.TemplateID, "role_models": mapping, "reselect_roles": stale, "dispatched": count, "provider_tokens": spent, "limits": cfg})
	}
	save := func() bool {
		if b.account() != user {
			writeJSONError(w, 409, "account_changed", "账号已变化")
			return false
		}
		if err := saveBotFile(path, f); err != nil {
			writeJSONError(w, 500, "bot_storage_error", "无法保存项目助理状态")
			return false
		}
		return true
	}
	newBot := func(role, goal, source string) projectBot {
		id := delegationNewID()
		bot := projectBot{ID: id, AliasID: id, Project: q.ID, Template: q.TemplateID, Name: role, Role: role, Manager: q.Manager, Model: mapping[role], Goal: goal, Permission: perm, MaxTokens: q.MaxTokens, MaxDispatches: q.MaxDispatches, Source: source, Status: "ready"}
		bot.ModelName = q.modelName()
		if bot.ModelName == "" && bot.Model != "" {
			bot.ModelName = projectBotShortModel(bot.Model)
		}
		bot.ProviderKey = q.providerKey()
		bot.Effort = strings.ToLower(strings.TrimSpace(q.Effort))
		bot.Prompt = strings.TrimSpace(q.Prompt)
		bot.Soul = strings.TrimSpace(q.Soul)
		if bot.Soul == "" {
			bot.Soul = bot.Prompt
		}
		if bot.Prompt == "" {
			bot.Prompt = bot.Soul
		}
		bot.Tone = q.Tone
		if q.Skills != nil {
			bot.Skills = normalizeBotSkills(q.Skills)
		}
		et, _ := q.expertTypeVal()
		eid, _ := q.expertIDVal()
		en, _ := q.expertNameVal()
		ep, _ := q.expertPersonaVal()
		bot.ExpertType, bot.ExpertID, bot.ExpertName, bot.ExpertPersona = normalizeBotExpertBinding(et, eid, en, ep)
		if q.Workdir != nil {
			bot.Workdir = normalizeBotWorkdir(*q.Workdir)
		}
		if q.Agent != nil {
			bot.Agent = normalizeBotAgent(*q.Agent)
		}
		if q.TemplateRef != nil {
			if t := strings.TrimSpace(*q.TemplateRef); len([]rune(t)) <= 128 {
				bot.TemplateRef = t
			}
		}
		return bot
	}
	switch q.Action {
	case "bot_list":
		respond()
		return
	case "bot_confirm":
		if len(q.RoleModels) == 0 || len(q.RoleModels) > 64 {
			writeJSONError(w, 400, "invalid_mapping", "请确认角色与模型")
			return
		}
		for role, model := range q.RoleModels {
			if !projectNameValid(role) || !models[model] {
				writeJSONError(w, 409, "model_not_connected", "角色或模型无效，请重新选择")
				return
			}
		}
		mapping = q.RoleModels
		f.Mappings[q.TemplateID] = mapping
		for i := range f.Bots {
			x := &f.Bots[i]
			if x.Template == q.TemplateID && !x.ExplicitModel {
				if x.Status == "running" {
					writeJSONError(w, 409, "bot_busy", "运行中不能重新分配")
					return
				}
				x.Model = mapping[x.Role]
			}
		}
	case "bot_save", "bot_plan":
		if q.Agent != nil && normalizeBotAgent(*q.Agent) == "invalid" {
			writeJSONError(w, 400, "invalid_agent", "执行器仅支持 builtin/claude/codex/antigravity 或留空")
			return
		}
		if strings.TrimSpace(q.Goal) == "" {
			// 前端 Bot 池以职责/提示词为主，没有单独 goal 时用职责兜底。
			q.Goal = strings.TrimSpace(firstNonEmpty(q.Prompt, q.Soul, q.Role))
		}
		if strings.TrimSpace(q.Goal) == "" || len(q.Goal) > 10000 || len(q.Manager) > 160 {
			writeJSONError(w, 400, "invalid_goal", "请填写任务并检查管理者")
			return
		}
		if strings.TrimSpace(q.Model) == "" {
			q.Model = projectBotModelID("", q.providerKey(), q.modelName())
		}
		if q.Model != "" && !models[q.Model] {
			writeJSONError(w, 409, "model_not_connected", "请重选已接通模型")
			return
		}
		if q.Action == "bot_plan" {
			// 按用户任务中的模块和验收目标建可编辑草案，不把创建计作已执行。
			drafts := splitProjectGoal(q.Goal)
			if q.TemplateID == "dev-team" {
				drafts = [][2]string{{"协调者", "拆解目标与集成交付要求：" + q.Goal}, {"前端", "设计并说明界面与交互实现：" + q.Goal}, {"后端", "设计接口和数据逻辑：" + q.Goal}, {"测试验收", "独立核查需求与验收依据，列出未验项：" + q.Goal}}
			}
			if len(drafts) > 64 {
				writeJSONError(w, 400, "invalid_goal", "拆分任务过多")
				return
			}
			for _, draft := range drafts {
				bot := newBot(draft[0], draft[1], "auto")
				if bot.Model == "" {
					bot.Model = q.Model
				}
				f.Bots = append(f.Bots, bot)
			}
		} else {
			if !projectNameValid(q.Role) {
				writeJSONError(w, 400, "invalid_role", "请填写角色")
				return
			}
			bot := newBot(q.Role, q.Goal, "manual")
			bot.ExplicitModel = q.Model != ""
			if q.Model != "" {
				bot.Model = q.Model
			}
			if q.Name != "" {
				if !projectNameValid(q.Name) {
					writeJSONError(w, 400, "invalid_name", "名称无效")
					return
				}
				bot.Name = q.Name
			}
			if q.BotID == "" {
				f.Bots = append(f.Bots, bot)
			} else {
				if idx < 0 {
					writeJSONError(w, 404, "bot_not_found", "助理不存在")
					return
				}
				old := f.Bots[idx]
				if old.Status == "running" {
					writeJSONError(w, 409, "bot_busy", "助理运行中")
					return
				}
				if strings.TrimSpace(q.Model) == "" && old.Model != "" {
					bot.Model = old.Model
					bot.ExplicitModel = old.ExplicitModel
				}
				// 未随本次保存提交的新增配置字段沿用旧值，避免旧调用清空前端字段。
				if bot.ModelName == "" {
					bot.ModelName = old.ModelName
					if bot.ModelName == "" && bot.Model != "" {
						bot.ModelName = projectBotShortModel(bot.Model)
					}
				}
				if bot.ProviderKey == "" {
					bot.ProviderKey = old.ProviderKey
				}
				if bot.Effort == "" {
					bot.Effort = old.Effort
				}
				if bot.Prompt == "" {
					bot.Prompt = old.Prompt
				}
				if bot.Soul == "" {
					bot.Soul = old.Soul
				}
				if bot.Tone == 0 {
					bot.Tone = old.Tone
				}
				if bot.Manager == "" {
					bot.Manager = old.Manager
				}
				if strings.TrimSpace(q.Permission) == "" {
					bot.Permission = old.Permission
				}
				if q.Workdir == nil {
					bot.Workdir = old.Workdir
				}
				if q.Agent == nil {
					bot.Agent = old.Agent
				}
				if q.TemplateRef == nil {
					bot.TemplateRef = old.TemplateRef
				}
				// 技能：未提交（nil）沿用旧值；显式 [] 清空已存技能。
				if q.Skills == nil {
					bot.Skills = append([]string{}, old.Skills...)
				}
				// 专家绑定：任一专家字段提交即按合并结果整体重算，支持显式清空。
				if q.hasExpertFields() {
					et, eid, en, ep := old.ExpertType, old.ExpertID, old.ExpertName, old.ExpertPersona
					if v, ok := q.expertTypeVal(); ok {
						et = v
					}
					if v, ok := q.expertIDVal(); ok {
						eid = v
					}
					if v, ok := q.expertNameVal(); ok {
						en = v
					}
					if v, ok := q.expertPersonaVal(); ok {
						ep = v
					}
					bot.ExpertType, bot.ExpertID, bot.ExpertName, bot.ExpertPersona = normalizeBotExpertBinding(et, eid, en, ep)
				} else {
					bot.ExpertType, bot.ExpertID, bot.ExpertName, bot.ExpertPersona = old.ExpertType, old.ExpertID, old.ExpertName, old.ExpertPersona
				}
				bot.Acknowledged = old.Acknowledged
				bot.ID, bot.AliasID, bot.Source, bot.Tokens, bot.Dispatched, bot.Requests, bot.UsageUnknown = old.ID, old.ID, old.Source, old.Tokens, old.Dispatched, old.Requests, old.UsageUnknown
				f.Bots[idx] = bot
			}
		}
		if len(f.Bots) > 512 {
			writeJSONError(w, 409, "bot_limit", "助理数量已达上限")
			return
		}
	case "bot_delete":
		// 此前没有删除 action，建错的 bot 只能留着。运行中不删，
		// 避免派活账本与状态文件对不上；其余真删并落盘。
		if idx < 0 {
			writeJSONError(w, 404, "bot_not_found", "助理不存在")
			return
		}
		if f.Bots[idx].Status == "running" || b.active[f.Bots[idx].ID] {
			writeJSONError(w, 409, "bot_busy", "助理运行中，先等它跑完再删除")
			return
		}
		f.Bots = append(f.Bots[:idx], f.Bots[idx+1:]...)
	case "bot_ack_usage":
		if idx < 0 {
			writeJSONError(w, 404, "bot_not_found", "助理不存在")
			return
		}
		bot := &f.Bots[idx]
		if !bot.UsageUnknown || len(bot.Requests) == 0 || q.RequestID != bot.Requests[len(bot.Requests)-1] {
			writeJSONError(w, 409, "invalid_ack", "请核对最后一笔未知用量请求")
			return
		}
		// 只解除下一次派发的锁，不把未知用量改记为零或重置次数。
		bot.Acknowledged = append(bot.Acknowledged, q.RequestID)
		bot.UsageUnknown = false
	case "bot_dispatch":
		if idx < 0 {
			writeJSONError(w, 404, "bot_not_found", "助理不存在")
			return
		}
		bot := f.Bots[idx]
		if !projectNameValid(q.RequestID) {
			writeJSONError(w, 400, "invalid_request_id", "请提供唯一 request_id")
			return
		}
		for _, other := range f.Bots {
			if hasString(other.Requests, q.RequestID) {
				if other.ID != bot.ID {
					writeJSONError(w, 409, "request_id_conflict", "请求 ID 已用于其他助理")
					return
				}
				bot.NeedsModel = !models[bot.Model]
				emitChat(w, map[string]any{"ok": true, "bot": publicProjectBot(bot), "deduplicated": true})
				return
			}
		}
		if !models[bot.Model] {
			writeJSONError(w, 409, "model_not_connected", "已确认模型失效，请重新选择")
			return
		}
		global, _ := b.eco.globalPermission()
		botPerm, _ := normalizePermission(bot.Permission)
		if strings.HasPrefix(bot.Model, "cli:") && !strings.HasPrefix(bot.Model, "cli:codex:") && (global != permAllowAll || botPerm != permAllowAll) {
			writeJSONError(w, 403, "permission_denied", "当前权限不允许启动无法强制只读的 CLI")
			return
		}
		for _, other := range f.Bots {
			if other.Project == q.ID && other.Status == "running" {
				writeJSONError(w, 409, "bot_busy", "项目已有助理运行中")
				return
			}
		}
		if count >= cfg.MaxDispatches || spent >= cfg.MaxTokens || bot.Dispatched >= bot.MaxDispatches || bot.Tokens >= bot.MaxTokens || bot.UsageUnknown {
			writeJSONError(w, 409, "usage_limit", "已达上限或上次用量未返回，请核查")
			return
		}
		bot.Status = "running"
		bot.Output = ""
		bot.Error = ""
		bot.Dispatched++
		count++
		bot.Requests = append(bot.Requests, q.RequestID)
		f.Bots[idx] = bot
		if !save() {
			return
		}
		b.active[bot.ID] = true
		go b.finish(path, user, bot, idx, spent, cfg)
		emitChat(w, map[string]any{"ok": true, "bot": publicProjectBot(bot), "deduplicated": false})
		return
	default:
		writeJSONError(w, 400, "invalid_action", "未知助理操作")
		return
	}
	if save() {
		respond()
	}
}

func (b *projectBots) finish(path, user string, bot projectBot, idx int, spent int64, cfg delegationConfig) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if b.account() != user {
					cancel()
					return
				}
			}
		}
	}()
	var reply delegationModelReply
	var err error
	if b.account() == user {
		reply, err = b.execute(ctx, bot)
	} else {
		err = context.Canceled
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	defer delete(b.active, bot.ID)
	f, readErr := b.load(path)
	if readErr != nil || idx >= len(f.Bots) || f.Bots[idx].ID != bot.ID {
		return
	}
	bot.Status = "completed"
	bot.Output = reply.Text
	if err != nil {
		bot.Status = "failed"
		bot.Error = err.Error()
	}
	if reply.UsageSource == "provider" {
		used := reply.InputTokens + reply.OutputTokens
		bot.Tokens += used
		if bot.Tokens > bot.MaxTokens || spent+used > cfg.MaxTokens {
			bot.Status = "failed"
			bot.Error = "usage_limit_exceeded"
		}
	} else {
		bot.UsageUnknown = true
	}
	if b.account() != user {
		bot.Status = "interrupted"
		bot.Output = ""
		bot.Error = "account_changed"
	}
	f.Bots[idx] = bot
	// 写入失败保留 running 日志，下次读取会识别为 interrupted，不会重新派发。
	_ = saveBotFile(path, f)
}
func (b *projectBots) execute(ctx context.Context, bot projectBot) (delegationModelReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	run := &delegationRun{TaskID: bot.ID}
	input := delegationModelInput{TaskID: bot.ID, NodeID: bot.ID, Model: bot.Model, Goal: bot.Goal, Prompt: bot.Goal,
		Permission: projectBotPermissionOut(bot.Permission), Workdir: bot.Workdir, Agent: bot.Agent,
		Messages: []delegationMessage{{Role: "system", Content: eccPromptPrefix(b.eco.prefs) + "你的职责是" + bot.Role + "。只输出可核查的文本结果，明确未完成的操作。"}, {Role: "user", Content: bot.Goal}}}
	reply, err := b.eco.delegation.executeModel(ctx, run, bot.Model, input)
	if err == nil && strings.TrimSpace(reply.Text) == "" {
		err = errors.New("模型未返回内容")
	}
	code := ""
	if err != nil {
		code = "model_error"
	}
	b.eco.delegation.recordDelegationUsage(run, bot.Model, bot.ID, reply, err == nil, code)
	return reply, err
}

func splitProjectGoal(goal string) [][2]string {
	rows := [][2]string{}
	for _, part := range strings.FieldsFunc(goal, func(r rune) bool { return strings.ContainsRune("；;\n", r) }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		role := "执行"
		switch {
		case strings.Contains(part, "前端") || strings.Contains(part, "界面"):
			role = "前端"
		case strings.Contains(part, "后端") || strings.Contains(part, "接口"):
			role = "后端"
		case strings.Contains(part, "研究") || strings.Contains(part, "文献"):
			role = "研究"
		case strings.Contains(part, "数据"):
			role = "数据分析"
		case strings.Contains(part, "测试"):
			role = "测试"
		}
		rows = append(rows, [2]string{role, part})
	}
	if len(rows) < 2 {
		rows = [][2]string{{"规划", "明确需求与可验证目标：" + goal}, {"执行", goal}}
	}
	return append(rows, [2]string{"验收", "独立列出验收标准和待验证项，不得假称已验收：" + goal})
}
