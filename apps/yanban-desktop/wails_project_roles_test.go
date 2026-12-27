package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type roleFixtureModel struct {
	text string
	got  []chatMessage
}

func (m *roleFixtureModel) reply(_ context.Context, msgs []chatMessage) (string, error) {
	m.got = msgs
	return m.text, nil
}

func TestProjectRoleStorePersistsSQLiteCompatible(t *testing.T) {
	dir := t.TempDir()
	s := newProjectRoleStore(dir)
	rows, err := s.setRole(projectRole{ProjectID: "p1", Role: "写作", Provider: "compatible", ModelID: "compatible", ExpertID: ""})
	if err != nil || len(rows) != 1 || rows[0].Role != "写作" {
		t.Fatalf("setRole failed: %+v %v", rows, err)
	}
	// 跨进程/重启：新建 store 实例读同一 task20.db（与 Rust 同名表）。
	reopened := newProjectRoleStore(filepath.Dir(s.dbPath))
	got, err := reopened.listRoles("p1")
	if err != nil || len(got) != 1 || got[0].ModelID != "compatible" {
		t.Fatalf("role not persisted across reopen: %+v %v", got, err)
	}
	// Upsert 更新而不重复插入。
	if _, err := reopened.setRole(projectRole{ProjectID: "p1", Role: "写作", Provider: "compatible", ModelID: "compatible", ExpertID: "origin-pro"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.listRoles("p1")
	if len(got) != 1 || got[0].ExpertID != "origin-pro" {
		t.Fatalf("upsert failed: %+v", got)
	}
	left, err := s.deleteRole("p1", "写作")
	if err != nil || len(left) != 0 {
		t.Fatalf("delete failed: %+v %v", left, err)
	}
}

func TestProjectRoleHTTPSetListDispatchAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	svc := &projectRoleService{store: newProjectRoleStore(dir)}
	live := map[string]bool{"compatible": true}
	fixture := &roleFixtureModel{text: "角色任务已完成"}
	svc.resolveModel = func(_ context.Context, id string) (chatModel, error) {
		if !live[id] {
			return nil, &json.SyntaxError{}
		}
		return fixture, nil
	}
	h := svc.middleware(http.NotFoundHandler())
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/migration/project-roles", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	// 空列表初始可读，不再报「尚未迁移到 Go 版」。
	w := call(`{"command":"project_role_list","project_id":"p1"}`)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("initial list failed: %d %s", w.Code, w.Body.String())
	}
	w = call(`{"command":"project_role_set","projectId":"p1","role":"查资料","provider":"compatible","modelId":"compatible","expertId":null}`)
	if w.Code != 200 {
		t.Fatalf("project_role_set failed: %d %s", w.Code, w.Body.String())
	}
	// 派发真调用模型并返回 Rust 契约字段。
	w = call(`{"command":"project_role_dispatch","projectId":"p1","role":"查资料","task":"核对氟含量"}`)
	if w.Code != 200 {
		t.Fatalf("dispatch failed: %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out["provider"] != "compatible" || out["result"] != "角色任务已完成" || out["project_id"] != "p1" || len(fixture.got) != 2 {
		t.Fatalf("unexpected dispatch output: %+v", out)
	}
	// 模型失效（CLI 退出/模型删除）：list 标 available=false，dispatch 拒绝；重选后可恢复。
	live["compatible"] = false
	w = call(`{"command":"project_role_list","project_id":"p1"}`)
	var listed []projectRole
	_ = json.Unmarshal(w.Body.Bytes(), &listed)
	if len(listed) != 1 || listed[0].Available == nil || *listed[0].Available {
		t.Fatalf("stale role model should be marked unavailable: %+v", listed)
	}
	w = call(`{"command":"project_role_dispatch","projectId":"p1","role":"查资料","task":"再次派发"}`)
	if w.Code == 200 {
		t.Fatal("stale role model must reject dispatch")
	}
	// 重选不存在的模型也拒绝且不改原绑定。
	w = call(`{"command":"project_role_set","projectId":"p1","role":"查资料","provider":"cli:codex","modelId":"missing-model"}`)
	if w.Code == 200 {
		t.Fatal("setting unconnected model should be rejected")
	}
	live["compatible"] = true
	w = call(`{"command":"project_role_dispatch","projectId":"p1","role":"查资料","task":"恢复派发"}`)
	if w.Code != 200 {
		t.Fatalf("reselect/recover dispatch failed: %d %s", w.Code, w.Body.String())
	}
	_ = roleChatModelID("codex", "gpt-5")
	if got := roleChatModelID("magpie", "test-reasoner"); got != "magpie:test-reasoner" {
		t.Fatalf("model id normalization wrong: %s", got)
	}
}
