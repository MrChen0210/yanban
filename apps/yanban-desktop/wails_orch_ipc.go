package main

// 编排服务：planner/model 执行装配、派发目标探测（CLI + 模型通道 +
// 项目分工 role 目标），经 ecosystem action 与 /migration/orchestration
// HTTP 面暴露。UI 接线：ui/orchestration.js / assistant-hub.js 走
// delegate_task；orchestration_* 经 ecosystem action 同名接通，
// 参数兼容 camelCase（runId 等）。
//
// 装配差异（如实标注）：
//   - 模型通道 = modelHub catalog（magpie:/preset:/compatible），
//     channel_id 即 catalog 模型 ID；执行复用 delegation.executeModel
//     （含隐私脱敏/还原与用量），planner 选通道规则对齐 Rust
//     （magpie deepseek 优先）；
//   - CLI 目标跟 Go 现行目录（codex/claude/antigravity，opencode
//     入口已删，执行层仍支持）；codex 有 Magpie 模型时 provider
//     override=magpie 且可用（对齐 Rust）；CLI 环境走 cliManager
//     隔离授权目录（不挤本机登录）；
//   - role 目标读 projectRoleStore（task20.db），可用性按 catalog
//     真实存在判定；
//   - 写文件权限门：allow_all 放行、readonly 拒绝、ask 拒绝并说明
//     （整单 create 已在 ecosystem action 层按 ask 挂起审批）。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

// orchService 是 ecosystemService 上的编排装配（懒构造，hub 在 main
// 装配后才注入 delegation）。
type orchService struct {
	eco   *ecosystemService
	roles *projectRoleStore

	mu  sync.Mutex
	sup *orchSupervisor
}

func (s *ecosystemService) orch() *orchService {
	s.orchMu.Lock()
	defer s.orchMu.Unlock()
	if s.orchSvc == nil {
		s.orchSvc = &orchService{eco: s, roles: s.orchRoles}
	}
	if s.orchSvc.roles == nil {
		s.orchSvc.roles = s.orchRoles
	}
	return s.orchSvc
}

func (o *orchService) supervisor() *orchSupervisor {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sup == nil {
		dir := filepath.Dir(o.eco.path)
		sup := newOrchSupervisor(filepath.Join(dir, "orchestration"),
			o.planGoal, o.runModelAgent, o.writeGate)
		sup.experts = func() []orchExpertCandidate {
			return orchExpertCandidatesFromStore(o.eco.experts)
		}
		sup.cliEnv = func(kind string) []string {
			if hub := o.hub(); hub != nil && hub.cli != nil {
				if _, ok := cliSpecByID(kind); ok {
					return hub.cli.isolatedEnv(kind)
				}
			}
			return nil
		}
		o.sup = sup
	}
	return o.sup
}

func (o *orchService) hub() *modelHub {
	if o.eco.delegation != nil {
		return o.eco.delegation.hub
	}
	return nil
}

// writeGate 对齐 PermissionGate.authorize 的 Go 落点。
func (o *orchService) writeGate(_ context.Context, taskKey, targetPath string, contentBytes int, workdir string) error {
	mode, _ := o.eco.resolvePermission("")
	switch mode {
	case permAllowAll:
		return nil
	case permReadonly:
		return errors.New("当前权限为只读，编排子任务写文件被拒绝；请将权限切换为「全部允许」后重试该子任务")
	default:
		return errors.New("当前权限为操作前确认，编排子任务写文件需主人批准；请将权限切换为「全部允许」后重试该子任务")
	}
}

// executeCatalogModel 经 delegation 派活层真调用已接通模型
// （脱敏/还原/用量都在那一层）。
func (o *orchService) executeCatalogModel(ctx context.Context, modelID, system, user, taskKey string) (string, error) {
	if o.eco.delegation == nil || o.hub() == nil {
		return "", errors.New("模型通道未接入，无法调用总控/内置智能体模型")
	}
	reply, err := o.eco.delegation.executeModel(ctx, nil, modelID, delegationModelInput{
		TaskID: taskKey, NodeID: taskKey, Model: modelID, Prompt: user,
		Messages: []delegationMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
	})
	if err != nil {
		return "", err
	}
	return reply.Text, nil
}

// planGoal 对齐 orchestration_ipc::plan_goal。
func (o *orchService) planGoal(ctx context.Context, goal string, targets []orchDispatchTarget) (orchPlannedRun, error) {
	hub := o.hub()
	if hub == nil {
		return orchPlannedRun{}, errors.New("没有可用的模型通道，无法调用总控模型拆解目标")
	}
	cat := hub.catalog(ctx, false)
	var candidates []catalogModel
	for _, m := range cat.Models {
		if m.Source == "cli" {
			continue
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		return orchPlannedRun{}, errors.New("没有可用的模型通道，无法调用总控模型拆解目标")
	}
	pick := candidates[0]
	found := false
	for _, m := range candidates {
		if strings.HasPrefix(m.ID, "magpie:") && strings.Contains(m.Model, "deepseek") {
			pick, found = m, true
			break
		}
	}
	if !found {
		for _, m := range candidates {
			if strings.HasPrefix(m.ID, "magpie:") {
				pick = m
				break
			}
		}
	}
	// 同通道内优先 deepseek-v4.1-flash（对齐 Rust model 选择）。
	for _, m := range candidates {
		if m.Provider == pick.Provider &&
			(strings.Contains(m.Model, "deepseek-v4.1-flash") || m.Model == "workbuddy/deepseek-v4.1-flash") {
			pick = m
			break
		}
	}
	var available []orchDispatchTarget
	for _, t := range targets {
		if t.Available {
			available = append(available, t)
		}
	}
	if len(available) == 0 {
		return orchPlannedRun{}, errors.New("没有可用派发目标（未识别到 CLI，也没有可用模型通道）")
	}
	var targetLines, roleLines []string
	for _, t := range available {
		targetLines = append(targetLines, fmt.Sprintf("- %s：%s（类型 %s，状态 %s）", t.ID, t.Name, t.Kind, t.Status))
		if strings.HasPrefix(t.ID, "role:") {
			channel, model := "", ""
			if t.ChannelID != nil {
				channel = *t.ChannelID
			}
			if t.Model != nil {
				model = *t.Model
			}
			roleLines = append(roleLines, fmt.Sprintf("- 项目分工 %s → %s（%s / %s）",
				strings.TrimPrefix(t.ID, "role:"), t.Name, channel, model))
		}
	}
	system := "你是研伴多智能体编排器的总控规划器。只输出一个 JSON 对象，不要 markdown 代码块，不要解释。\n" +
		"结构：{\"tasks\":[{\"id\":\"t1\",\"title\":\"简短标题\",\"instruction\":\"完整可执行的说明\",\"acceptance\":\"可验证的验收标准\",\"dependencies\":[],\"assignee\":\"目标 id\",\"expert_hint\":\"需要的专家角色关键词\"}]}。\n" +
		"硬性规则：\n" +
		"1) 只为实际改动的文件/模块建任务，不要创建分析、汇总、验收、lint 之类的额外任务；\n" +
		"2) 修改不同文件且互不依赖时 dependencies 必须为空，绝不能添加前置分析依赖；\n" +
		"3) 只有用户目标明确要求先后顺序时才使用 dependencies；\n" +
		"4) 任务数量按实际改动单元，最多 5 个；\n" +
		"5) assignee 必须从给定目标 id 中选择，优先把需要写文件/代码的任务派给已安装的 CLI 目标；\n" +
		"6) 所有 id 用 t1、t2 等小写字母数字组合；dependencies 只能引用已定义的任务；\n" +
		"7) 用户说「把某个文件改为某内容」时是修改该文件的内容，不是重命名文件；除非用户明确要求重命名。\n" +
		"8) 若配置了项目分工，任务角色与分工角色匹配时 assignee 必须选择对应的 role:<角色> 目标，不得改用其他模型。"
	user := fmt.Sprintf("目标：%s\n\n可用派发目标：\n%s\n%s\n\n请输出严格 JSON。", goal,
		strings.Join(targetLines, "\n"),
		func() string {
			if len(roleLines) == 0 {
				return ""
			}
			return "\n项目分工（优先按角色派发）：\n" + strings.Join(roleLines, "\n")
		}())
	text, err := o.executeCatalogModel(ctx, pick.ID, system, user, "orchestration-planner")
	if err != nil {
		return orchPlannedRun{}, err
	}
	jsonText, ok := orchExtractJSONObject(text)
	if !ok {
		return orchPlannedRun{}, fmt.Errorf("总控模型没有返回 JSON 任务计划：%s", orchSanitizeError(text))
	}
	var value struct {
		Tasks []struct {
			ID           string   `json:"id"`
			Title        string   `json:"title"`
			Instruction  string   `json:"instruction"`
			Acceptance   string   `json:"acceptance"`
			Dependencies []string `json:"dependencies"`
			Assignee     *string  `json:"assignee"`
			ExpertHint   string   `json:"expert_hint"`
		} `json:"tasks"`
	}
	if json.Unmarshal([]byte(jsonText), &value) != nil {
		return orchPlannedRun{}, errors.New("总控模型返回的 JSON 无法解析")
	}
	if value.Tasks == nil {
		return orchPlannedRun{}, errors.New("总控模型返回的 JSON 缺少 tasks 数组")
	}
	tasks := make([]orchPlannedTask, 0, len(value.Tasks))
	for _, item := range value.Tasks {
		assignee := ""
		if item.Assignee != nil {
			assignee = *item.Assignee
		} else if len(available) > 0 {
			assignee = available[0].ID
		}
		deps := item.Dependencies
		if deps == nil {
			deps = []string{}
		}
		tasks = append(tasks, orchPlannedTask{
			ID: strings.TrimSpace(item.ID), Title: strings.TrimSpace(item.Title),
			Instruction:  strings.TrimSpace(item.Instruction),
			Acceptance:   strings.TrimSpace(item.Acceptance),
			Dependencies: deps, Assignee: assignee, ExpertHint: item.ExpertHint,
		})
	}
	provider := pick.Provider
	if provider == "" {
		provider = pick.ID
	}
	return orchPlannedRun{
		Tasks:   tasks,
		Planner: orchPlannerInfo{ChannelID: pick.ID, Model: pick.Model, Provider: provider},
	}, nil
}

// runModelAgent 对齐 orchestration_ipc::run_model_agent（系统提示逐字）。
func (o *orchService) runModelAgent(ctx context.Context, req orchModelAgentRequest) (string, error) {
	system := "你是研伴内置编码智能体。你在一个独立工作目录中执行一个子任务。" +
		"只输出一个 JSON 对象，不要 markdown 代码块，不要解释。结构：" +
		"{\"files\":[{\"path\":\"相对工作目录的路径\",\"content\":\"完整文件内容\"}],\"summary\":\"实际改动说明\"}。" +
		"要求：只修改完成子任务所需的文件；路径必须是相对路径且不能包含 ..；content 必须是完整文件内容，换行和引号必须按 JSON 规则转义。" +
		"如果子任务明确要求创建或修改文件（例如 .md/.txt/代码文件），files 必须至少包含一项且内容完整；纯信息/核对任务 files 可以为空数组。"
	user := fmt.Sprintf("工作目录：%s\n\n子任务要求：\n%s\n\n请只输出严格 JSON；需要创建文件时把完整文件内容放进 files。", req.Workdir, req.Prompt)
	return o.executeCatalogModel(ctx, req.ChannelID, system, user, req.TaskKey)
}

// buildTargets 对齐 build_targets：CLI 目标在前（codex/claude/
// opencode/antigravity 序），模型目标在后。
func (o *orchService) buildTargets(ctx context.Context) []orchDispatchTarget {
	hub := o.hub()
	var modelTargets []orchDispatchTarget
	if hub != nil {
		cat := hub.catalog(ctx, false)
		for _, m := range cat.Models {
			if m.Source == "cli" {
				continue
			}
			name := m.Name
			if name == "" {
				name = m.Model
			}
			channelID, model := m.ID, m.Model
			var effort *string
			if m.DefaultEffort != "" {
				e := m.DefaultEffort
				effort = &e
			}
			modelTargets = append(modelTargets, orchDispatchTarget{
				ID: "model:" + m.ID + ":" + m.Model, Kind: "model",
				Name:      fmt.Sprintf("内置智能体 · %s / %s", m.ProviderName, name),
				Available: true, Status: "available",
				Detail:    fmt.Sprintf("通道 %s 已连接，模型 %s 可用", m.ID, m.Model),
				ChannelID: &channelID, Model: &model, ReasoningEffort: effort,
			})
		}
	}
	var magpieModel *orchDispatchTarget
	for i := range modelTargets {
		if modelTargets[i].Model != nil && strings.Contains(*modelTargets[i].Model, "codearts/") {
			magpieModel = &modelTargets[i]
			break
		}
	}
	if magpieModel == nil {
		for i := range modelTargets {
			if modelTargets[i].ChannelID != nil && strings.HasPrefix(*modelTargets[i].ChannelID, "magpie:") {
				magpieModel = &modelTargets[i]
				break
			}
		}
	}
	var cliTargets []orchDispatchTarget
	if hub != nil && hub.cli != nil {
		for _, row := range hub.cli.list(ctx, false) {
			spec, _ := cliSpecByID(row.ID)
			exePath, lookErr := hub.cli.resolvePath(spec)
			installed := row.Installed && lookErr == nil && exePath != ""
			var model *string
			if row.ID == "codex" && magpieModel != nil {
				model = magpieModel.Model
			} else if len(row.Models) > 0 {
				m := row.Models[0].ID
				model = &m
			}
			var providerOverride *string
			if row.ID == "codex" && magpieModel != nil {
				p := "magpie"
				providerOverride = &p
			}
			available := installed && (providerOverride != nil || row.Usable)
			detail := ""
			switch {
			case available && providerOverride != nil:
				detail = fmt.Sprintf("CLI 已安装；使用 Magpie 网关模型 %s", *model)
			case available && row.Version != "":
				detail = fmt.Sprintf("CLI 已安装（%s）", row.Version)
			case available:
				detail = "CLI 已安装"
			case !installed:
				detail = "未安装"
			default:
				detail = fmt.Sprintf("%s：%s", row.Login, row.Detail)
			}
			status := row.Login
			if available {
				status = "available"
			}
			var executable *string
			if installed {
				executable = &exePath
			}
			var channelID *string
			if len(row.Models) > 0 {
				c := "cli:" + row.ID + ":" + row.Models[0].ID
				channelID = &c
			}
			cliTargets = append(cliTargets, orchDispatchTarget{
				ID: row.ID, Kind: row.ID, Name: row.Name, Available: available,
				Status: status, Detail: detail, Executable: executable,
				ChannelID: channelID, Model: model, ProviderOverride: providerOverride,
			})
		}
	}
	order := map[string]int{"codex": 0, "claude": 1, "opencode": 2, "antigravity": 3}
	sort.SliceStable(cliTargets, func(i, j int) bool {
		oi, oki := order[cliTargets[i].Kind]
		oj, okj := order[cliTargets[j].Kind]
		if !oki {
			oi = 4
		}
		if !okj {
			oj = 4
		}
		return oi < oj
	})
	return append(cliTargets, modelTargets...)
}

// buildRoleTargets 对齐 build_role_targets（项目分工 → role:<角色>）。
func (o *orchService) buildRoleTargets(ctx context.Context, projectID string) []orchDispatchTarget {
	if o.roles == nil {
		return nil
	}
	roles, err := o.roles.listRoles(projectID)
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	if hub := o.hub(); hub != nil {
		for _, m := range hub.catalog(ctx, false).Models {
			known[m.ID] = true
		}
	}
	out := make([]orchDispatchTarget, 0, len(roles))
	for _, role := range roles {
		channelID := roleChatModelID(role.Provider, role.ModelID)
		available := known[channelID]
		status := "unavailable"
		detail := fmt.Sprintf("角色 %s → 通道 %s / 模型 %s", role.Role, role.Provider, role.ModelID)
		if available {
			status = "available"
		} else {
			detail += "（该通道/模型当前不可用）"
		}
		model := role.ModelID
		out = append(out, orchDispatchTarget{
			ID: "role:" + role.Role, Kind: "model",
			Name: "项目分工 · " + role.Role, Available: available, Status: status,
			Detail: detail, ChannelID: &channelID, Model: &model,
		})
	}
	return out
}

// --- 命令面（ecosystem action + HTTP 共用） ---

type orchActionInput struct {
	Goal            string `json:"goal"`
	ProjectDir      string `json:"project_dir"`
	ProjectDirCamel string `json:"projectDir"`
	ProjectID       string `json:"project_id"`
	ProjectIDCamel  string `json:"projectId"`
	RunID           uint64 `json:"run_id"`
	RunIDCamel      uint64 `json:"runId"`
	TaskID          string `json:"task_id"`
	TaskIDCamel     string `json:"taskId"`
	TargetID        string `json:"target_id"`
	TargetIDCamel   string `json:"targetId"`
}

func (in *orchActionInput) normalize() {
	if in.ProjectDir == "" {
		in.ProjectDir = in.ProjectDirCamel
	}
	if in.ProjectID == "" {
		in.ProjectID = in.ProjectIDCamel
	}
	if in.RunID == 0 {
		in.RunID = in.RunIDCamel
	}
	if in.TaskID == "" {
		in.TaskID = in.TaskIDCamel
	}
	if in.TargetID == "" {
		in.TargetID = in.TargetIDCamel
	}
}

// actionOrchestration 分发 orchestration_* 命令（+ manager 的
// task_output/resume）。
func (s *ecosystemService) actionOrchestration(name string, raw json.RawMessage) (any, bool, error) {
	var in orchActionInput
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, true, errors.New("invalid orchestration arguments")
		}
	}
	in.normalize()
	o := s.orch()
	sup := o.supervisor()
	ctx := context.Background()
	switch name {
	case "orchestration_agents":
		return map[string]any{
			"targets": o.buildTargets(ctx), "checked_at_ms": orchNowMs(),
		}, true, nil
	case "orchestration_run_create":
		targets := o.buildTargets(ctx)
		if strings.TrimSpace(in.ProjectID) != "" {
			targets = append(targets, o.buildRoleTargets(ctx, in.ProjectID)...)
		}
		project := strings.TrimSpace(in.ProjectDir)
		if project == "" {
			if cwd, err := os.Getwd(); err == nil {
				project = cwd
			}
		}
		mode, _ := s.resolvePermission("")
		run, err := sup.createRun(ctx, in.Goal, project, targets, orchPermissionModeKey(mode))
		if err != nil {
			return nil, true, err
		}
		return run, true, nil
	case "orchestration_run_get":
		run, err := sup.getRun(in.RunID)
		if err != nil {
			return nil, true, err
		}
		return run, true, nil
	case "orchestration_run_list":
		return sup.listRuns(), true, nil
	case "orchestration_task_retry":
		run, err := sup.retryTask(in.RunID, in.TaskID)
		if err != nil {
			return nil, true, err
		}
		return run, true, nil
	case "orchestration_task_reassign":
		targets := o.buildTargets(ctx)
		var target *orchDispatchTarget
		for i := range targets {
			if targets[i].ID == in.TargetID {
				target = &targets[i]
				break
			}
		}
		if target == nil {
			for i := range targets {
				if targets[i].Kind == in.TargetID {
					target = &targets[i]
					break
				}
			}
		}
		if target == nil {
			target = &orchDispatchTarget{
				ID: in.TargetID, Kind: in.TargetID, Name: in.TargetID,
				Available: false, Status: "not_found", Detail: "未找到该智能体/模型",
			}
		}
		run, err := sup.reassignTask(in.RunID, in.TaskID, *target)
		if err != nil {
			return nil, true, err
		}
		return run, true, nil
	case "orchestration_task_kill":
		if err := sup.killTask(in.RunID, in.TaskID); err != nil {
			return nil, true, err
		}
		return map[string]any{"ok": true}, true, nil
	case "orchestration_task_output":
		out, err := sup.taskOutput(in.RunID, in.TaskID)
		if err != nil {
			return nil, true, err
		}
		return out, true, nil
	case "orchestration_run_resume":
		run, err := sup.resumeRun(in.RunID)
		if err != nil {
			return nil, true, err
		}
		return run, true, nil
	}
	return nil, false, nil
}

// orchMiddleware 服务 POST /migration/orchestration {action, ...}，
// 与 /migration/ecosystem 同风格；写类 action 经权限门。
func (s *ecosystemService) orchMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/orchestration" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", 405)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", 415)
			return
		}
		body, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if e != nil || !utf8.Valid(body) {
			http.Error(w, "invalid request", 400)
			return
		}
		var outer map[string]json.RawMessage
		if json.Unmarshal(body, &outer) != nil || outer == nil {
			http.Error(w, "invalid request", 400)
			return
		}
		var action string
		if raw, ok := outer["action"]; !ok || json.Unmarshal(raw, &action) != nil || strings.TrimSpace(action) == "" {
			http.Error(w, "action required", 400)
			return
		}
		delete(outer, "action")
		params := []byte("{}")
		if len(outer) > 0 {
			params, _ = json.Marshal(outer)
		}
		v, handled, e := s.action("desktop", strings.TrimSpace(action), params)
		if !handled {
			http.Error(w, "unknown orchestration action", 400)
			return
		}
		if e != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(400)
			emitChat(w, map[string]any{"ok": false, "error": e.Error()})
			return
		}
		emitChat(w, v)
	})
}
