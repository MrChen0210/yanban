package main

import (
	"bytes"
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
	"time"
	"unicode"
	"unicode/utf8"
)

// Ecosystem persistence + assistant action dispatcher.
//
// Covers expert / skill / connector / library (knowledge) selection and state
// used by paired assistants (room controller "action" tool), the local MCP and
// the desktop UI (/migration/ecosystem). Every mutating action writes
// ecosystem-state.json atomically so selection and policy survive restarts.
// External connector authorization cannot be completed by this process; such
// calls return an explicit pending_authorization result with next steps instead
// of pretending success.

type ecosystemSelection struct {
	ExpertID       string   `json:"expert_id"`
	SkillIDs       []string `json:"skill_ids"`
	ConnectorIDs   []string `json:"connector_ids"`
	LibraryItemIDs []string `json:"library_item_ids"`
}

type skillPolicyState struct {
	Disabled       []string            `json:"disabled"`
	DisabledAgents map[string][]string `json:"disabled_agents"`
	SelectedAgents map[string][]string `json:"selected_agents"`
	// BATCH13: 第二开关（自动描述匹配）独立于 enabled；在此列出的技能不会被 description 自动匹配，
	// 仍可通过 /name 显式调用（前提是 enabled 未被禁用）。
	AutoMatchDisabled []string `json:"auto_match_disabled,omitempty"`
}

type connectorPolicyEntry struct {
	Scope       string `json:"scope"`
	Key         string `json:"key"`
	ConnectorID string `json:"connector_id"`
	Tool        string `json:"tool,omitempty"`
	Enabled     bool   `json:"enabled"`
}

// BATCH14: 小程序任务执行作用域（任务级连接器白名单 + 权限），供 call_connector_tool(scope=task,key=task_id)
// 强制校验：未选中的连接器工具不可调用；readonly 只允许只读工具；ask 写入类需人工确认（先拒绝并提示）。
type taskExecutionScope struct {
	TaskID       string   `json:"task_id"`
	ConnectorIDs []string `json:"connector_ids"`
	Permission   string   `json:"permission"`
	Workdir      string   `json:"workdir,omitempty"`
	UpdatedAtMS  int64    `json:"updated_at_ms"`
}

type ecosystemState struct {
	Selection       ecosystemSelection            `json:"selection"`
	SkillPolicy     skillPolicyState              `json:"skill_policy"`
	ConnectorPolicy []connectorPolicyEntry        `json:"connector_policy"`
	TaskScopes      map[string]taskExecutionScope `json:"task_scopes,omitempty"`
	UpdatedAt       int64                         `json:"updated_at_ms"`
}

type ecosystemService struct {
	path       string
	mu         sync.Mutex
	experts    *expertStore
	connectors *connectorStore
	knowledge  *knowledgeStore
	skills     *skillInstallStore
	// BATCH13: 文件系统技能（<scope>/<name>/SKILL.md，一层发现，project>custom>user）
	fsSkills  *skillFSService
	artifacts *artifactStore
	now       func() time.Time
	// 桌面真实模型执行器（主程序装配 assistantWindows；未装配时 start_expert_team 如实报错）
	teamRunner *assistantWindows
	// 桌面核心真状态（主程序装配；未装配时 update_*/desktop_session 如实报错或标明不可用）
	updater             *onlineUpdater
	desktopQR           *miniQRDesktop
	singleInstanceScope string
	probeRoots          []string
	browser             *browserBackend
	// BATCH8: 本地脚本执行沙箱 / 多模型派活
	sandbox    *sandboxRunner
	delegation *delegationService
	// BATCH6: ecosystem-state.json 损坏隔离恢复标记
	stateRecovered     bool
	stateRecoveredFile string
	// BATCH10: 备份恢复提交/回滚钩子（测试注入中途失败验证回滚；生产为 nil）。
	backupCommitHook   func(rel string, committed int) error
	backupRollbackHook func(rel string) error
	// BATCH13: 导出中途写失败注入钩子（rel / 第几个文件；测试注入 ENOSPC/只读错误验证无半成品）。
	backupExportHook func(rel string, index int) error
	// BATCH15: permission=ask 写入类连接器调用的桌面审批存储（DPAPI 加密参数，10 分钟超时）。
	approvals *miniApprovalStore
	// BATCH16: 全局权限偏好（preferences.json permission 字段）与电脑操控服务。
	prefs   *preferences
	control *controlService
	// BATCH18: 定时任务自动调度器（permission=ask 审批通过后回调真实执行）。
	scheduleRunner *scheduleRunner
	// follow 推荐生成装配（main 注入本地模型与聊天存储；未装配时
	// follow_recommend_generate 如实 available=false，不伪造建议）。
	followModel followLocalModel
	followChat  *chatStore
	// 编排 supervisor 装配（wails_orch_ipc.go 懒构造；orchRoles 由 main 注入）。
	orchMu    sync.Mutex
	orchSvc   *orchService
	orchRoles *projectRoleStore
}

func newEcosystemService(dir string, experts *expertStore, connectors *connectorStore, knowledge *knowledgeStore, skills *skillInstallStore) *ecosystemService {
	s := &ecosystemService{
		path:                filepath.Join(dir, "ecosystem-state.json"),
		experts:             experts,
		connectors:          connectors,
		knowledge:           knowledge,
		skills:              skills,
		fsSkills:            newSkillFSService(dir),
		now:                 time.Now,
		singleInstanceScope: dir,
		browser:             newBrowserBackend(),
	}
	s.sandbox = newSandboxRunner(filepath.Join(dir, "sandbox"), skills, experts)
	s.delegation = newDelegationService(filepath.Join(dir, "delegation-runs.json"), nil)
	s.delegation.eco = s
	s.approvals = newMiniApprovalStore(filepath.Join(dir, "mini-task-approvals.json"), time.Now)
	return s
}

func emptyEcosystemState() ecosystemState {
	return ecosystemState{
		Selection:       ecosystemSelection{ExpertID: "general", SkillIDs: []string{}, ConnectorIDs: []string{}, LibraryItemIDs: []string{}},
		SkillPolicy:     skillPolicyState{Disabled: []string{}, DisabledAgents: map[string][]string{}, SelectedAgents: map[string][]string{}},
		ConnectorPolicy: []connectorPolicyEntry{},
		TaskScopes:      map[string]taskExecutionScope{},
	}
}

func uniqStrings(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func hasString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func removeString(list []string, v string) []string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

func (s *ecosystemService) loadStateLocked() (ecosystemState, error) {
	st := emptyEcosystemState()
	data, exists, recovered, backup, e := durableReadFile(s.path, 4<<20, s.clock)
	if e != nil {
		return st, errors.New("ecosystem state unavailable")
	}
	if recovered {
		s.stateRecovered = true
		s.stateRecoveredFile = backup
		return st, nil
	}
	if !exists {
		return st, nil
	}
	if err := json.Unmarshal(data, &st); err != nil {
		bp, ie := durableIsolateCorrupt(s.path, s.clock)
		if ie != nil {
			return emptyEcosystemState(), errors.New("ecosystem state is corrupted")
		}
		s.stateRecovered = true
		s.stateRecoveredFile = bp
		return emptyEcosystemState(), nil
	}
	if st.Selection.ExpertID == "" {
		st.Selection.ExpertID = "general"
	}
	st.Selection.SkillIDs = uniqStrings(st.Selection.SkillIDs)
	st.Selection.ConnectorIDs = uniqStrings(st.Selection.ConnectorIDs)
	st.Selection.LibraryItemIDs = uniqStrings(st.Selection.LibraryItemIDs)
	st.SkillPolicy.Disabled = uniqStrings(st.SkillPolicy.Disabled)
	st.SkillPolicy.AutoMatchDisabled = uniqStrings(st.SkillPolicy.AutoMatchDisabled)
	if st.SkillPolicy.DisabledAgents == nil {
		st.SkillPolicy.DisabledAgents = map[string][]string{}
	}
	if st.SkillPolicy.SelectedAgents == nil {
		st.SkillPolicy.SelectedAgents = map[string][]string{}
	}
	for k, v := range st.SkillPolicy.DisabledAgents {
		st.SkillPolicy.DisabledAgents[k] = uniqStrings(v)
	}
	for k, v := range st.SkillPolicy.SelectedAgents {
		st.SkillPolicy.SelectedAgents[k] = uniqStrings(v)
	}
	if st.ConnectorPolicy == nil {
		st.ConnectorPolicy = []connectorPolicyEntry{}
	}
	if st.TaskScopes == nil {
		st.TaskScopes = map[string]taskExecutionScope{}
	}
	return st, nil
}

func (s *ecosystemService) saveStateLocked(st ecosystemState) error {
	st.UpdatedAt = s.clock().UnixMilli()
	raw, e := json.MarshalIndent(st, "", "  ")
	if e != nil {
		return e
	}
	return durableAtomicWrite(s.path, raw, 0600)
}

func (s *ecosystemService) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// ---------------- views ----------------

func (s *ecosystemService) expertState() (expertState, []expertView, []expertTeam, error) {
	if s.experts == nil {
		return expertState{}, []expertView{}, []expertTeam{}, errors.New("experts unavailable")
	}
	s.experts.mu.Lock()
	defer s.experts.mu.Unlock()
	st, e := s.experts.read()
	if e != nil {
		return expertState{}, nil, nil, e
	}
	views, teams := s.experts.catalog(st, "")
	return st, views, teams, nil
}

func (s *ecosystemService) installedSkillRows(st ecosystemState) ([]map[string]any, error) {
	rows := []map[string]any{}
	if s.skills == nil && s.fsSkills == nil {
		return rows, nil
	}
	if s.skills != nil {
		installed, e := s.skills.list()
		if e != nil {
			return nil, e
		}
		for _, sk := range installed {
			rows = append(rows, map[string]any{
				"id": sk.ID, "name": sk.Name, "description": sk.Description,
				"source": sk.Source, "revision": sk.Revision,
				"source_kind": sk.SourceKind, "source_location": sk.SourceLocation,
				"files": sk.Files, "scripts": sk.Scripts, "scripts_enabled": sk.ScriptsEnabled,
				"enabled":    !hasString(st.SkillPolicy.Disabled, sk.ID),
				"auto_match": !hasString(st.SkillPolicy.AutoMatchDisabled, sk.ID),
				"selected":   hasString(st.Selection.SkillIDs, sk.ID),
			})
		}
	}
	if s.fsSkills != nil {
		metas, _ := s.fsSkills.scan()
		for _, sk := range metas {
			rows = append(rows, map[string]any{
				"id": sk.ID, "name": sk.Name, "description": sk.Description,
				"source": "filesystem/" + sk.Scope, "scope": sk.Scope, "priority": sk.Priority,
				"source_kind": "filesystem", "source_location": sk.Path, "revision": sk.SHA256,
				"files": []string{"SKILL.md"}, "scripts": []string{}, "scripts_enabled": false,
				"format":     "dsh-skill-filesystem",
				"enabled":    !hasString(st.SkillPolicy.Disabled, sk.ID),
				"auto_match": !hasString(st.SkillPolicy.AutoMatchDisabled, sk.ID),
				"selected":   hasString(st.Selection.SkillIDs, sk.ID),
				"directory":  map[string]any{"name": sk.Name, "description": sk.Description},
			})
		}
	}
	return rows, nil
}

// resolveSkillByID 统一解析已安装技能：文件系统技能（project>custom>user）优先于
// GitHub/市场哈希安装包；正文每次从磁盘读取（调用时重读）。
func (s *ecosystemService) resolveSkillByID(id string) (installedSkillInfo, string, error) {
	if s.fsSkills != nil {
		meta, body, e := s.fsSkills.readBody(id)
		if e == nil {
			return installedSkillInfo{
				ID: meta.ID, Name: meta.Name, Description: meta.Description,
				Source: "filesystem/" + meta.Scope, Revision: meta.SHA256,
				SourceKind: "filesystem", SourceLocation: meta.Path,
				Files: []string{"SKILL.md"}, Scripts: []string{}, ScriptsEnabled: false,
			}, body, nil
		}
		if !errors.Is(e, os.ErrNotExist) {
			return installedSkillInfo{}, "", e
		}
	}
	if s.skills != nil {
		return s.skills.resolveByID(id)
	}
	return installedSkillInfo{}, "", os.ErrNotExist
}

func (s *ecosystemService) connectorViews(st ecosystemState) ([]connectorView, error) {
	if s.connectors == nil {
		return []connectorView{}, nil
	}
	rows, e := s.connectors.snapshot()
	if e != nil {
		return nil, e
	}
	return rows, nil
}

func (s *ecosystemService) libraryRows(st ecosystemState) ([]map[string]any, error) {
	out := []map[string]any{}
	if s.knowledge == nil {
		return out, nil
	}
	docs, e := s.knowledge.libraryList("")
	if e != nil {
		return nil, e
	}
	for _, d := range docs {
		out = append(out, map[string]any{
			"id": d.ID, "name": d.Name, "kind": d.Kind, "status": d.Status,
			"size_bytes": d.SizeBytes, "pages": d.Pages, "chars": d.Chars,
			"chunk_count": d.ChunkCount, "created_at_ms": d.Created,
			"project_id": d.ProjectID, "error": d.Error, "error_code": d.ErrorCode,
			"selected": hasString(st.Selection.LibraryItemIDs, d.ID),
		})
	}
	return out, nil
}

func (s *ecosystemService) buildSnapshotLocked(st ecosystemState) map[string]any {
	experts, teams := []expertView{}, []expertTeam{}
	if _, ex, tm, e := s.expertState(); e == nil {
		experts, teams = ex, tm
	}
	skills, _ := s.installedSkillRows(st)
	connectors, _ := s.connectorViews(st)
	library, _ := s.libraryRows(st)
	policy := []map[string]any{}
	for k, v := range st.SkillPolicy.DisabledAgents {
		if len(v) > 0 {
			policy = append(policy, map[string]any{"scope": k, "disabled": v, "selected": st.SkillPolicy.SelectedAgents[k]})
		}
	}
	for k, v := range st.SkillPolicy.SelectedAgents {
		found := false
		for _, p := range policy {
			if p["scope"] == k {
				found = true
				break
			}
		}
		if !found && len(v) > 0 {
			policy = append(policy, map[string]any{"scope": k, "disabled": []string{}, "selected": v})
		}
	}
	sort.Slice(policy, func(i, j int) bool { return policy[i]["scope"].(string) < policy[j]["scope"].(string) })
	recFiles := []string{}
	addRec := func(file string) {
		if file != "" && !hasString(recFiles, file) {
			recFiles = append(recFiles, file)
		}
	}
	if s.stateRecovered {
		addRec(s.stateRecoveredFile)
	}
	if s.experts != nil {
		if info := s.experts.recoveredStatus(); info["recovered"] == true {
			addRec(fmt.Sprint(info["recovered_file"]))
		}
	}
	if s.connectors != nil {
		if info := s.connectors.recoveredStatus(); info["recovered"] == true {
			addRec(fmt.Sprint(info["recovered_file"]))
		}
	}
	if s.knowledge != nil {
		s.knowledge.mu.Lock()
		info := s.knowledge.recoveredMetaLocked()
		s.knowledge.mu.Unlock()
		if info["recovered"] == true {
			addRec(fmt.Sprint(info["recovered_file"]))
		}
	}
	recovered := len(recFiles) > 0 || s.stateRecovered
	if !recovered && s.experts != nil && s.experts.recoveredStatus()["recovered"] == true {
		recovered = true
	}
	if !recovered && s.connectors != nil && s.connectors.recoveredStatus()["recovered"] == true {
		recovered = true
	}
	snap := map[string]any{
		"selection":        st.Selection,
		"experts":          experts,
		"teams":            teams,
		"skills":           skills,
		"skill_policy":     st.SkillPolicy,
		"skill_agent_view": policy,
		"connectors":       connectors,
		"connector_policy": st.ConnectorPolicy,
		"library":          library,
		"updated_at_ms":    st.UpdatedAt,
		"recovered":        recovered,
	}
	if len(recFiles) > 0 {
		snap["recovered_files"] = recFiles
		snap["recovered_file"] = recFiles[len(recFiles)-1]
	}
	return snap
}

func (s *ecosystemService) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return map[string]any{"error": e.Error(), "selection": emptyEcosystemState().Selection}
	}
	return s.buildSnapshotLocked(st)
}

// ---------------- validation / selection ----------------

func (s *ecosystemService) validateSkillID(id string) error {
	if _, _, e := s.resolveSkillByID(id); e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return fmt.Errorf("skill not installed: %s", id)
		}
		return e
	}
	return nil
}

func (s *ecosystemService) connectorExists(id string) (bool, error) {
	if def, ok := connectorByID(id); ok && def.ID != "" {
		return true, nil
	}
	if s.connectors == nil {
		return false, nil
	}
	_, ok, e := s.connectors.connectorDefByID(id)
	return ok, e
}

func (s *ecosystemService) validateLibraryID(id string) error {
	doc, ok, e := s.knowledge.libraryByID(id)
	if e != nil {
		return e
	}
	if !ok {
		return fmt.Errorf("library item not found: %s", id)
	}
	if doc.Status != "ready" || len(doc.Chunks) == 0 {
		return fmt.Errorf("library item is not ready: %s", doc.Name)
	}
	return nil
}

func (s *ecosystemService) validateSelection(st *ecosystemState) error {
	if st.Selection.ExpertID == "" {
		st.Selection.ExpertID = "general"
	}
	if st.Selection.ExpertID != "general" {
		if _, ok, e := s.resolveExpertDef(st.Selection.ExpertID); e != nil {
			return e
		} else if !ok {
			return fmt.Errorf("expert not found: %s", st.Selection.ExpertID)
		}
	}
	for _, id := range st.Selection.SkillIDs {
		if e := s.validateSkillID(id); e != nil {
			return e
		}
	}
	for _, id := range st.Selection.ConnectorIDs {
		ok, e := s.connectorExists(id)
		if e != nil {
			return e
		}
		if !ok {
			return fmt.Errorf("connector not found: %s", id)
		}
	}
	for _, id := range st.Selection.LibraryItemIDs {
		if e := s.validateLibraryID(id); e != nil {
			return e
		}
	}
	return nil
}

func validateAgentScope(agent string) error {
	agent = strings.TrimSpace(agent)
	if agent == "" || len(agent) > 160 || !utf8.ValidString(agent) || strings.IndexFunc(agent, unicode.IsControl) >= 0 {
		return errors.New("invalid agent scope")
	}
	return nil
}

func validPolicyToken(v string, allowEmpty bool, max int) bool {
	if v == "" {
		return allowEmpty
	}
	if len(v) > max || !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return false
	}
	return true
}

// ---------------- execution context for real model / CLI dispatch ----------------

func limitRunes(s string, max int) string {
	r := []rune(s)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

type executionPreparation struct {
	Selection     ecosystemSelection
	SystemContext string
	Applied       map[string]any
	Pending       []pendingAuthorization
}

type pendingAuthorization struct {
	Status       string         `json:"status"`
	ConnectorID  string         `json:"connector_id"`
	Connector    string         `json:"connector_name"`
	AuthType     string         `json:"auth_type"`
	Reason       string         `json:"reason"`
	Message      string         `json:"message"`
	NextStep     string         `json:"next_step"`
	AuthorizeURL string         `json:"authorize_url,omitempty"`
	State        string         `json:"state,omitempty"`
	View         connectorView  `json:"connector"`
	Extra        map[string]any `json:"extra,omitempty"`
}

func (s *ecosystemService) connectorPendingLocked(id string) (pendingAuthorization, error) {
	ok, e := s.connectorExists(id)
	if e != nil {
		return pendingAuthorization{}, e
	}
	if !ok {
		return pendingAuthorization{}, fmt.Errorf("connector not found: %s", id)
	}
	if s.connectors == nil {
		return pendingAuthorization{}, errors.New("connectors unavailable")
	}
	view, u, state, reason, msg, e := s.connectors.authInfo(id)
	if e != nil {
		return pendingAuthorization{}, e
	}
	if view.Authorized {
		return pendingAuthorization{
			Status: "authorized", ConnectorID: id, Connector: view.Name, AuthType: view.AuthType,
			Message: "凭据已加密保存，可调用连接器工具", NextStep: view.NextStep, View: view,
		}, nil
	}
	next := view.NextStep
	if reason != "" && msg != "" {
		next = msg
	}
	if u != "" {
		next = "在浏览器打开授权链接完成外部授权；授权回调与凭据保存接入前，连接器保持待授权状态"
	}
	if view.Configured && !view.Enabled && reason == "" {
		next = "连接器已配置但未启用：先调用 connect_connector 或启用后再试；" + next
	}
	return pendingAuthorization{
		Status: "pending_authorization", ConnectorID: id, Connector: view.Name, AuthType: view.AuthType,
		Reason: reason, Message: msg, NextStep: next, AuthorizeURL: u, State: state, View: view,
	}, nil
}

func selectionExplicit(in windowArgs) bool {
	return strings.TrimSpace(in.ExpertID) != "" || in.SkillIDs != nil || in.ConnectorIDs != nil || in.LibraryItemIDs != nil
}

func (s *ecosystemService) resolveExecutionSelection(in windowArgs) (ecosystemSelection, error) {
	if selectionExplicit(in) {
		sel := ecosystemSelection{
			ExpertID:       strings.TrimSpace(in.ExpertID),
			SkillIDs:       uniqStrings(in.SkillIDs),
			ConnectorIDs:   uniqStrings(in.ConnectorIDs),
			LibraryItemIDs: uniqStrings(in.LibraryItemIDs),
		}
		if sel.ExpertID == "" {
			sel.ExpertID = "general"
		}
		// explicit empty slices mean "no skill / connector / library"
		if in.SkillIDs == nil {
			sel.SkillIDs = []string{}
		}
		if in.ConnectorIDs == nil {
			sel.ConnectorIDs = []string{}
		}
		if in.LibraryItemIDs == nil {
			sel.LibraryItemIDs = []string{}
		}
		return sel, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return ecosystemSelection{}, e
	}
	return st.Selection, nil
}

// prepareExecution validates a selection, builds the real context block for
// experts/skills/library, and reports connectors that still await external
// authorization (which must block dispatch instead of silently ignoring them).
func (s *ecosystemService) prepareExecution(sel ecosystemSelection, prompt string) (executionPreparation, error) {
	return s.prepareExecutionScoped(sel, prompt, "")
}

func (s *ecosystemService) prepareExecutionScoped(sel ecosystemSelection, prompt, actor string) (executionPreparation, error) {
	prep := executionPreparation{Selection: sel, Applied: map[string]any{
		"expert": nil, "skills": []string{}, "connectors": []string{}, "library": []string{},
	}}
	if sel.ExpertID == "" {
		sel.ExpertID = "general"
	}
	var sections []string
	if sel.ExpertID != "general" {
		def, ok, e := s.resolveExpertDef(sel.ExpertID)
		if e != nil {
			return prep, e
		}
		if !ok {
			return prep, fmt.Errorf("expert not found: %s", sel.ExpertID)
		}
		pr := def.Persona
		if len(def.Deliverables) > 0 {
			pr += "\n期望交付：" + strings.Join(def.Deliverables, "；")
		}
		sections = append(sections, "【专家设定】"+def.Name+"（"+def.Department+"）\n"+pr)
		prep.Applied["expert"] = map[string]any{"id": def.ID, "name": def.Name}
	}
	if len(sel.SkillIDs) > 0 || s.skills != nil || s.fsSkills != nil {
		s.mu.Lock()
		st, e := s.loadStateLocked()
		s.mu.Unlock()
		if e != nil {
			return prep, e
		}
		scopes := []string{"global"}
		if strings.TrimSpace(actor) != "" {
			scopes = append(scopes, "assistant:"+strings.TrimSpace(actor))
		}
		if sel.ExpertID != "" && sel.ExpertID != "general" {
			scopes = append(scopes, "expert:"+sel.ExpertID)
		}
		skillDisabled := func(id string) (string, bool) {
			if hasString(st.SkillPolicy.Disabled, id) {
				return "global", true
			}
			for _, scope := range scopes {
				if hasString(st.SkillPolicy.DisabledAgents[scope], id) {
					return scope, true
				}
			}
			return "", false
		}
		effective := append([]string{}, sel.SkillIDs...)
		for _, scope := range scopes {
			for _, id := range st.SkillPolicy.SelectedAgents[scope] {
				if !hasString(effective, id) {
					effective = append(effective, id)
				}
			}
		}
		// BATCH13: 文件系统技能的 /name 显式调用 + description 自动匹配（受双开关独立控制）。
		explicitSkills := []string{}
		autoSkills := []string{}
		skillWarnings := []string{}
		if s.fsSkills != nil && strings.TrimSpace(prompt) != "" {
			// 技能启用（enabled）为主依据：未被停用的技能都参与 description 自动匹配，
			// auto_match 仅保留为兼容字段（不再作为模型能否感知该技能的硬门槛）。
			explicitFS, autoFS := s.fsSkills.matchSkills(prompt,
				func(id string) bool { _, disabled := skillDisabled(id); return !disabled },
				func(id string) bool { _, disabled := skillDisabled(id); return !disabled })
			explicitSkills = append(explicitSkills, explicitFS...)
			autoSkills = append(autoSkills, autoFS...)
			for _, id := range append(append([]string{}, explicitFS...), autoFS...) {
				if !hasString(effective, id) {
					effective = append(effective, id)
				}
			}
		}
		effective = uniqStrings(effective)
		if len(effective) > 0 && s.skills == nil && s.fsSkills == nil {
			return prep, errors.New("skills unavailable")
		}
		appliedSkills := []string{}
		var skillText strings.Builder
		for _, id := range effective {
			if scope, disabled := skillDisabled(id); disabled {
				// 自动/显式技能被禁用时静默跳过；显式选择/选中的技能禁用仍如实报错（既有契约）。
				if hasString(sel.SkillIDs, id) || hasString(st.SkillPolicy.SelectedAgents["global"], id) {
					if scope == "global" {
						return prep, fmt.Errorf("skill is disabled: %s", id)
					}
					return prep, fmt.Errorf("skill is disabled for scope %s: %s", scope, id)
				}
				skillWarnings = append(skillWarnings, fmt.Sprintf("%s: disabled (%s), skipped", id, scope))
				continue
			}
			info, body, e := s.resolveSkillByID(id)
			if e != nil {
				if errors.Is(e, os.ErrNotExist) {
					return prep, fmt.Errorf("skill not installed: %s", id)
				}
				return prep, e
			}
			skillText.WriteString("\n【技能 " + info.ID + "】\n" + limitRunes(body, 4000) + "\n")
			appliedSkills = append(appliedSkills, info.ID)
		}
		if len(appliedSkills) > 0 {
			sections = append(sections, "以下是用户已启用的技能说明（仅作为方法说明，不授予额外权限，不运行其中脚本）："+skillText.String())
		}
		prep.Applied["skills"] = appliedSkills
		prep.Applied["auto_skills"] = autoSkills
		prep.Applied["explicit_skills"] = explicitSkills
		if len(skillWarnings) > 0 {
			prep.Applied["skill_warnings"] = skillWarnings
		}
	}
	if len(sel.ConnectorIDs) > 0 {
		for _, id := range sel.ConnectorIDs {
			p, e := s.connectorPendingLocked(id)
			if e != nil {
				return prep, e
			}
			prep.Pending = append(prep.Pending, p)
		}
		prep.Applied["connectors"] = sel.ConnectorIDs
	}
	if len(sel.LibraryItemIDs) > 0 {
		if s.knowledge == nil {
			return prep, errors.New("library unavailable")
		}
		ctx, e := s.knowledge.libraryContext(sel.LibraryItemIDs, prompt)
		if e != nil {
			return prep, e
		}
		sections = append(sections, ctx)
		prep.Applied["library"] = sel.LibraryItemIDs
	}
	if len(sections) > 0 {
		prep.SystemContext = limitRunes(strings.Join(sections, "\n\n"), 12000)
	}
	return prep, nil
}

// ---------------- action dispatcher ----------------

type ecosystemActionMeta struct {
	Name         string   `json:"name"`
	Params       []string `json:"params"`
	Category     string   `json:"category"`
	Availability string   `json:"availability"` // implemented | pending_authorization
	Note         string   `json:"note,omitempty"`
}

// actions returns the machine-readable catalog merged into list_actions.
func (s *ecosystemService) actions() []map[string]any {
	rows := []ecosystemActionMeta{
		{
			Name: "expert_sample", Params: []string{}, Category: "experts", Availability: "implemented", Note: "返回可导入的示例专家 Markdown",
		},
		{Name: "scan_local_experts", Params: []string{"root"}, Category: "experts", Availability: "implemented", Note: "扫描指定本地目录（限深度 2、最多 200 个）里的 Markdown 专家文件并校验"},
		{Name: "preview_local_expert", Params: []string{"directory", "path", "persona"}, Category: "experts", Availability: "implemented", Note: "预览本地 Markdown 专家包（可覆盖 persona）"},
		{Name: "import_local_expert", Params: []string{"directory", "path", "persona"}, Category: "experts", Availability: "implemented", Note: "导入本地 Markdown 专家包并落盘"},
		{Name: "import_expert", Params: []string{"filename", "bytes", "content"}, Category: "experts", Availability: "implemented", Note: "导入专家 Markdown（base64 或文本）并落盘"},
		{Name: "import_expert_path", Params: []string{"path"}, Category: "experts", Availability: "implemented", Note: "从本地 .md 文件导入自定义专家"},
		{Name: "save_expert", Params: []string{"expert", "expert_id", "id", "name", "department", "description", "avatar_text", "avatar_color", "deliverables", "persona"}, Category: "experts", Availability: "implemented", Note: "保存/更新自定义专家并落盘；禁止覆盖内置专家"},
		{Name: "delete_expert", Params: []string{"expert_id", "id"}, Category: "experts", Availability: "implemented", Note: "删除自定义专家并清理选择；内置专家拒绝删除"},
		{Name: "export_expert", Params: []string{"expert_id", "id"}, Category: "experts", Availability: "implemented", Note: "导出专家 Markdown 内容（内置专家导出为 custom- 前缀副本）"},
		{Name: "export_expert_file", Params: []string{"expert_id", "id", "path"}, Category: "experts", Availability: "implemented", Note: "导出专家 Markdown 到本地路径（不覆盖已有文件）"},
		{Name: "save_expert_team", Params: []string{"team", "team_id", "id", "name", "description", "avatar_text", "avatar_color", "members", "deliverables"}, Category: "experts", Availability: "implemented", Note: "保存自定义专家团（成员必须存在）并落盘"},
		{Name: "expert_team_create", Params: []string{"name", "description", "leader", "members", "member_names", "team_id", "deliverables"}, Category: "experts", Availability: "implemented", Note: "按团长/成员名称（或 expert_id）解析并保存专家组团（团长首位默认角色「团长」），返回 team_id 可直接 start_expert_team 真派发"},
		{Name: "delete_expert_team", Params: []string{"team_id", "id"}, Category: "experts", Availability: "implemented", Note: "删除自定义专家团；内置专家团拒绝删除"},
		{Name: "query_experts", Params: []string{"query", "department", "limit", "offset"}, Category: "experts", Availability: "implemented", Note: "查询内置+自定义专家/专家团与选择状态"},
		{Name: "expert_detail", Params: []string{"expert_id", "team_id"}, Category: "experts", Availability: "implemented"},
		{Name: "select_expert", Params: []string{"expert_id"}, Category: "experts", Availability: "implemented"},
		{Name: "summon_expert", Params: []string{"expert_id"}, Category: "experts", Availability: "implemented", Note: "选择专家并返回人设；真实执行走 new_window/send_instruction"},
		{Name: "set_ecosystem_selection", Params: []string{"expert_id", "skill_ids", "connector_ids", "library_item_ids"}, Category: "experts", Availability: "implemented"},
		{Name: "skill_library", Params: []string{}, Category: "skills", Availability: "implemented"},
		{Name: "set_skill_enabled", Params: []string{"skill_id", "agent", "enabled", "auto_match"}, Category: "skills", Availability: "implemented", Note: "双开关独立：enabled 控制是否可调用（全局/助理作用域）；auto_match 控制 description 自动匹配开关（关闭后仍可用 /name 显式调用）"},
		{Name: "select_agent_skill", Params: []string{"skill_id", "agent", "selected"}, Category: "skills", Availability: "implemented"},
		{Name: "select_skill", Params: []string{"skill_id", "selected"}, Category: "skills", Availability: "implemented"},
		{Name: "uninstall_skill", Params: []string{"skill_id", "force"}, Category: "skills", Availability: "implemented"},
		{Name: "install_skill_path", Params: []string{"path"}, Category: "skills", Availability: "implemented", Note: "从本地技能文件夹/.zip/SKILL.md 导入；校验 SKILL.md；脚本隔离且默认不启用"},
		{Name: "install_skill_file", Params: []string{"filename", "bytes", "content"}, Category: "skills", Availability: "implemented", Note: "从上传的 .zip 或 .md（base64/文本）导入；脚本隔离且默认不启用"},
		{Name: "install_skill_folder", Params: []string{"directory", "files"}, Category: "skills", Availability: "implemented", Note: "从本地文件夹路径或前端上传文件列表导入；脚本隔离且默认不启用"},
		{Name: "install_skill_git", Params: []string{"url", "subdirectory"}, Category: "skills", Availability: "implemented", Note: "浅克隆 Git 仓库（隐藏窗口、60s 超时）并校验 SKILL.md 导入；脚本隔离且默认不启用"},
		{Name: "skill_create", Params: []string{"name", "description", "content", "body", "instructions", "skill_md", "scope", "overwrite"}, Category: "skills", Availability: "implemented", Note: "文件系统技能（参考 dsh skill-filesystem）：创建 <scope>/<name>/SKILL.md，frontmatter 仅含 name+description，根目录一层发现，project>custom>user 优先级，非法跳过并警告；/name 显式调用 + description 自动匹配，双开关 enabled/auto_match 独立，正文每次重新读取"},
		{Name: "connector_directory", Params: []string{}, Category: "connectors", Availability: "implemented", Note: "内置 + 自定义连接器目录（密钥只回 set+掩码，不回显明文）"},
		{Name: "connector_create", Params: []string{"name", "url", "api_key", "description", "auth_header", "auth_prefix", "method"}, Category: "connectors", Availability: "implemented", Note: "创建自定义连接器：名称/URL 存 custom-connectors.json，api_key 仅以系统凭据库/DPAPI 加密落盘不回显；目录可启用/停用；工具 http_request 走真实 HTTP(S) 调用（mock TLS 上游已验），无密钥返回 pending_authorization 与下一步"},
		{Name: "save_connector", Params: []string{"connector_id", "values"}, Category: "connectors", Availability: "implemented"},
		{Name: "connect_connector", Params: []string{"connector_id"}, Category: "connectors", Availability: "implemented", Note: "有真实凭据则启用并返回 authorized/connected；无凭据/未授权返回 pending_authorization 与下一步"},
		{Name: "disconnect_connector", Params: []string{"connector_id"}, Category: "connectors", Availability: "implemented"},
		{Name: "delete_connector", Params: []string{"connector_id"}, Category: "connectors", Availability: "implemented"},
		{Name: "set_connector_policy", Params: []string{"scope", "key", "connector_id", "tool", "enabled"}, Category: "connectors", Availability: "implemented"},
		{Name: "call_connector_tool", Params: []string{"connector_id", "tool", "args", "scope", "key"}, Category: "connectors", Availability: "implemented", Note: "已配置且有真实凭据时走真实网络调用并回真实结果；无凭据/未授权返回 pending_authorization 与下一步；任务作用域 permission=ask 的写入类调用返回 waiting_approval + approval_id（不执行上游），10 分钟超时"},
		{Name: "mini_task_approval_list", Params: []string{"task_id"}, Category: "connectors", Availability: "implemented", Note: "列出桌面小程序任务审批（pending/executed/denied/expired/failed）并惰性结算超时项；参数只回摘要不回显敏感原文"},
		{Name: "mini_task_approval_decide", Params: []string{"approval_id", "decision"}, Category: "connectors", Availability: "implemented", Note: "批准（approve，执行真实连接器调用）或拒绝（deny，不执行）permission=ask 的挂起写入调用；重复/超时明确报错 approval_not_pending/approval_expired"},
		{Name: "select_connector", Params: []string{"connector_id", "selected"}, Category: "connectors", Availability: "implemented"},
		{Name: "list_library", Params: []string{"query"}, Category: "library", Availability: "implemented"},
		{Name: "search_library_hits", Params: []string{"query", "limit"}, Category: "library", Availability: "implemented"},
		{Name: "search_unified", Params: []string{"query", "limit", "sources"}, Category: "library", Availability: "implemented", Note: "统一全文+拼音搜索（产物/专家/技能/知识库）：全拼/首字母/汉字混合、多音字常见读音、精确>前缀>包含>拼音排序、来源标注；空查询 query_state=empty、超长 query_too_long；pinyin_coverage_stats 返回真实映射覆盖率统计"},
		{Name: "import_library_item", Params: []string{"name", "text", "path", "project_id"}, Category: "library", Availability: "implemented"},
		{Name: "delete_library_item", Params: []string{"item_id"}, Category: "library", Availability: "implemented"},
		{Name: "select_library_item", Params: []string{"item_id", "selected"}, Category: "library", Availability: "implemented"},
		{Name: "embedding_config", Params: []string{"action", "endpoint", "model", "enabled", "timeout_seconds"}, Category: "library", Availability: "implemented", Note: "读取/设置本地向量 embedding 配置（持久化 embedding-config.json）；设置时真实探测 endpoint，失败如实返回 probe.ok=false、effective_enabled=false、semantic_mode=local_tfidf_synonym 并自动回退 TF-IDF；配置损坏隔离为 .corrupt-<时间戳> 并标 recovered"},
		{Name: "generate_document", Params: []string{"format", "draft", "name"}, Category: "documents", Availability: "implemented", Note: "基础生成 docx/xlsx/pdf；PDF 支持中文（系统 TrueType 字体子集化嵌入 + ToUnicode，自读回校验），ASCII 走轻量 Helvetica；返回 base64、sha256 与解析后的 document"},
		{Name: "read_document", Params: []string{"name", "base64", "path"}, Category: "documents", Availability: "implemented", Note: "读取 docx/xlsx/pdf/txt/md（PDF 复用文本层提取；扫描件/加密件明确报错）"},
		{Name: "edit_document", Params: []string{"name", "base64", "path", "from", "to"}, Category: "documents", Availability: "implemented", Note: "按纯文本查找替换并重新生成同格式文档（支持中文 PDF；不保留复杂样式/公式）"},
		{Name: "skill_market_install", Params: []string{"market_id", "id", "query"}, Category: "skills", Availability: "implemented", Note: "从 skills.sh 技能市场/GitHub 公开仓库真实下载文本技能包并落盘（market_id 可传 owner/repo/skill_id 或关键词）；不下载/不执行可执行脚本，脚本默认不启用；源不可达/需授权明确报错与下一步"},
		{Name: "update_all_skills", Params: []string{}, Category: "skills", Availability: "implemented", Note: "重新拉取 Git 来源/重新下载市场来源技能，比较 revision 后原子更新；本地 folder/zip/file 来源如实 skipped；结果逐项列在 results"},
		{Name: "download_expert", Params: []string{"expert_id", "id"}, Category: "experts", Availability: "implemented", Note: "按 agency-agents-zh 远程专家 ID 真实下载 Markdown 并缓存到 experts-state.json（标注来源）；内置/自定义专家返回无需下载；无远程来源或不可达明确报错"},
		{Name: "delete_expert_cache", Params: []string{"expert_id", "id"}, Category: "experts", Availability: "implemented", Note: "删除本机远程专家缓存并清理置顶/使用统计；内置专家/自定义专家/不存在缓存明确拒绝"},
		{Name: "start_expert_team", Params: []string{"team_id", "id", "goal", "input", "model", "channel_id", "request_id", "timeout_seconds", "max_concurrency"}, Category: "experts", Availability: "implemented", Note: "为团内每位专家创建真实会话并派发已配置模型执行（每人一个 task_id，可用 read_result/wait_complete/cancel_expert_team 取结果/取消）；支持超时、并发上限、单成员失败隔离；无执行器/无可用模型如实报错"},
		{Name: "cancel_expert_team", Params: []string{"run_id", "request_id"}, Category: "experts", Availability: "implemented", Note: "取消正在执行的专家团任务并落盘状态（未命中运行中任务时如实报错）"},
		{Name: "run_sandbox_task", Params: []string{"kind", "expert_id", "skill_id", "id", "task_id", "script", "script_path", "args", "timeout_seconds", "resource", "conflict", "wait"}, Category: "experts", Availability: "implemented", Note: "专家/技能本地脚本执行沙箱：硬超时杀进程树、取消真终止、输出有界并脱敏、产物登记 path/size/sha256、同 resource 排队或 conflict 报错；可查询状态/产物"},
		{Name: "cancel_sandbox_task", Params: []string{"run_id"}, Category: "experts", Availability: "implemented", Note: "取消排队或运行中的沙箱任务并终止进程树"},
		// BATCH18: 兼容别名元数据补齐（此前仅在 actionExecute 分发，现与 canonical 行动作同时出现在 list_actions）。
		{Name: "run_expert_script", Params: []string{"kind", "expert_id", "skill_id", "id", "task_id", "script", "script_path", "args", "timeout_seconds", "resource", "conflict", "wait"}, Category: "experts", Availability: "implemented", Note: "兼容别名，canonical 为 run_sandbox_task；语义完全等价（专家本地脚本沙箱执行）"},
		{Name: "run_skill_script", Params: []string{"kind", "expert_id", "skill_id", "id", "task_id", "script", "script_path", "args", "timeout_seconds", "resource", "conflict", "wait"}, Category: "experts", Availability: "implemented", Note: "兼容别名，canonical 为 run_sandbox_task；语义完全等价（技能本地脚本沙箱执行）"},
		{Name: "cancel_sandbox_run", Params: []string{"run_id"}, Category: "experts", Availability: "implemented", Note: "兼容别名，canonical 为 cancel_sandbox_task；语义完全等价（取消失败/排队沙箱任务）"},
		{Name: "sandbox_task_status", Params: []string{"run_id", "task_id"}, Category: "experts", Availability: "implemented", Note: "查询单次沙箱任务状态、error_code、有界输出与产物登记"},
		{Name: "list_sandbox_tasks", Params: []string{"limit"}, Category: "experts", Availability: "implemented", Note: "列出最近沙箱任务运行记录"},
		{Name: "set_skill_scripts_enabled", Params: []string{"skill_id", "id", "enabled"}, Category: "skills", Availability: "implemented", Note: "显式启用/禁用已安装技能包内的脚本（默认仍不启用；启用后仅允许执行清单内的脚本）"},
		{Name: "delegate_task", Params: []string{"task_id", "goal", "main_model", "children", "max_depth", "max_dispatches", "max_tokens"}, Category: "experts", Availability: "implemented", Note: "多模型派活：一个任务一个主模型，可派多子模型，子模型可再派一层孙模型封顶；只允许已接通模型；数量/用量上限可配置；同层消息仅经父级按 seq 转发"},
		{Name: "delegation_status", Params: []string{"run_id", "task_id"}, Category: "experts", Availability: "implemented", Note: "查询多模型派活运行记录、节点状态、转发记录与用量"},
		{Name: "list_delegation_runs", Params: []string{"limit"}, Category: "experts", Availability: "implemented", Note: "列出最近多模型派活运行记录"},
		{Name: "delegation_config", Params: []string{"set", "max_depth", "max_dispatches", "max_tokens"}, Category: "experts", Availability: "implemented", Note: "读取/设置派活层级（0..2，默认 2）、派活总数上限与累计 token 上限并落盘 delegation-runs.json.config.json"},
		{Name: "orchestration_agents", Params: []string{}, Category: "experts", Availability: "implemented", Note: "探测编排派发目标：已安装 CLI（codex/claude/antigravity，codex 可走 Magpie 网关）+ 已接通模型通道，真实可用性不伪造"},
		{Name: "orchestration_run_create", Params: []string{"goal", "project_dir", "project_id"}, Category: "experts", Availability: "implemented", Note: "总控模型拆解目标为子任务 DAG，就绪任务无上限并发派发到 CLI/模型，per-task git worktree 隔离（非 git 独立子目录），全成功才合并回主工作区并生成汇总报告；project_id 时项目分工 role 目标优先"},
		{Name: "orchestration_run_list", Params: []string{}, Category: "experts", Availability: "implemented", Note: "列出编排运行（成功/失败/运行中计数与汇总首行）"},
		{Name: "orchestration_run_get", Params: []string{"run_id"}, Category: "experts", Availability: "implemented", Note: "读取编排运行全量状态：子任务 DAG、日志、改动文件、汇总报告"},
		{Name: "orchestration_task_retry", Params: []string{"run_id", "task_id"}, Category: "experts", Availability: "implemented", Note: "失败子任务同指派重试并解阻塞全部后代"},
		{Name: "orchestration_task_reassign", Params: []string{"run_id", "task_id", "target_id"}, Category: "experts", Availability: "implemented", Note: "失败/阻塞子任务改派到可用目标并解阻塞全部后代"},
		{Name: "orchestration_task_kill", Params: []string{"run_id", "task_id"}, Category: "experts", Availability: "implemented", Note: "终止子任务进程树（Windows taskkill /T /F 隐藏窗口）"},
		{Name: "orchestration_task_output", Params: []string{"run_id", "task_id"}, Category: "experts", Availability: "implemented", Note: "读取已结算子任务保存的输出/日志/改动（终端消失后仍可读）"},
		{Name: "orchestration_run_resume", Params: []string{"run_id"}, Category: "experts", Availability: "implemented", Note: "断点续跑：恢复 supervisor 继续未完成子任务，已完成不重跑"},
		{Name: "update_status", Params: []string{}, Category: "desktop", Availability: "implemented", Note: "只读既有在线更新服务状态：当前版本/最新版/差分可用/下载进度/阶段/错误；更新服务未装配或无更新源如实报错"},
		{Name: "update_check", Params: []string{"timeout_seconds"}, Category: "desktop", Availability: "implemented", Note: "只触发既有 updater.check 拉取官方更新清单并回读状态；网络/清单错误如实报错"},
		{Name: "update_download", Params: []string{}, Category: "desktop", Availability: "implemented", Note: "校验阶段后只触发既有 updater.download（含差分适用性判定/全量回退、SHA-256 校验、断点续传、磁盘空间预检、并发合并）；状态含 downloaded/total/speed/resumable/error_code"},
		{Name: "update_cancel_download", Params: []string{}, Category: "desktop", Availability: "implemented", Note: "取消进行中的更新下载（context 传播终止上游请求），保留 .part 供下次 update_download 续传；无下载任务时如实报错"},
		{Name: "update_install", Params: []string{}, Category: "desktop", Availability: "implemented", Note: "校验待安装更新包后只触发既有 updater.install，并回读 update-result.json 真实落盘结果"},
		{Name: "probe_filesystem", Params: []string{"path", "limit"}, Category: "desktop", Availability: "implemented", Note: "白名单目录只读元数据探针：禁止 .. 越界、UNC/设备路径与符号链接逃逸；跳过密钥/凭据类敏感文件，不读取文件内容"},
		{Name: "probe_filesystem_write", Params: []string{"path", "content", "overwrite"}, Category: "desktop", Availability: "implemented", Note: "白名单根目录单文件写探针（≤4096 字节）：禁止越界/链接逃逸/敏感文件名，默认不覆盖，写后回读 SHA-256 校验；不提供删除/执行/任意路径写入"},
		{Name: "desktop_session", Params: []string{}, Category: "desktop", Availability: "implemented", Note: "只读桌面状态：单实例互斥量/可见「研伴」窗口/微信登录态/进程版本；不提供窗口控制或远程接管"},
		{Name: "desktop_control", Params: []string{"action", "enabled", "task_id", "perform", "kind", "x", "y", "button", "delta", "text", "key", "id", "confirm_id", "approve"}, Category: "desktop", Availability: "implemented", Note: "真电脑操控（复用现有 Windows PowerShell+user32 截屏/SendInput 驱动）：status 只读；authorize/begin/stop/capture/perform/confirm 受权限档约束（readonly 拒绝、ask 挂起审批、allow_all 执行）；默认未授权、待命态零捕获、危险动作需 confirm、驱动不可用如实报错"},
		{Name: "browser_search", Params: []string{"query", "limit"}, Category: "browser", Availability: "implemented", Note: "Bing 搜索（HTML/DOM 文本解析，无截图）：返回 results[{title,url,snippet}]；网络失败/验证码拦截明确报错，摘要脱敏限长"},
		{Name: "browser_read_page", Params: []string{"url", "max_chars"}, Category: "browser", Availability: "implemented", Note: "抓取 http/https HTML 页面并抽取 title/description/正文文本（无截图）；正文限长（默认 4000、最大 20000 字）并复用 Redact 脱敏；非 HTML/非 UTF-8/网络失败明确报错"},
		{Name: "export_user_data", Params: []string{"out_path"}, Category: "data", Availability: "implemented", Note: "导出用户数据 zip+manifest（格式版本、创建时间、包含范围、逐文件 size/sha256；*.dpapi/cli-auth/connectors-state/voice 权重等密钥凭据类默认不导出并在 manifest.excluded 明标）"},
		{Name: "validate_user_backup", Params: []string{"path"}, Category: "data", Availability: "implemented", Note: "导入前校验备份包：zip 有效性、包/文件大小上限、路径穿越、manifest 与条目一一对应、size/SHA256；不改动现有数据"},
		{Name: "validate_user_backup_bytes", Params: []string{"name", "base64"}, Category: "data", Availability: "implemented", Note: "文件选择器导入校验：所选 zip 字节暂存后走同一校验管线，不改动现有数据"},
		{Name: "restore_user_backup_bytes", Params: []string{"name", "base64"}, Category: "data", Availability: "implemented", Note: "文件选择器导入恢复：所选 zip 字节暂存后走同一恢复管线，失败自动回滚"},
		{Name: "clear_user_data", Params: []string{"confirm"}, Category: "data", Availability: "implemented", Note: "清空全部对话、项目与本地记忆（设置/备份/审计日志保留），需 confirm=true，写 data-clear-log.json 并回计数"},
		{Name: "restore_user_backup", Params: []string{"path"}, Category: "data", Availability: "implemented", Note: "暂存校验后逐文件原子替换；失败自动回滚到恢复前字节状态，回滚失败明确 backup_rollback_failed 与人工恢复下一步；恢复后损坏 JSON 走各 Store 既有 fail-closed 隔离"},
		{Name: "pinyin_coverage", Params: []string{}, Category: "library", Availability: "implemented", Note: "读取内置拼音映射真实覆盖率统计：收录汉字/音节/多音字、常用字基准覆盖数与百分比、数据来源/许可/规则型边界说明"},
		{Name: "redact_eval", Params: []string{}, Category: "privacy", Availability: "implemented", Note: "运行脱敏语料评测集并返回敏感命中/漏报、正常误报统计与样本名（不回传原文）；规则型非 NER，边界如实标注"},
		{Name: "call_ledger", Params: []string{"kind", "provider", "model", "connector_id", "status", "task", "since_ms", "limit"}, Category: "observability", Availability: "implemented", Note: "统一外部调用账本查询：连接器/模型调用 provider/model/耗时/状态/错误码/token用量（无真实usage=unknown不编造）/尝试与重试次数；条数+字节双上限裁剪最旧；不记录key/凭据/参数/响应体"},
	}
	rows = append(rows, personalCtxActionMetas()...)
	rows = append(rows, unavailableEcosystemActions()...)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		m := map[string]any{"name": r.Name, "action": r.Name, "params": r.Params, "category": r.Category, "availability": r.Availability}
		if r.Note != "" {
			m["note"] = r.Note
		}
		out = append(out, m)
	}
	return out
}

type idAlias struct {
	ConnectorID string `json:"connector_id"`
	ID          string `json:"id"`
}

func pickID(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func errWith(code, msg string) error {
	if code == "" {
		return errors.New(msg)
	}
	return fmt.Errorf("%s: %s", code, msg)
}

func (s *ecosystemService) decode(raw json.RawMessage, v any) error {
	if err := roomArgs(raw, v); err != nil {
		return errors.New("invalid ecosystem action arguments")
	}
	return nil
}

// legacyActionDispatch 保留历史列表（BATCH16 起实际入口在 wails_permission.go 的 action/actionExecute，
// 统一先过权限门再分发，包括 desktop_control）。此函数不再被调用，仅保留兼容参考。
func (s *ecosystemService) legacyActionDispatch(actor, name string, raw json.RawMessage) (any, bool, error) {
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
		return s.actionCallConnectorTool(raw)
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
	default:
		return nil, false, nil
	}
}

func (s *ecosystemService) actionQueryExperts(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query      json.RawMessage `json:"query"`
		Search     string          `json:"search"`
		Department string          `json:"department"`
		Limit      int             `json:"limit"`
		Offset     int             `json:"offset"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
	}
	q, dept := strings.TrimSpace(in.Search), strings.TrimSpace(in.Department)
	limit, offset := in.Limit, in.Offset
	if len(in.Query) > 0 && string(bytes.TrimSpace(in.Query)) != "null" {
		var str string
		if json.Unmarshal(in.Query, &str) == nil {
			q = strings.TrimSpace(str)
		} else {
			var obj struct {
				Query      string `json:"query"`
				Search     string `json:"search"`
				Department string `json:"department"`
				Limit      int    `json:"limit"`
				Offset     int    `json:"offset"`
			}
			if json.Unmarshal(in.Query, &obj) != nil {
				return nil, true, errors.New("invalid expert query")
			}
			if obj.Query != "" {
				q = strings.TrimSpace(obj.Query)
			}
			if obj.Search != "" {
				q = strings.TrimSpace(obj.Search)
			}
			if obj.Department != "" {
				dept = strings.TrimSpace(obj.Department)
			}
			if obj.Limit > 0 {
				limit = obj.Limit
			}
			if obj.Offset > 0 {
				offset = obj.Offset
			}
		}
	}
	if len([]rune(q)) > unifiedSearchMaxQueryRunes {
		return nil, true, errWith("query_too_long", "搜索词过长（最多 128 个字）")
	}
	if len([]rune(dept)) > 80 || offset < 0 {
		return nil, true, errors.New("invalid expert query")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	expertSt, _, _, e := s.expertState()
	if e != nil {
		return nil, true, e
	}
	views, teams := s.experts.catalog(expertSt, q)
	filtered := views
	if dept != "" {
		filtered = make([]expertView, 0, len(views))
		for _, v := range views {
			if v.Department == dept {
				filtered = append(filtered, v)
			}
		}
		teams = []expertTeam{}
	}
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := filtered[offset:end]
	teamPage := teams
	s.mu.Lock()
	st, se := s.loadStateLocked()
	s.mu.Unlock()
	if se != nil {
		return nil, true, se
	}
	resp := map[string]any{
		"experts": page, "teams": teamPage, "total": total, "offset": offset, "limit": limit,
		"selection": st.Selection, "search_source": "experts",
	}
	if s.experts != nil {
		for k, v := range s.experts.recoveredStatus() {
			resp[k] = v
		}
	}
	return resp, true, nil
}

func (s *ecosystemService) actionExpertDetail(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
		TeamID   string `json:"team_id"`
		Team     string `json:"team"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ExpertID, in.ID)
	teamID := pickID(in.TeamID, in.Team)
	if teamID != "" {
		t, ok, e := s.resolveTeamDef(teamID)
		if e != nil {
			return nil, true, e
		}
		if !ok {
			return nil, true, errors.New("expert team not found")
		}
		return map[string]any{"team": t}, true, nil
	}
	if id == "" || id == "general" {
		return map[string]any{"expert": map[string]any{"id": "general", "name": "通用助理", "builtin": false}}, true, nil
	}
	def, ok, e := s.resolveExpertDef(id)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("expert not found")
	}
	_, views, _, e := s.expertState()
	if e != nil {
		return nil, true, e
	}
	for _, v := range views {
		if v.ID == id {
			return map[string]any{"expert": v}, true, nil
		}
	}
	return map[string]any{"expert": def}, true, nil
}

func (s *ecosystemService) actionSelectExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ExpertID, in.ID)
	if id == "" {
		id = "general"
	}
	if id != "general" {
		if _, ok, e := s.resolveExpertDef(id); e != nil {
			return nil, true, e
		} else if !ok {
			return nil, true, errors.New("expert not found")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	st.Selection.ExpertID = id
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return s.buildSnapshotLocked(st), true, nil
}

func (s *ecosystemService) actionSummonExpert(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID string `json:"expert_id"`
		ID       string `json:"id"`
		TeamID   string `json:"team_id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ExpertID, in.ID)
	teamID := strings.TrimSpace(in.TeamID)
	if teamID != "" {
		// Team summon selects the leader and records all members as recently used.
		team, ok, e := s.resolveTeamDef(teamID)
		if e != nil {
			return nil, true, e
		}
		if !ok || len(team.Members) == 0 {
			return nil, true, errors.New("expert team not found")
		}
		id = team.Members[0].ExpertID
		if s.experts != nil {
			s.experts.mu.Lock()
			st, e := s.experts.read()
			if e == nil {
				now := s.clock().UnixMilli()
				for _, m := range team.Members {
					st.LastUsed[m.ExpertID] = now
					st.UseCount[m.ExpertID]++
				}
				_ = s.experts.write(st)
			}
			s.experts.mu.Unlock()
		}
	} else {
		def, ok, e := s.resolveExpertDef(id)
		if e != nil {
			return nil, true, e
		}
		if !ok {
			return nil, true, errors.New("expert not found")
		}
		if s.experts != nil {
			s.experts.mu.Lock()
			st, e := s.experts.read()
			if e == nil {
				now := s.clock().UnixMilli()
				st.LastUsed[def.ID] = now
				st.UseCount[def.ID]++
				_ = s.experts.write(st)
			}
			s.experts.mu.Unlock()
		}
	}
	if id == "" {
		return nil, true, errors.New("expert not found")
	}
	def, ok, e := s.resolveExpertDef(id)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("expert not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	st.Selection.ExpertID = def.ID
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	example := ""
	return map[string]any{
		"status": "selected", "ready_for_model": true,
		"expert":           map[string]any{"id": def.ID, "name": def.Name, "department": def.Department, "persona": def.Persona, "deliverables": def.Deliverables},
		"example_question": example, "selection": st.Selection,
		"note": "已选择专家并持久化；真实模型/CLI 执行请调用 new_window 或 send_instruction，未显式传 expert_id 时自动使用此选择",
	}, true, nil
}

func (s *ecosystemService) actionSetSelection(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ExpertID       *string   `json:"expert_id"`
		SkillIDs       *[]string `json:"skill_ids"`
		ConnectorIDs   *[]string `json:"connector_ids"`
		LibraryItemIDs *[]string `json:"library_item_ids"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	next := st
	if in.ExpertID != nil {
		next.Selection.ExpertID = strings.TrimSpace(*in.ExpertID)
		if next.Selection.ExpertID == "" {
			next.Selection.ExpertID = "general"
		}
	}
	if in.SkillIDs != nil {
		next.Selection.SkillIDs = uniqStrings(*in.SkillIDs)
	}
	if in.ConnectorIDs != nil {
		next.Selection.ConnectorIDs = uniqStrings(*in.ConnectorIDs)
	}
	if in.LibraryItemIDs != nil {
		next.Selection.LibraryItemIDs = uniqStrings(*in.LibraryItemIDs)
	}
	if e := s.validateSelection(&next); e != nil {
		return nil, true, e
	}
	if e := s.saveStateLocked(next); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return s.buildSnapshotLocked(next), true, nil
}

func (s *ecosystemService) actionSkillLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query  string `json:"query"`
		Search string `json:"search"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
	}
	query := pickID(in.Query, in.Search)
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	rows, e := s.installedSkillRows(st)
	if e != nil {
		return nil, true, e
	}
	warnings := []string{}
	if s.fsSkills != nil {
		_, warnings = s.fsSkills.scan()
	}
	agents := []map[string]any{}
	for scope, ids := range st.SkillPolicy.SelectedAgents {
		agents = append(agents, map[string]any{"scope": scope, "skill_ids": ids})
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i]["scope"].(string) < agents[j]["scope"].(string) })
	resp := map[string]any{
		"skills": rows, "installed": rows, "selection": st.Selection,
		"policy": st.SkillPolicy, "agents": agents,
		"warnings":      warnings,
		"search_source": "skills", "query_state": "empty",
	}
	if strings.TrimSpace(query) == "" {
		return resp, true, nil
	}
	qInfo := newSearchQueryInfo(query)
	if qInfo.TooLong {
		return nil, true, errWith("query_too_long", "搜索词过长（最多 128 个字）")
	}
	type rankedRow struct {
		row   map[string]any
		score int
	}
	ranked := make([]rankedRow, 0, len(rows))
	strSlice := func(v any) string {
		switch xs := v.(type) {
		case []string:
			return strings.Join(xs, "\n")
		case []any:
			parts := make([]string, 0, len(xs))
			for _, x := range xs {
				parts = append(parts, fmt.Sprint(x))
			}
			return strings.Join(parts, "\n")
		default:
			return ""
		}
	}
	for _, row := range rows {
		m := qInfo.Match(
			searchField{Name: "name", Text: fmt.Sprint(row["name"]), Weight: 20},
			searchField{Name: "id", Text: fmt.Sprint(row["id"]), Weight: 5},
			searchField{Name: "description", Text: fmt.Sprint(row["description"]), Weight: 0},
			searchField{Name: "source", Text: fmt.Sprint(row["source"]), Weight: 0},
			searchField{Name: "source_location", Text: fmt.Sprint(row["source_location"]), Weight: 0},
			searchField{Name: "files", Text: strSlice(row["files"]), Weight: 0},
			searchField{Name: "scripts", Text: strSlice(row["scripts"]), Weight: 0},
		)
		if m.Score == 0 {
			continue
		}
		cp := map[string]any{}
		for k, v := range row {
			cp[k] = v
		}
		cp["match_kind"], cp["match_field"], cp["search_source"], cp["match_score"] = m.Kind, m.Field, "skills", m.Score
		ranked = append(ranked, rankedRow{row: cp, score: m.Score})
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	filtered := make([]map[string]any, 0, len(ranked))
	for _, r := range ranked {
		filtered = append(filtered, r.row)
	}
	resp["skills"], resp["installed"] = filtered, filtered
	resp["count"] = len(filtered)
	resp["query_state"] = "ok"
	return resp, true, nil
}

func (s *ecosystemService) actionSetSkillEnabled(raw json.RawMessage) (any, bool, error) {
	var in struct {
		SkillID   string `json:"skill_id"`
		ID        string `json:"id"`
		Agent     string `json:"agent"`
		Enabled   *bool  `json:"enabled"`
		AutoMatch *bool  `json:"auto_match"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.SkillID, in.ID)
	if id == "" || (in.Enabled == nil && in.AutoMatch == nil) {
		return nil, true, errors.New("skill_id and enabled (or auto_match) are required")
	}
	agent := strings.TrimSpace(in.Agent)
	if agent != "" {
		if e := validateAgentScope(agent); e != nil {
			return nil, true, e
		}
	}
	if e := s.validateSkillID(id); e != nil {
		return nil, true, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	autoMatch := true
	if in.Enabled != nil {
		if agent == "" {
			if *in.Enabled {
				st.SkillPolicy.Disabled = removeString(st.SkillPolicy.Disabled, id)
			} else if !hasString(st.SkillPolicy.Disabled, id) {
				st.SkillPolicy.Disabled = uniqStrings(append(st.SkillPolicy.Disabled, id))
			}
		} else {
			list := st.SkillPolicy.DisabledAgents[agent]
			if *in.Enabled {
				list = removeString(list, id)
			} else if !hasString(list, id) {
				list = uniqStrings(append(list, id))
			}
			if len(list) == 0 {
				delete(st.SkillPolicy.DisabledAgents, agent)
			} else {
				st.SkillPolicy.DisabledAgents[agent] = list
			}
		}
	}
	if in.AutoMatch != nil {
		// 自动匹配开关独立于 enabled（全局生效，不按 agent 区分）。
		if *in.AutoMatch {
			st.SkillPolicy.AutoMatchDisabled = removeString(st.SkillPolicy.AutoMatchDisabled, id)
		} else if !hasString(st.SkillPolicy.AutoMatchDisabled, id) {
			st.SkillPolicy.AutoMatchDisabled = uniqStrings(append(st.SkillPolicy.AutoMatchDisabled, id))
		}
		autoMatch = *in.AutoMatch
	} else {
		autoMatch = !hasString(st.SkillPolicy.AutoMatchDisabled, id)
	}
	enabled := !hasString(st.SkillPolicy.Disabled, id)
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return map[string]any{"ok": true, "skill_id": id, "agent": agent, "enabled": enabled, "auto_match": autoMatch,
		"policy": st.SkillPolicy, "snapshot": s.buildSnapshotLocked(st)}, true, nil
}

func (s *ecosystemService) actionSelectAgentSkill(raw json.RawMessage) (any, bool, error) {
	var in struct {
		SkillID  string `json:"skill_id"`
		ID       string `json:"id"`
		Agent    string `json:"agent"`
		Selected *bool  `json:"selected"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.SkillID, in.ID)
	agent := strings.TrimSpace(in.Agent)
	if id == "" || agent == "" || in.Selected == nil {
		return nil, true, errors.New("skill_id, agent and selected are required")
	}
	if e := validateAgentScope(agent); e != nil {
		return nil, true, e
	}
	if e := s.validateSkillID(id); e != nil {
		return nil, true, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	list := st.SkillPolicy.SelectedAgents[agent]
	if *in.Selected {
		if !hasString(list, id) {
			list = uniqStrings(append(list, id))
		}
	} else {
		list = removeString(list, id)
	}
	if len(list) == 0 {
		delete(st.SkillPolicy.SelectedAgents, agent)
	} else {
		st.SkillPolicy.SelectedAgents[agent] = list
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return map[string]any{"ok": true, "skill_id": id, "agent": agent, "selected": *in.Selected,
		"policy": st.SkillPolicy, "snapshot": s.buildSnapshotLocked(st)}, true, nil
}

func (s *ecosystemService) actionSelectSkill(raw json.RawMessage) (any, bool, error) {
	var in struct {
		SkillID  string `json:"skill_id"`
		ID       string `json:"id"`
		Selected *bool  `json:"selected"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.SkillID, in.ID)
	if id == "" {
		return nil, true, errors.New("skill_id is required")
	}
	selected := true
	if in.Selected != nil {
		selected = *in.Selected
	}
	if e := s.validateSkillID(id); e != nil {
		return nil, true, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	if selected {
		if !hasString(st.Selection.SkillIDs, id) {
			st.Selection.SkillIDs = uniqStrings(append(st.Selection.SkillIDs, id))
		}
	} else {
		st.Selection.SkillIDs = removeString(st.Selection.SkillIDs, id)
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return s.buildSnapshotLocked(st), true, nil
}

func (s *ecosystemService) actionUninstallSkill(raw json.RawMessage) (any, bool, error) {
	var in struct {
		SkillID string `json:"skill_id"`
		ID      string `json:"id"`
		Force   bool   `json:"force"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.SkillID, in.ID)
	if id == "" {
		return nil, true, errors.New("skill_id is required")
	}
	if s.skills == nil && s.fsSkills == nil {
		return nil, true, errors.New("skills unavailable")
	}
	var info installedSkillInfo
	var fsMeta filesystemSkillMeta
	var e error
	if s.skills != nil {
		info, e = s.skills.uninstall(id, in.Force)
		if errors.Is(e, os.ErrNotExist) && s.fsSkills != nil {
			// BATCH13: 文件系统技能（skill_create 等）从受管根目录真实删除。
			fsMeta, e = s.removeFilesystemSkill(id)
			if e == nil {
				info = installedSkillInfo{ID: fsMeta.ID, Name: fsMeta.Name, Description: fsMeta.Description,
					Source: "filesystem/" + fsMeta.Scope, SourceKind: "filesystem", SourceLocation: fsMeta.Path, Revision: fsMeta.SHA256}
			}
		}
	} else {
		fsMeta, e = s.removeFilesystemSkill(id)
		if e == nil {
			info = installedSkillInfo{ID: fsMeta.ID, Name: fsMeta.Name, Description: fsMeta.Description,
				Source: "filesystem/" + fsMeta.Scope, SourceKind: "filesystem", SourceLocation: fsMeta.Path, Revision: fsMeta.SHA256}
		}
	}
	if e != nil {
		if errors.Is(e, os.ErrNotExist) {
			return nil, true, errors.New("skill not installed")
		}
		return nil, true, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	st.Selection.SkillIDs = removeString(st.Selection.SkillIDs, id)
	st.SkillPolicy.Disabled = removeString(st.SkillPolicy.Disabled, id)
	st.SkillPolicy.AutoMatchDisabled = removeString(st.SkillPolicy.AutoMatchDisabled, id)
	for agent, list := range st.SkillPolicy.DisabledAgents {
		if list = removeString(list, id); len(list) == 0 {
			delete(st.SkillPolicy.DisabledAgents, agent)
		} else {
			st.SkillPolicy.DisabledAgents[agent] = list
		}
	}
	for agent, list := range st.SkillPolicy.SelectedAgents {
		if list = removeString(list, id); len(list) == 0 {
			delete(st.SkillPolicy.SelectedAgents, agent)
		} else {
			st.SkillPolicy.SelectedAgents[agent] = list
		}
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("skill removed but ecosystem state could not be saved")
	}
	return map[string]any{"ok": true, "uninstalled": id, "skill": info, "selection": st.Selection}, true, nil
}

func (s *ecosystemService) actionConnectorDirectory(raw json.RawMessage) (any, bool, error) {
	var in struct{}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	rows, e := s.connectorViews(st)
	if e != nil {
		return nil, true, e
	}
	resp := map[string]any{"connectors": rows, "selection": st.Selection.ConnectorIDs}
	if s.connectors != nil {
		for k, v := range s.connectors.recoveredStatus() {
			resp[k] = v
		}
	}
	return resp, true, nil
}

func (s *ecosystemService) actionSaveConnector(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ConnectorID string            `json:"connector_id"`
		ID          string            `json:"id"`
		Values      map[string]string `json:"values"`
		Config      json.RawMessage   `json:"config"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id, values := pickID(in.ConnectorID, in.ID), in.Values
	if len(in.Config) > 0 && string(bytes.TrimSpace(in.Config)) != "null" {
		var cfg struct {
			ConnectorID string            `json:"connector_id"`
			ID          string            `json:"id"`
			Values      map[string]string `json:"values"`
		}
		if err := json.Unmarshal(in.Config, &cfg); err != nil {
			return nil, true, errors.New("invalid connector config")
		}
		if id == "" {
			id = pickID(cfg.ConnectorID, cfg.ID)
		}
		if values == nil {
			values = cfg.Values
		}
	}
	if id == "" || values == nil {
		return nil, true, errors.New("connector_id and values are required")
	}
	if s.connectors == nil {
		return nil, true, errors.New("connectors unavailable")
	}
	view, reason, msg, e := s.connectors.configure(id, values)
	if e != nil {
		if reason == "not_found" {
			return nil, true, errors.New("connector not found")
		}
		return nil, true, e
	}
	if reason != "" {
		return nil, true, errWith(reason, msg)
	}
	rows, _ := s.connectorViews(emptyEcosystemState())
	return map[string]any{"ok": true, "connector": view, "connectors": rows}, true, nil
}

func (s *ecosystemService) actionConnectConnector(raw json.RawMessage) (any, bool, error) {
	var in idAlias
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ConnectorID, in.ID)
	if id == "" {
		return nil, true, errors.New("connector_id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, e := s.connectorPendingLocked(id)
	if e != nil {
		return nil, true, e
	}
	if p.View.Authorized {
		updated, reason, msg, e := s.connectors.setEnabled(id, true)
		if e != nil {
			return nil, true, e
		}
		if reason != "" {
			return nil, true, errWith(reason, msg)
		}
		return map[string]any{
			"status": "authorized", "connected": true, "authorized": true, "enabled": updated.Enabled,
			"connector_id": id, "connector_name": updated.Name, "auth_type": updated.AuthType,
			"configured": updated.Configured, "connector": updated, "next_step": updated.NextStep,
		}, true, nil
	}
	// 无凭据/未授权：保持 pending_authorization，绝不假报已连接。
	out := map[string]any{
		"status": "pending_authorization", "connected": false, "authorized": false,
		"connector_id": p.ConnectorID, "connector_name": p.Connector, "auth_type": p.AuthType,
		"configured": p.View.Configured, "enabled": p.View.Enabled,
		"reason": p.Reason, "message": p.Message, "next_step": p.NextStep,
		"connector": p.View,
	}
	if p.AuthorizeURL != "" {
		out["authorize_url"] = p.AuthorizeURL
		out["state"] = p.State
	}
	return out, true, nil
}

func (s *ecosystemService) actionDisconnectConnector(raw json.RawMessage) (any, bool, error) {
	var in idAlias
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ConnectorID, in.ID)
	if id == "" {
		return nil, true, errors.New("connector_id is required")
	}
	if s.connectors == nil {
		return nil, true, errors.New("connectors unavailable")
	}
	view, reason, msg, e := s.connectors.setEnabled(id, false)
	if e != nil {
		return nil, true, e
	}
	if reason != "" {
		return nil, true, errWith(reason, msg)
	}
	return map[string]any{"ok": true, "connected": false, "connector": view}, true, nil
}

func (s *ecosystemService) actionDeleteConnector(raw json.RawMessage) (any, bool, error) {
	var in idAlias
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ConnectorID, in.ID)
	if id == "" {
		return nil, true, errors.New("connector_id is required")
	}
	if s.connectors == nil {
		return nil, true, errors.New("connectors unavailable")
	}
	rows, e := s.connectors.deleteState(id)
	if e != nil {
		if e.Error() == "connector not found" {
			return nil, true, errors.New("connector not found")
		}
		return nil, true, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	st.Selection.ConnectorIDs = removeString(st.Selection.ConnectorIDs, id)
	kept := st.ConnectorPolicy[:0]
	for _, p := range st.ConnectorPolicy {
		if p.ConnectorID != id {
			kept = append(kept, p)
		}
	}
	st.ConnectorPolicy = kept
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("connector deleted but ecosystem state could not be saved")
	}
	return map[string]any{"ok": true, "deleted": id, "connectors": rows, "selection": st.Selection}, true, nil
}

func (s *ecosystemService) actionSetConnectorPolicy(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Scope       string `json:"scope"`
		Key         string `json:"key"`
		ConnectorID string `json:"connector_id"`
		ID          string `json:"id"`
		Tool        string `json:"tool"`
		Enabled     *bool  `json:"enabled"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	cid := pickID(in.ConnectorID, in.ID)
	if cid == "" || in.Enabled == nil {
		return nil, true, errors.New("connector_id and enabled are required")
	}
	if ok, ce := s.connectorExists(cid); ce != nil || !ok {
		if ce != nil {
			return nil, true, ce
		}
		return nil, true, errors.New("connector not found")
	}
	scope, key, tool := strings.TrimSpace(in.Scope), strings.TrimSpace(in.Key), strings.TrimSpace(in.Tool)
	if scope == "" {
		scope = "global"
	}
	if !validPolicyToken(scope, false, 128) || !validPolicyToken(key, true, 256) || !validPolicyToken(tool, true, 128) {
		return nil, true, errors.New("invalid connector policy scope/key/tool")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	entry := connectorPolicyEntry{Scope: scope, Key: key, ConnectorID: cid, Tool: tool, Enabled: *in.Enabled}
	updated := false
	for i := range st.ConnectorPolicy {
		p := &st.ConnectorPolicy[i]
		if p.Scope == scope && p.Key == key && p.ConnectorID == cid && p.Tool == tool {
			p.Enabled = *in.Enabled
			updated = true
			break
		}
	}
	if !updated {
		st.ConnectorPolicy = append(st.ConnectorPolicy, entry)
	}
	if len(st.ConnectorPolicy) > 1000 {
		return nil, true, errors.New("connector policy table is full")
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return map[string]any{"ok": true, "policy": entry, "connector_policy": st.ConnectorPolicy}, true, nil
}

func (s *ecosystemService) actionCallConnectorTool(raw json.RawMessage) (any, bool, error) {
	return s.actionCallConnectorToolAs(context.Background(), "", raw)
}

// actionCallConnectorToolAs 携带调用方 actor 执行连接器工具（审批记录据此关联请求助理）。
func (s *ecosystemService) actionCallConnectorToolAs(ctx context.Context, actor string, raw json.RawMessage) (any, bool, error) {
	var in struct {
		ConnectorID string          `json:"connector_id"`
		ID          string          `json:"id"`
		Tool        string          `json:"tool"`
		Args        json.RawMessage `json:"args"`
		Scope       string          `json:"scope"`
		Key         string          `json:"key"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ConnectorID, in.ID)
	tool := strings.TrimSpace(in.Tool)
	if id == "" || tool == "" {
		return nil, true, errors.New("connector_id and tool are required")
	}
	if len(in.Args) > 32768 {
		return nil, true, errors.New("connector tool args too large")
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "global"
	}
	key := strings.TrimSpace(in.Key)
	if !validPolicyToken(scope, false, 128) || !validPolicyToken(key, true, 256) || !validPolicyToken(tool, false, 128) {
		return nil, true, errors.New("invalid connector policy scope/key/tool")
	}
	s.mu.Lock()
	st, se := s.loadStateLocked()
	if se != nil {
		s.mu.Unlock()
		return nil, true, se
	}
	// Explicit per-scope/key policy: tool-specific entries win over wildcard.
	allowed := true
	matched := false
	for _, p := range st.ConnectorPolicy {
		if p.ConnectorID != id || p.Scope != scope || p.Key != key {
			continue
		}
		if p.Tool == tool {
			allowed, matched = p.Enabled, true
		} else if p.Tool == "" && !matched {
			allowed = p.Enabled
		}
	}
	taskScope, hasTaskScope := st.TaskScopes[key]
	globalMode, globalSource := s.globalPermission()
	s.mu.Unlock()
	mode, source := globalMode, globalSource
	if scope == "task" && hasTaskScope && taskScope.TaskID == key {
		if n, ok := normalizePermission(taskScope.Permission); ok {
			mode, source = n, "task"
		}
	}
	if scope == "task" {
		if !hasTaskScope || taskScope.TaskID != key {
			return map[string]any{
				"status": "blocked_by_policy", "executed": false, "authorized": false,
				"connector_id": id, "tool": tool, "scope": scope, "key": key,
				"reason": "task_scope_not_found", "next_step": "该小程序任务未建立执行作用域，不能调用连接器工具",
			}, true, nil
		}
		if !hasString(taskScope.ConnectorIDs, id) {
			return map[string]any{
				"status": "blocked_by_policy", "executed": false, "authorized": false,
				"connector_id": id, "tool": tool, "scope": scope, "key": key,
				"reason": "connector_not_selected_for_task", "next_step": "本次小程序任务未选择该连接器，仅开放任务所选连接器的工具",
			}, true, nil
		}
	}
	readOnly := connectorToolIsReadOnly(tool, in.Args)
	if !readOnly && mode == permReadonly {
		blocked := permissionBlocked(tool, mode, source, "")
		blocked["status"] = "blocked_by_policy"
		blocked["connector_id"] = id
		blocked["scope"] = scope
		blocked["key"] = key
		blocked["reason"] = "permission_readonly"
		return blocked, true, nil
	}
	if !readOnly && mode == permAsk {
		// BATCH15/16: 写入类调用挂起等待主人批准/拒绝；不执行上游、不假成功。
		if s.approvals == nil {
			return map[string]any{
				"status": "blocked_by_policy", "executed": false, "authorized": false,
				"error_code": "approval_store_unavailable", "reason": "approval_store_unavailable",
				"connector_id": id, "tool": tool, "scope": scope, "key": key, "permission": mode, "permission_source": source,
				"next_action": "retry", "next_step": "审批存储不可用，写入类工具未挂起也未执行；请重启研伴后重试",
			}, true, nil
		}
		approvalTask := key
		if approvalTask == "" {
			approvalTask = "desktop"
		}
		src := ecosystemCallSource(ctx)
		if src == "" && strings.EqualFold(strings.TrimSpace(actor), "chat") {
			src = "chat"
		}
		rec, aerr := s.approvals.CreateForWithSource(src, "connector_tool", actor, approvalTask, id, tool, in.Args, mode)
		if aerr != nil {
			return map[string]any{
				"status": "blocked_by_policy", "executed": false, "authorized": false,
				"error_code": "approval_create_failed", "reason": "approval_create_failed",
				"connector_id": id, "tool": tool, "scope": scope, "key": key, "permission": mode, "permission_source": source,
				"next_action": "retry", "next_step": "审批挂起失败，写入类工具未执行：" + limitRunes(aerr.Error(), 160),
			}, true, nil
		}
		return map[string]any{
			"status": "waiting_approval", "executed": false, "authorized": true,
			"connector_id": id, "tool": tool, "scope": scope, "key": key,
			"approval_id": rec.ID, "expires_at_ms": rec.ExpiresAtMS, "args_summary": rec.ArgsSummary,
			"permission": mode, "permission_source": source,
			"next_action": "approve_or_deny",
			"next_step":   "写入类工具已挂起等待主人确认；请在 10 分钟内调用 mini_task_approval_decide（approve/deny）或 POST /migration/wechat/tasks/approval；超时自动取消且不执行",
		}, true, nil
	}
	if !allowed {
		return map[string]any{
			"status": "blocked_by_policy", "executed": false, "authorized": false,
			"connector_id": id, "tool": tool, "scope": scope, "key": key,
			"reason":    "connector_policy_disabled",
			"next_step": "该连接器工具在当前策略下已停用：让主人调用 set_connector_policy 把 enabled 设为 true 后重试",
		}, true, nil
	}
	if len(in.Args) == 0 {
		in.Args = json.RawMessage(`{}`)
	}
	if s.connectors == nil {
		return nil, true, errors.New("connectors unavailable")
	}
	out, e := s.connectors.executeTool(context.Background(), id, tool, in.Args)
	if e != nil {
		if e.Error() == "connector not found" {
			return nil, true, errors.New("connector not found")
		}
		return nil, true, e
	}
	return out, true, nil
}

func (s *ecosystemService) actionSelectConnector(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ConnectorID string `json:"connector_id"`
		ID          string `json:"id"`
		Selected    *bool  `json:"selected"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ConnectorID, in.ID)
	if id == "" {
		return nil, true, errors.New("connector_id is required")
	}
	if ok, ce := s.connectorExists(id); ce != nil || !ok {
		if ce != nil {
			return nil, true, ce
		}
		return nil, true, errors.New("connector not found")
	}
	selected := true
	if in.Selected != nil {
		selected = *in.Selected
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	if selected {
		if !hasString(st.Selection.ConnectorIDs, id) {
			st.Selection.ConnectorIDs = uniqStrings(append(st.Selection.ConnectorIDs, id))
		}
	} else {
		st.Selection.ConnectorIDs = removeString(st.Selection.ConnectorIDs, id)
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return s.buildSnapshotLocked(st), true, nil
}

func (s *ecosystemService) actionListLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query string `json:"query"`
	}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := s.decode(raw, &in); err != nil {
			return nil, true, err
		}
	}
	if len([]rune(in.Query)) > unifiedSearchMaxQueryRunes {
		return nil, true, errWith("query_too_long", "搜索词过长（最多 128 个字）")
	}
	if s.knowledge == nil {
		return nil, true, errors.New("library unavailable")
	}
	docs, e := s.knowledge.libraryList(in.Query)
	if e != nil {
		return nil, true, e
	}
	s.mu.Lock()
	st, se := s.loadStateLocked()
	s.mu.Unlock()
	if se != nil {
		return nil, true, se
	}
	items := make([]map[string]any, 0, len(docs))
	for _, d := range docs {
		items = append(items, map[string]any{
			"id": d.ID, "name": d.Name, "kind": d.Kind, "status": d.Status,
			"size_bytes": d.SizeBytes, "pages": d.Pages, "chars": d.Chars,
			"chunk_count": d.ChunkCount, "created_at_ms": d.Created, "project_id": d.ProjectID,
			"error": d.Error, "error_code": d.ErrorCode,
			"selected": hasString(st.Selection.LibraryItemIDs, d.ID),
		})
	}
	return map[string]any{"items": items, "count": len(items), "selection": st.Selection}, true, nil
}

func (s *ecosystemService) actionSearchLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.knowledge == nil {
		return nil, true, errors.New("library unavailable")
	}
	hits, meta, e := s.knowledge.searchLibraryWithMeta(in.Query, in.Limit)
	if e != nil {
		return nil, true, e
	}
	resp := map[string]any{"query": strings.TrimSpace(in.Query), "count": len(hits), "hits": hits}
	for k, v := range meta {
		resp[k] = v
	}
	return resp, true, nil
}

func (s *ecosystemService) actionImportLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name      string `json:"name"`
		Text      string `json:"text"`
		Path      string `json:"path"`
		ProjectID string `json:"project_id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.knowledge == nil {
		return nil, true, errors.New("library unavailable")
	}
	doc, dup, code, msg, e := s.knowledge.importLibrary(in.Name, in.Text, in.Path, in.ProjectID)
	if e != nil {
		return nil, true, errWith(mustCode(code), msg)
	}
	item := map[string]any{
		"id": doc.ID, "name": doc.Name, "kind": doc.Kind, "status": doc.Status,
		"size_bytes": doc.SizeBytes, "pages": doc.Pages, "chars": doc.Chars,
		"chunk_count": doc.ChunkCount, "created_at_ms": doc.Created, "project_id": doc.ProjectID,
		"error": doc.Error, "error_code": doc.ErrorCode, "selected": false,
	}
	status := "imported"
	if dup {
		status = "duplicate"
	}
	return map[string]any{"status": status, "duplicate": dup, "item": item}, true, nil
}

func mustCode(code int) string {
	if code == 0 || code == 200 {
		return ""
	}
	return fmt.Sprintf("http_%d", code)
}

func (s *ecosystemService) actionDeleteLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ItemID string `json:"item_id"`
		ID     string `json:"id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ItemID, in.ID)
	if id == "" {
		return nil, true, errors.New("item_id is required")
	}
	if s.knowledge == nil {
		return nil, true, errors.New("library unavailable")
	}
	ok, e := s.knowledge.deleteLibrary(id)
	if e != nil {
		return nil, true, e
	}
	if !ok {
		return nil, true, errors.New("library item not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	st.Selection.LibraryItemIDs = removeString(st.Selection.LibraryItemIDs, id)
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("item deleted but ecosystem state could not be saved")
	}
	return map[string]any{"ok": true, "deleted": id, "selection": st.Selection}, true, nil
}

func (s *ecosystemService) actionSelectLibrary(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ItemID   string `json:"item_id"`
		ID       string `json:"id"`
		Selected *bool  `json:"selected"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ItemID, in.ID)
	if id == "" {
		return nil, true, errors.New("item_id is required")
	}
	selected := true
	if in.Selected != nil {
		selected = *in.Selected
	}
	if selected {
		if e := s.validateLibraryID(id); e != nil {
			return nil, true, e
		}
	} else if s.knowledge != nil {
		if _, ok, e := s.knowledge.libraryByID(id); e != nil {
			return nil, true, e
		} else if !ok {
			return nil, true, errors.New("library item not found")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, true, e
	}
	if selected {
		if !hasString(st.Selection.LibraryItemIDs, id) {
			st.Selection.LibraryItemIDs = uniqStrings(append(st.Selection.LibraryItemIDs, id))
		}
	} else {
		st.Selection.LibraryItemIDs = removeString(st.Selection.LibraryItemIDs, id)
	}
	if e := s.saveStateLocked(st); e != nil {
		return nil, true, errors.New("could not save ecosystem state")
	}
	return s.buildSnapshotLocked(st), true, nil
}

// ---------------- HTTP desktop middleware ----------------

func (s *ecosystemService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/migration/browser" {
			s.handleBrowserHTTP(w, r)
			return
		}
		if r.URL.Path == "/migration/chat/tool" {
			s.handleChatToolHTTP(w, r)
			return
		}
		if r.URL.Path != "/migration/ecosystem" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == "GET" {
			emitChat(w, s.snapshot())
			return
		}
		if r.Method != "POST" {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", 405)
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
		if action == "snapshot" || action == "state" {
			emitChat(w, s.snapshot())
			return
		}
		v, handled, e := s.action("desktop", strings.TrimSpace(action), params)
		if !handled {
			http.Error(w, "unknown ecosystem action", 400)
			return
		}
		if e != nil {
			result, _ := v.(map[string]any)
			if result == nil {
				result = map[string]any{}
			}
			result["ok"] = false
			if result["error"] == nil || result["error"] == "" {
				result["error"] = e.Error()
			}
			if result["error_code"] == nil || result["error_code"] == "" {
				code, _, ok := strings.Cut(e.Error(), ": ")
				if !ok || len(code) > 64 || code == "" || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
					code = "ecosystem_action_failed"
				}
				result["error_code"] = code
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(400)
			emitChat(w, result)
			return
		}
		emitChat(w, v)
	})
}
