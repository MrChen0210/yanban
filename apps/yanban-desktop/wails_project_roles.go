package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// projectRole 与 Rust yanban_core::task20::ProjectRole 字段一致。
type projectRole struct {
	ProjectID string `json:"project_id"`
	Role      string `json:"role"`
	Provider  string `json:"provider"`
	ModelID   string `json:"model_id"`
	ExpertID  string `json:"expert_id"`
	Available *bool  `json:"available,omitempty"`
}

type projectRoleStore struct {
	dbPath string
	mu     sync.Mutex
}

func newProjectRoleStore(dir string) *projectRoleStore {
	return &projectRoleStore{dbPath: filepath.Join(dir, "task20.db")}
}

func (s *projectRoleStore) open() (*sql.DB, error) {
	db, err := sql.Open("sqlite", s.dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, errors.New("打开项目分工数据库失败")
	}
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS project_roles(
		project_id TEXT, role TEXT, provider TEXT, model_id TEXT, expert_id TEXT,
		PRIMARY KEY(project_id, role))`); err != nil {
		_ = db.Close()
		return nil, errors.New("初始化项目分工数据表失败")
	}
	return db, nil
}

func validProjectRoleKey(projectID, role string) bool {
	return strings.TrimSpace(projectID) != "" && strings.TrimSpace(role) != "" &&
		len(projectID) <= 160 && len(role) <= 120
}

func (s *projectRoleStore) setRole(role projectRole) ([]projectRole, error) {
	if !validProjectRoleKey(role.ProjectID, role.Role) {
		return nil, errors.New("项目与角色不能为空")
	}
	if strings.TrimSpace(role.ModelID) == "" && strings.TrimSpace(role.Provider) == "" {
		return nil, errors.New("角色模型不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO project_roles(project_id,role,provider,model_id,expert_id)
		VALUES(?,?,?,?,?) ON CONFLICT(project_id,role) DO UPDATE SET
		provider=excluded.provider, model_id=excluded.model_id, expert_id=excluded.expert_id`,
		role.ProjectID, role.Role, role.Provider, role.ModelID, role.ExpertID); err != nil {
		return nil, errors.New("保存项目分工失败")
	}
	return s.rolesLocked(db, role.ProjectID)
}

func (s *projectRoleStore) deleteRole(projectID, role string) ([]projectRole, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, errors.New("项目不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if _, err = db.Exec(`DELETE FROM project_roles WHERE project_id=? AND role=?`, projectID, role); err != nil {
		return nil, errors.New("删除项目分工失败")
	}
	return s.rolesLocked(db, projectID)
}

func (s *projectRoleStore) listRoles(projectID string) ([]projectRole, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return s.rolesLocked(db, projectID)
}

func (s *projectRoleStore) rolesLocked(db *sql.DB, projectID string) ([]projectRole, error) {
	rows, err := db.Query(`SELECT project_id,role,provider,model_id,COALESCE(expert_id,'')
		FROM project_roles WHERE project_id=? ORDER BY role`, projectID)
	if err != nil {
		return nil, errors.New("读取项目分工失败")
	}
	defer rows.Close()
	out := []projectRole{}
	for rows.Next() {
		var r projectRole
		if err := rows.Scan(&r.ProjectID, &r.Role, &r.Provider, &r.ModelID, &r.ExpertID); err != nil {
			return nil, errors.New("读取项目分工失败")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *projectRoleStore) routeRole(projectID, role string) (projectRole, bool, error) {
	roles, err := s.listRoles(projectID)
	if err != nil {
		return projectRole{}, false, err
	}
	for _, r := range roles {
		if r.Role == role {
			return r, true, nil
		}
	}
	return projectRole{}, false, nil
}

// roleChatModelID 把前端分工选择（provider=通道 key/chatId，model_id=模型 ID 或 chatId）
// 归一化为 Go modelHub 可解析的模型 ID。
func roleChatModelID(provider, modelID string) string {
	modelID = strings.TrimSpace(modelID)
	provider = strings.TrimSpace(provider)
	if modelID == "compatible" {
		return "compatible"
	}
	for _, prefix := range []string{"preset:", "magpie:", "cli:"} {
		if strings.HasPrefix(modelID, prefix) {
			return modelID
		}
	}
	switch {
	case provider == "compatible":
		if modelID != "" && strings.Contains(modelID, "/") {
			return modelID
		}
		return "compatible"
	case provider == "magpie":
		return "magpie:" + modelID
	case provider == "codex" || provider == "claude" || provider == "antigravity":
		return "cli:" + provider + ":" + modelID
	case strings.HasPrefix(provider, "preset:"):
		return provider + ":" + modelID
	case strings.HasPrefix(provider, "cli:") && strings.Count(provider, ":") == 1:
		return provider + ":" + modelID
	}
	return modelID
}

type projectRoleService struct {
	store *projectRoleStore
	hub   *modelHub
	chat  *chatStore
	eco   *ecosystemService
	usage *usageStore
	// resolveModel 可注入测试模型解析器；nil 时走 selectModel/hub。
	resolveModel func(ctx context.Context, modelID string) (chatModel, error)
}

func (s *projectRoleService) modelUsable(ctx context.Context, provider, modelID string) (string, chatModel, error) {
	id := roleChatModelID(provider, modelID)
	if id == "" {
		return id, nil, errors.New("模型未配置")
	}
	// 先用真实模型目录判断已保存模型是否仍然存在/可用（CLI 退出或模型删除后目录不再包含它）。
	if s.hub != nil {
		cat := s.hub.catalog(ctx, false)
		known := map[string]bool{}
		for _, m := range cat.Models {
			known[m.ID] = true
		}
		for _, p := range cat.Providers {
			if !p.Available {
				continue
			}
			for _, m := range p.Models {
				switch p.Source {
				case "magpie":
					known["magpie:"+m] = true
				case "preset":
					known["preset:"+strings.TrimPrefix(p.ID, "preset:")+":"+m] = true
				case "compatible":
					known["compatible"] = true
				case "cli":
					known["cli:"+strings.TrimPrefix(p.ID, "cli:")+":"+m] = true
				}
			}
		}
		if len(known) > 0 && !known[id] {
			return id, nil, errors.New("角色绑定的模型已失效（已删除、未接通或 CLI 已退出），请重新选择模型：" + id)
		}
	}
	var (
		m   chatModel
		err error
	)
	if s.resolveModel != nil {
		m, err = s.resolveModel(ctx, id)
	} else if s.chat != nil {
		m = s.chat.selectModel(ctx, id)
		if m == nil {
			err = errors.New("模型未接通")
		}
	} else if s.hub != nil {
		m, err = s.hub.resolveModel(ctx, id)
	} else {
		err = errors.New("模型通道未就绪")
	}
	if err != nil || m == nil {
		return id, nil, fmt.Errorf("角色模型当前不可用，请重新选择：%s", id)
	}
	return id, m, nil
}

func (s *projectRoleService) rolesView(ctx context.Context, projectID string) ([]projectRole, error) {
	rows, err := s.store.listRoles(projectID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		_, _, mErr := s.modelUsable(ctx, rows[i].Provider, rows[i].ModelID)
		ok := mErr == nil
		rows[i].Available = &ok
	}
	return rows, nil
}

func (s *projectRoleService) dispatch(ctx context.Context, projectID, role, task string) (map[string]any, error) {
	if strings.TrimSpace(task) == "" {
		return nil, errors.New("派发任务不能为空")
	}
	route, ok, err := s.store.routeRole(projectID, role)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("项目「%s」未配置角色「%s」的分工", projectID, role)
	}
	modelID, model, err := s.modelUsable(ctx, route.Provider, route.ModelID)
	if err != nil {
		return nil, err
	}
	system := ""
	if strings.TrimSpace(route.ExpertID) == "" {
		system = fmt.Sprintf("你是研伴项目「%s」的%s角色执行者。只完成分配的任务，输出可核查结果。", projectID, role)
	} else {
		if s.eco == nil {
			return nil, fmt.Errorf("分工引用的专家 %s 不存在（生态服务未就绪）", route.ExpertID)
		}
		def, found, e := s.eco.resolveExpertDef(route.ExpertID)
		if e != nil || !found {
			return nil, fmt.Errorf("分工引用的专家 %s 不存在", route.ExpertID)
		}
		system = def.Persona
		if len(def.Deliverables) > 0 {
			system += "\n期望交付：" + strings.Join(def.Deliverables, "；")
		}
	}
	msgs := []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: strings.TrimSpace(task)}}
	masked, mapping, err := redactModelMessagesWithMapping(msgs)
	if err != nil {
		return nil, err
	}
	reply, err := model.reply(ctx, masked)
	if err != nil || strings.TrimSpace(reply) == "" {
		if s.usage != nil {
			in, out := modelUsage(model)
			_, _ = s.usage.record(usageEvent{Model: modelID, Channel: route.Provider, InputTokens: in, OutputTokens: out, Success: false, ErrorKind: "model_error", UsageSource: "provider"})
		}
		return nil, errors.New("角色模型调用失败或未返回内容：" + errString(err))
	}
	reply = Restore(reply, mapping)
	if s.usage != nil {
		in, out, src := modelUsageDetailed(model)
		_, _ = s.usage.record(usageEvent{Model: modelID, Channel: route.Provider, InputTokens: in, OutputTokens: out, Success: true, UsageSource: src, At: time.Now().UnixMilli()})
	}
	// provider 返回前端传入的原始通道标识（保持 Rust 契约），model 返回角色配置的模型。
	providerOut := route.Provider
	if providerOut == "" {
		providerOut = modelID
	}
	modelOut := route.ModelID
	if modelOut == "" {
		modelOut = modelID
	}
	return map[string]any{
		"project_id": projectID, "role": role, "provider": providerOut,
		"model": modelOut, "model_id": modelID, "result": reply,
	}, nil
}

func errString(e error) string {
	if e == nil {
		return "empty response"
	}
	return e.Error()
}

func (s *projectRoleService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/project-roles" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "expected JSON POST", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var in struct {
			Command   string `json:"command"`
			Action    string `json:"action"`
			ProjectID string `json:"project_id"`
			CamelPID  string `json:"projectId"`
			Role      string `json:"role"`
			Provider  string `json:"provider"`
			ModelID   string `json:"model_id"`
			CamelMID  string `json:"modelId"`
			ExpertID  string `json:"expert_id"`
			CamelEID  string `json:"expertId"`
			Task      string `json:"task"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		cmd := in.Command
		if cmd == "" {
			cmd = in.Action
		}
		pid := in.ProjectID
		if pid == "" {
			pid = in.CamelPID
		}
		mid := in.ModelID
		if mid == "" {
			mid = in.CamelMID
		}
		eid := in.ExpertID
		if eid == "" {
			eid = in.CamelEID
		}
		fail := func(err error, status int) {
			writeJSONError(w, status, "project_role_error", err.Error())
		}
		switch cmd {
		case "project_role_list":
			rows, err := s.rolesView(r.Context(), pid)
			if err != nil {
				fail(err, 500)
				return
			}
			emitChat(w, rows)
		case "project_role_set":
			if !validProjectRoleKey(pid, in.Role) {
				fail(errors.New("项目与角色不能为空"), 400)
				return
			}
			if _, _, err := s.modelUsable(r.Context(), in.Provider, mid); err != nil {
				fail(err, 409)
				return
			}
			if _, err := s.store.setRole(projectRole{ProjectID: pid, Role: in.Role, Provider: in.Provider, ModelID: mid, ExpertID: eid}); err != nil {
				fail(err, 500)
				return
			}
			rows, err := s.rolesView(r.Context(), pid)
			if err != nil {
				fail(err, 500)
				return
			}
			emitChat(w, rows)
		case "project_role_delete":
			rows, err := s.store.deleteRole(pid, in.Role)
			if err != nil {
				fail(err, 500)
				return
			}
			for i := range rows {
				_, _, mErr := s.modelUsable(r.Context(), rows[i].Provider, rows[i].ModelID)
				ok := mErr == nil
				rows[i].Available = &ok
			}
			emitChat(w, rows)
		case "project_role_dispatch":
			out, err := s.dispatch(r.Context(), pid, in.Role, in.Task)
			if err != nil {
				fail(err, 409)
				return
			}
			emitChat(w, out)
		default:
			http.Error(w, "unknown project role command", 400)
		}
	})
}
