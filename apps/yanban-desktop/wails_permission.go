package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
)

// BATCH16: 全局权限档（与前端权限胶囊一致）：全部允许 / 操作前确认 / 只读。
// 任务级权限（小程序任务或任务执行作用域）优先于全局权限；未设置时默认 allow_all，
// 与既有前端默认「完全访问/全部允许」一致。隐私脱敏始终强制开启，不受权限档影响。
const (
	permAllowAll = "allow_all"
	permAsk      = "ask"
	permReadonly = "readonly"
)

type permissionModeInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

func permissionModes() []permissionModeInfo {
	return []permissionModeInfo{
		{ID: permAllowAll, Label: "全部允许", Description: "读类和写类工具/连接器/文件写入/命令执行均直接执行", Default: true},
		{ID: permAsk, Label: "操作前确认", Description: "读类操作直接放行；写类操作挂起等待主人批准，拒绝或超时不执行", Default: false},
		{ID: permReadonly, Label: "只读", Description: "只允许读类操作；写类工具/连接器/文件写入/命令执行直接拒绝", Default: false},
	}
}

// normalizePermission 兼容三档新取值与旧版前端取值：
// full_access/auto/session -> allow_all；supervised/accept_edits -> ask；read_only/read -> readonly。
func normalizePermission(v string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case permAllowAll, "allowall", "allow-all", "all", "full_access", "full-access", "full", "auto", "session":
		return permAllowAll, true
	case permAsk, "confirm", "supervised", "accept_edits", "confirm_before_write":
		return permAsk, true
	case permReadonly, "read_only", "read-only", "read":
		return permReadonly, true
	}
	return "", false
}

func permissionLabel(v string) string {
	for _, m := range permissionModes() {
		if m.ID == v {
			return m.Label
		}
	}
	return "全部允许"
}

func permissionView(mode string) map[string]any {
	return map[string]any{
		"ok": true, "permission": mode, "mode": mode, "label": permissionLabel(mode),
		"default": permAllowAll, "modes": permissionModes(),
	}
}

func permissionBlocked(tool, mode, source, nextStep string) map[string]any {
	if nextStep == "" {
		nextStep = "当前权限为只读，写类工具/连接器/文件写入/命令执行被拒绝，且未产生任何副作用；请将权限切换为「全部允许」或「操作前确认」后重试"
	}
	return map[string]any{
		"ok": false, "status": "blocked_by_policy", "blocked": true, "executed": false, "authorized": false,
		"error_code": "permission_readonly", "reason": "permission_readonly", "permission": mode,
		"permission_source": source, "tool": tool, "next_action": "change_permission", "next_step": nextStep,
	}
}

// permissionActionReadOnly 列出只读/查询类 ecosystem action；其余写类/执行类均受权限档约束。
func permissionActionReadOnly(name string) bool {
	switch name {
	case "query_experts", "expert_detail", "skill_library", "connector_directory", "list_library",
		"search_library_hits", "search_unified", "pinyin_coverage", "redact_eval", "call_ledger",
		"expert_sample", "scan_local_experts", "preview_local_expert", "export_expert",
		"delegation_status", "list_delegation_runs",
		"orchestration_agents", "orchestration_run_list", "orchestration_run_get", "orchestration_task_output",
		"sandbox_task_status", "list_sandbox_tasks",
		"update_status", "probe_filesystem", "desktop_session",
		"browser_search", "browser_read_page", "embedding_config",
		"validate_user_backup", "validate_user_backup_bytes", "read_document", "mini_task_approval_list", "mini_task_approval_decide",
		"cancel_expert_team", "cancel_sandbox_task", "cancel_sandbox_run", "update_cancel_download",
		"plugin_view",                                            // 只读插件注册表
		"follow_recommend_generate",                              // 本地预测只读生成（不写用户数据）
		"connector_create",                                       // 只创建连接器配置，不执行外部写操作；密钥只加密保存
		"save_expert_team", "expert_team_create", "skill_create", // 本地配置/文件创建属于工具写，但保留 UI 配置能力
		"select_expert", "select_skill", "select_agent_skill", "select_connector", "select_library_item",
		"set_ecosystem_selection", "set_connector_policy", "set_skill_enabled",
		"connect_connector", "disconnect_connector":
		return true
	}
	for _, p := range []string{"get_", "list_", "describe_", "check_", "search_", "read_", "query_"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// permissionActionIsWrite 判断一个 ecosystem action 是否属于写类/执行类（需要权限档约束）。
func permissionActionIsWrite(name string, raw json.RawMessage) bool {
	name = strings.TrimSpace(name)
	if name == "desktop_control" {
		// desktop_control 的 status/state 是只读查询；capture/authorize/begin/stop/perform/confirm 是控制/写类。
		var in struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(raw, &in)
		a := strings.ToLower(strings.TrimSpace(in.Action))
		return a != "status" && a != "state" && a != ""
	}
	if name == "call_connector_tool" {
		// 连接器调用由 actionCallConnectorTool 自己按 task scope / 全局权限和具体 tool 读写分类处理。
		return false
	}
	if permissionActionReadOnly(name) {
		return false
	}
	// 兜底：所有未知/变更 action 视为写类。
	return true
}

func extractActionTaskID(raw json.RawMessage) string {
	var in struct {
		TaskID string `json:"task_id"`
		Key    string `json:"key"`
		Scope  string `json:"scope"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil {
		return ""
	}
	if strings.TrimSpace(in.TaskID) != "" {
		return strings.TrimSpace(in.TaskID)
	}
	if strings.TrimSpace(in.Scope) == "task" {
		return strings.TrimSpace(in.Key)
	}
	return ""
}

// globalPermission 读取持久化全局权限（preferences.json 的 permission 字段）；未设置默认 allow_all。
// 未接入偏好存储（单测/旧夹具）时按默认 allow_all；配置损坏时 fail-closed 为只读。
func (s *ecosystemService) globalPermission() (string, string) {
	if s != nil && s.prefs != nil {
		mode, err := s.prefs.permissionMode()
		if err != nil {
			return permReadonly, "global_fail_closed"
		}
		return mode, "global"
	}
	return permAllowAll, "default"
}

// resolvePermission 按「任务级优先于全局设置」解析权限。taskID 非空且存在任务作用域时使用作用域权限；
// 否则使用全局权限（未设置默认 allow_all）。
func (s *ecosystemService) resolvePermission(taskID string) (mode, source string) {
	taskID = strings.TrimSpace(taskID)
	if taskID != "" {
		if s != nil {
			s.mu.Lock()
			st, err := s.loadStateLocked()
			s.mu.Unlock()
			if err == nil {
				if sc, ok := st.TaskScopes[taskID]; ok {
					if sc.Permission != "" {
						if n, ok := normalizePermission(sc.Permission); ok {
							return n, "task"
						}
					}
				}
			}
		}
	}
	return s.globalPermission()
}

// actionWithPermission 执行 ecosystem action 并统一检查权限档。
// 读类 action 直接放行；写类 action：readonly 拒绝、ask 挂起为 waiting_approval（批准后才执行）、allow_all 直接执行。
func (s *ecosystemService) actionWithPermission(ctx context.Context, actor, name string, raw json.RawMessage) (any, bool, error) {
	return s.actionWithPermissionEx(ctx, actor, name, raw, "", "", false)
}

type ecosystemCallSourceKey struct{}

// withEcosystemCallSource 给生态动作调用打来源标记（room/chat/desktop），审批记录据此归属。
func withEcosystemCallSource(ctx context.Context, source string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ecosystemCallSourceKey{}, strings.TrimSpace(source))
}

func ecosystemCallSource(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ecosystemCallSourceKey{}).(string); ok {
		return strings.ToLower(strings.TrimSpace(v))
	}
	return ""
}

// actionForRoom 供助理协作小房间调用生态动作：审批记录标记 source=room。
func (s *ecosystemService) actionForRoom(actor, name string, raw json.RawMessage) (any, bool, error) {
	return s.actionWithPermission(withEcosystemCallSource(context.Background(), "room"), actor, name, raw)
}

func (s *ecosystemService) actionWithPermissionEx(ctx context.Context, actor, name string, raw json.RawMessage, taskID, override string, bypass bool) (any, bool, error) {
	name = strings.TrimSpace(name)
	if !bypass && permissionActionIsWrite(name, raw) {
		mode, source := "", ""
		if strings.TrimSpace(taskID) != "" {
			mode, source = s.resolvePermission(taskID)
		} else if strings.TrimSpace(override) != "" {
			n, ok := normalizePermission(override)
			if !ok {
				return map[string]any{"ok": false, "error_code": "invalid_permission", "message": "权限档仅支持 allow_all / ask / readonly", "next_step": "请重新选择权限档后重试"}, true, nil
			}
			mode, source = n, "request"
		} else {
			mode, source = s.resolvePermission(extractActionTaskID(raw))
		}
		if mode == permReadonly {
			return permissionBlocked(name, mode, source, ""), true, nil
		}
		if mode == permAsk {
			if s.approvals == nil {
				return map[string]any{
					"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_store_unavailable",
					"reason": "approval_store_unavailable", "permission": mode, "permission_source": source, "tool": name,
					"next_action": "retry", "next_step": "审批存储不可用，写类操作未挂起也未执行；请重启研伴后重试",
				}, true, nil
			}
			approvalTask := strings.TrimSpace(taskID)
			if approvalTask == "" {
				approvalTask = extractActionTaskID(raw)
			}
			if approvalTask == "" {
				approvalTask = "desktop"
			}
			src := ecosystemCallSource(ctx)
			if src == "" && strings.EqualFold(strings.TrimSpace(actor), "chat") {
				src = "chat"
			} else if src == "" && strings.EqualFold(strings.TrimSpace(actor), "desktop") {
				src = "desktop"
			}
			rec, err := s.approvals.CreateForWithSource(src, "ecosystem_action", actor, approvalTask, "", name, raw, mode)
			if err != nil {
				return map[string]any{
					"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_create_failed",
					"reason": "approval_create_failed", "permission": mode, "permission_source": source, "tool": name,
					"next_action": "retry", "next_step": "审批挂起失败，写类操作未执行：" + limitRunes(err.Error(), 160),
				}, true, nil
			}
			return map[string]any{
				"ok": true, "status": "waiting_approval", "executed": false, "authorized": true,
				"approval_id": rec.ID, "expires_at_ms": rec.ExpiresAtMS, "args_summary": rec.ArgsSummary,
				"permission": mode, "permission_source": source, "tool": name,
				"next_action": "approve_or_deny",
				"next_step":   "写类操作已挂起等待主人确认；请在 10 分钟内调用 mini_task_approval_decide（approve/deny）或 POST /migration/wechat/tasks/approval；超时自动取消且不执行",
			}, true, nil
		}
	}
	return s.actionExecute(ctx, actor, name, raw)
}

// action 保留既有入口（actor 用于审计/审批），统一走权限门。
func (s *ecosystemService) action(actor, name string, raw json.RawMessage) (any, bool, error) {
	return s.actionWithPermission(context.Background(), actor, name, raw)
}

// actionExecute 是不含权限门的实际 action 分发（供已批准/驳回后的真实执行）。
func (s *ecosystemService) actionExecute(ctx context.Context, actor, name string, raw json.RawMessage) (any, bool, error) {
	if strings.HasPrefix(name, "orchestration_") {
		return s.actionOrchestration(name, raw)
	}
	switch name {
	case "query_experts":
		return s.actionQueryExperts(raw)
	case "expert_detail":
		return s.actionExpertDetail(raw)
	case "select_expert":
		return s.actionSelectExpert(raw)
	case "summon_expert":
		return s.actionSummonExpert(raw)
	case "set_ecosystem_selection":
		return s.actionSetSelection(raw)
	case "skill_library":
		return s.actionSkillLibrary(raw)
	case "set_skill_enabled":
		return s.actionSetSkillEnabled(raw)
	case "select_agent_skill":
		return s.actionSelectAgentSkill(raw)
	case "select_skill":
		return s.actionSelectSkill(raw)
	case "uninstall_skill":
		return s.actionUninstallSkill(raw)
	case "connector_directory":
		return s.actionConnectorDirectory(raw)
	case "connector_create":
		return s.actionConnectorCreate(raw)
	case "save_connector":
		return s.actionSaveConnector(raw)
	case "connect_connector":
		return s.actionConnectConnector(raw)
	case "disconnect_connector":
		return s.actionDisconnectConnector(raw)
	case "delete_connector":
		return s.actionDeleteConnector(raw)
	case "set_connector_policy":
		return s.actionSetConnectorPolicy(raw)
	case "call_connector_tool":
		return s.actionCallConnectorToolAs(ctx, actor, raw)
	case "mini_task_approval_list":
		return s.actionMiniTaskApprovalList(raw)
	case "mini_task_approval_decide":
		return s.actionMiniTaskApprovalDecide(raw)
	case "select_connector":
		return s.actionSelectConnector(raw)
	case "list_library":
		return s.actionListLibrary(raw)
	case "search_library_hits":
		return s.actionSearchLibrary(raw)
	case "search_unified":
		return s.actionSearchUnified(raw)
	case "pinyin_coverage":
		return map[string]any{"ok": true, "pinyin_coverage_stats": pinyinCoverage()}, true, nil
	case "redact_eval":
		return map[string]any{"ok": true, "evaluation": evalRedactionCorpus()}, true, nil
	case "call_ledger":
		return s.actionCallLedger(raw)
	case "import_library_item":
		return s.actionImportLibrary(raw)
	case "delete_library_item":
		return s.actionDeleteLibrary(raw)
	case "select_library_item":
		return s.actionSelectLibrary(raw)
	case "expert_sample":
		return s.actionExpertSample(raw)
	case "scan_local_experts":
		return s.actionScanLocalExperts(raw)
	case "preview_local_expert":
		return s.actionPreviewLocalExpert(raw)
	case "import_local_expert":
		return s.actionImportLocalExpert(raw)
	case "import_expert":
		return s.actionImportExpert(raw)
	case "import_expert_path":
		return s.actionImportExpertPath(raw)
	case "save_expert":
		return s.actionSaveExpert(raw)
	case "delete_expert":
		return s.actionDeleteExpert(raw)
	case "export_expert":
		return s.actionExportExpert(raw)
	case "export_expert_file":
		return s.actionExportExpertFile(raw)
	case "save_expert_team":
		return s.actionSaveExpertTeam(raw)
	case "expert_team_create":
		return s.actionExpertTeamCreate(raw)
	case "delete_expert_team":
		return s.actionDeleteExpertTeam(raw)
	case "install_skill_path":
		return s.actionInstallSkillPath(raw)
	case "install_skill_file":
		return s.actionInstallSkillFile(raw)
	case "install_skill_folder":
		return s.actionInstallSkillFolder(raw)
	case "install_skill_git":
		return s.actionInstallSkillGit(raw)
	case "skill_create":
		return s.actionSkillCreate(raw)
	case "generate_document":
		return s.actionGenerateDocument(raw)
	case "read_document":
		return s.actionReadDocument(raw)
	case "edit_document":
		return s.actionEditDocument(raw)
	case "skill_market_install":
		return s.actionSkillMarketInstall(raw)
	case "update_all_skills":
		return s.actionUpdateAllSkills(raw)
	case "download_expert":
		return s.actionDownloadExpert(raw)
	case "delete_expert_cache":
		return s.actionDeleteExpertCache(raw)
	case "start_expert_team":
		return s.actionStartExpertTeam(raw)
	case "cancel_expert_team":
		return s.actionCancelExpertTeam(raw)
	case "run_sandbox_task", "run_expert_script", "run_skill_script":
		return s.actionRunSandboxTask(raw)
	case "cancel_sandbox_task", "cancel_sandbox_run":
		return s.actionCancelSandboxTask(raw)
	case "sandbox_task_status":
		return s.actionSandboxTaskStatus(raw)
	case "list_sandbox_tasks":
		return s.actionListSandboxTasks(raw)
	case "set_skill_scripts_enabled":
		return s.actionSetSkillScriptsEnabled(raw)
	case "delegate_task":
		return s.actionDelegateTask(raw)
	case "delegation_status":
		return s.actionDelegationStatus(raw)
	case "list_delegation_runs":
		return s.actionListDelegationRuns(raw)
	case "delegation_config":
		return s.actionDelegationConfig(raw)
	case "update_status":
		return s.actionUpdateStatus(raw)
	case "update_check":
		return s.actionUpdateCheck(raw)
	case "update_download":
		return s.actionUpdateDownload(raw)
	case "update_cancel_download":
		return s.actionUpdateCancel(raw)
	case "update_install":
		return s.actionUpdateInstall(raw)
	case "probe_filesystem":
		return s.actionProbeFilesystem(raw)
	case "probe_filesystem_write":
		return s.actionProbeFilesystemWrite(raw)
	case "desktop_session":
		return s.actionDesktopSession(raw)
	case "desktop_control":
		return s.actionDesktopControl(raw)
	case "browser_search":
		return s.actionBrowserSearch(raw)
	case "browser_read_page":
		return s.actionBrowserReadPage(raw)
	case "embedding_config":
		return s.actionEmbeddingConfig(raw)
	case "export_user_data":
		return s.actionExportUserData(raw)
	case "validate_user_backup":
		return s.actionValidateUserBackup(raw)
	case "restore_user_backup":
		return s.actionRestoreUserBackup(raw)
	case "validate_user_backup_bytes":
		return s.actionValidateUserBackupBytes(raw)
	case "restore_user_backup_bytes":
		return s.actionRestoreUserBackupBytes(raw)
	case "clear_user_data":
		return s.actionClearUserData(raw)
	case "plugin_view":
		return s.actionPluginView(raw)
	case "plugin_upload":
		return s.actionPluginUpload(raw)
	case "plugin_remove":
		return s.actionPluginRemove(raw)
	case "get_personal_context", "query_prompt_layers", "get_home_recommendations",
		"query_follow_prompt", "query_follow_suggestion", "follow_recommend_generate", "follow_recommend_feedback",
		"get_follow_recommend_stats", "query_agent_complexity", "get_voice_presets",
		"search_references", "read_reference_source", "query_bibtex",
		"query_citation_target", "query_data_analysis", "get_productivity_state",
		"productivity_template_save", "query_template_render", "productivity_star_toggle",
		"productivity_plan_create", "query_productivity_plan_ready",
		"productivity_plan_replan", "productivity_plan_update", "query_token_estimate",
		"query_productivity_options", "productivity_options_set",
		"query_productivity_preview", "productivity_diff_stage", "productivity_diff_hunk",
		"productivity_diff_apply", "productivity_checkpoint_rollback",
		"productivity_terminal", "query_thread_export", "productivity_webhook_verify",
		"query_productivity_backup_validate":
		// Rust→Go：personal/prompt/recommendations/agent_page/research/
		// analysis/productivity（wails_personal_*.go）
		return s.personalCtxAction(name, raw)
	default:
		return nil, false, nil
	}
}

// handleChatToolHTTP 是桌面聊天工具调用的统一后端入口：
// POST /migration/chat/tool {"tool":"...","args":{...},"task_id":"可选"}
// 读类工具在只读档也放行；写类工具受全局/任务级权限档约束（readonly 拒绝、ask 挂起审批、allow_all 执行）。
func (s *ecosystemService) handleChatToolHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "forbidden", 403)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "expected JSON", 415)
		return
	}
	var q struct {
		Tool     string          `json:"tool"`
		Name     string          `json:"name"`
		Action   string          `json:"action"`
		Args     json.RawMessage `json:"args"`
		Params   json.RawMessage `json:"params"`
		TaskID   string          `json:"task_id"`
		Scope    string          `json:"scope"`
		Key      string          `json:"key"`
		StreamID string          `json:"stream_id"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	tool := strings.TrimSpace(q.Tool)
	if tool == "" {
		tool = strings.TrimSpace(q.Name)
	}
	if tool == "" {
		tool = strings.TrimSpace(q.Action)
	}
	if tool == "" || len(tool) > 128 {
		http.Error(w, "tool required", 400)
		return
	}
	params := q.Args
	if len(bytes.TrimSpace(params)) == 0 || string(bytes.TrimSpace(params)) == "null" {
		params = q.Params
	}
	if len(bytes.TrimSpace(params)) == 0 || string(bytes.TrimSpace(params)) == "null" {
		params = json.RawMessage(`{}`)
	}
	if len(params) > 128*1024 {
		http.Error(w, "tool args too large", 400)
		return
	}
	taskID := strings.TrimSpace(q.TaskID)
	if taskID == "" && strings.TrimSpace(q.Scope) == "task" {
		taskID = strings.TrimSpace(q.Key)
	}
	// 连接器工具统一走 call_connector_tool（任务级 scope/key 保留）。
	if tool == "call_connector_tool" || tool == "connector_call_tool" {
		out, handled, err := s.actionWithPermissionEx(r.Context(), "chat", "call_connector_tool", params, taskID, "", false)
		if err != nil {
			emitChat(w, map[string]any{"ok": false, "error_code": "tool_failed", "message": limitRunes(err.Error(), 300), "tool": tool})
			return
		}
		if !handled {
			emitChat(w, map[string]any{"ok": false, "error_code": "unknown_action", "message": "unknown tool", "tool": tool})
			return
		}
		emitChat(w, out)
		return
	}
	out, handled, err := s.actionWithPermissionEx(r.Context(), "chat", tool, params, taskID, "", false)
	if err != nil {
		emitChat(w, map[string]any{"ok": false, "error_code": "tool_failed", "message": limitRunes(err.Error(), 300), "tool": tool})
		return
	}
	if !handled {
		emitChat(w, map[string]any{"ok": false, "error_code": "unknown_action", "message": "工具不存在或未在 list_actions 开放：" + tool, "tool": tool})
		return
	}
	emitChat(w, out)
}

func errPermissionStoreUnavailable() error { return errors.New("permission store unavailable") }
