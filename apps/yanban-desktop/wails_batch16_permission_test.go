package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type batch16PermEnv struct {
	*base14PermEnv
}

type base14PermEnv struct {
	env       *batch14Env
	prefs     *preferences
	approvals *miniApprovalStore
	control   *controlService
	driver    *fakeControlDriver
}

func batch16NewPermEnv(t *testing.T) *base14PermEnv {
	t.Helper()
	env := batch14NewEnv(t)
	prefs := &preferences{path: filepath.Join(env.dir, "preferences.json")}
	ap := newMiniApprovalStore(filepath.Join(env.dir, "approvals.json"), nil)
	env.eco.prefs = prefs
	env.eco.approvals = ap
	env.cs.prefs = prefs
	env.cs.approvals = ap
	env.cs.permissionForTask = env.eco.resolvePermission
	driver := &fakeControlDriver{}
	ctl := newControlService(driver)
	ctl.prefs = prefs
	ctl.approvals = ap
	env.eco.control = ctl
	return &base14PermEnv{env: env, prefs: prefs, approvals: ap, control: ctl, driver: driver}
}

func batch16PostJSON(t *testing.T, h http.Handler, path string, body any) (int, map[string]any, string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, strings.TrimSpace(w.Body.String())
}

func batch16IntPtr(n int64) *int64 { return &n }

func TestBatch16PermissionPreferencesAndHTTP(t *testing.T) {
	e := batch16NewPermEnv(t)
	if mode, src := e.env.eco.globalPermission(); mode != permAllowAll || src != "global" {
		t.Fatalf("default global permission wrong: %s %s", mode, src)
	}
	prefs := e.prefs
	prefs.mu.Lock()
	if v, err := prefs.read(); err != nil || v.Permission != permAllowAll {
		prefs.mu.Unlock()
		t.Fatalf("default prefs read wrong: %+v err=%v", v, err)
	}
	prefs.mu.Unlock()

	// HTTP GET/POST /migration/permission
	req := httptest.NewRequest("GET", "/migration/permission", nil)
	w := httptest.NewRecorder()
	prefs.middleware(http.NotFoundHandler()).ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"permission":"allow_all"`) {
		t.Fatalf("GET permission wrong: %d %s", w.Code, w.Body.String())
	}
	code, body, raw := batch16PostJSON(t, prefs.middleware(http.NotFoundHandler()), "/migration/permission", map[string]any{"permission": "readonly"})
	if code != 200 || body["permission"] != permReadonly || body["label"] != "只读" {
		t.Fatalf("POST permission readonly wrong: %d %s", code, raw)
	}
	code, body, raw = batch16PostJSON(t, prefs.middleware(http.NotFoundHandler()), "/migration/permission", map[string]any{"mode": "ask"})
	if code != 200 || body["permission"] != permAsk {
		t.Fatalf("POST permission ask alias wrong: %d %s", code, raw)
	}
	code, _, raw = batch16PostJSON(t, prefs.middleware(http.NotFoundHandler()), "/migration/permission", map[string]any{"permission": "bogus"})
	if code != 400 || !strings.Contains(raw, "invalid_permission") {
		t.Fatalf("invalid permission should 400 invalid_permission: %d %s", code, raw)
	}
	// 重启（新 prefs 实例）后权限仍在。
	prefs2 := &preferences{path: prefs.path}
	prefs2.mu.Lock()
	v, err := prefs2.read()
	prefs2.mu.Unlock()
	if err != nil || v.Permission != permAsk {
		t.Fatalf("permission not persisted: %+v err=%v", v, err)
	}
	if _, err := prefs2.setPermission("allow_all"); err != nil {
		t.Fatal(err)
	}
	// 偏好接口同时接受 permission 与 permission_mode 别名并回显两者；旧客户端只传外观时保留权限档。
	putPrefs := func(body string) (int, map[string]any, string) {
		r := httptest.NewRequest("PUT", "/migration/preferences", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		prefs.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
		m := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &m)
		return w.Code, m, w.Body.String()
	}
	code, body, raw = putPrefs(`{"appearance":"dark","font_scale":4,"permission_mode":"readonly"}`)
	if code != 200 || body["permission"] != permReadonly || body["permission_mode"] != permReadonly {
		t.Fatalf("PUT preferences permission_mode wrong: %d %s", code, raw)
	}
	code, body, raw = putPrefs(`{"appearance":"light","font_scale":3}`)
	if code != 200 || body["permission"] != permReadonly || body["permission_mode"] != permReadonly {
		t.Fatalf("PUT preferences without permission must preserve current: %d %s", code, raw)
	}
	_, _ = prefs.setPermission("ask")
	// 损坏配置 fail-closed：globalPermission 返回 readonly + global_fail_closed，保存权限报错不覆盖。
	prefs3 := &preferences{path: filepath.Join(t.TempDir(), "bad-preferences.json")}
	_ = os.WriteFile(prefs3.path, []byte(`{"appearance":`), 0600)
	e3 := &ecosystemService{prefs: prefs3}
	if mode, src := e3.globalPermission(); mode != permReadonly || src != "global_fail_closed" {
		t.Fatalf("corrupt prefs must fail-closed readonly: %s %s", mode, src)
	}
	if _, err := prefs3.setPermission("allow_all"); err == nil {
		t.Fatal("setting permission on corrupt prefs must fail, not overwrite silently")
	}
}

func TestBatch16PermissionConnectorCallMatrix(t *testing.T) {
	e := batch16NewPermEnv(t)
	env := e.env
	eco := env.eco
	sel := env.selectedID
	writeArgs := map[string]any{"method": "POST", "path": "/write"}
	readArgs := map[string]any{"method": "GET", "path": "/read"}

	// allow_all：写直接执行并真实到达 mock 上游。
	if _, err := e.prefs.setPermission(permAllowAll); err != nil {
		t.Fatal(err)
	}
	before := batch16ReadAtomic(env.selectedHits)
	out, err := batch14CallConnector(eco, map[string]any{"connector_id": sel, "tool": "http_request", "args": writeArgs})
	if err != nil || out["status"] != "executed" {
		t.Fatalf("allow_all write should execute: %+v err=%v", out, err)
	}
	if batch16ReadAtomic(env.selectedHits) != before+1 {
		t.Fatal("allow_all write did not reach upstream")
	}

	// readonly：写被拒且无副作用；读放行。
	_, _ = e.prefs.setPermission(permReadonly)
	before = batch16ReadAtomic(env.selectedHits)
	out, err = batch14CallConnector(eco, map[string]any{"connector_id": sel, "tool": "http_request", "args": writeArgs})
	if err != nil || out["status"] != "blocked_by_policy" || out["reason"] != "permission_readonly" || out["error_code"] != "permission_readonly" || out["permission_source"] != "global" {
		t.Fatalf("readonly write should be blocked_by_policy permission_readonly: %+v err=%v", out, err)
	}
	if batch16ReadAtomic(env.selectedHits) != before {
		t.Fatal("readonly write reached upstream (side effect!)")
	}
	out, err = batch14CallConnector(eco, map[string]any{"connector_id": sel, "tool": "http_request", "args": readArgs})
	if err != nil || out["status"] != "executed" {
		t.Fatalf("readonly read should execute: %+v err=%v", out, err)
	}

	// 任务级作用域优先于全局：全局 readonly，但任务 allow_all → 写放行；全局 allow_all，任务 readonly → 写拒绝。
	if err := eco.setMiniTaskConnectorScope("perm-task-allow", []string{sel}, permAllowAll); err != nil {
		t.Fatal(err)
	}
	out, err = batch14CallConnector(eco, map[string]any{"connector_id": sel, "tool": "http_request", "scope": "task", "key": "perm-task-allow", "args": writeArgs})
	if err != nil || out["status"] != "executed" {
		t.Fatalf("task allow_all should override global readonly: %+v err=%v", out, err)
	}
	_, _ = e.prefs.setPermission(permAllowAll)
	if err := eco.setMiniTaskConnectorScope("perm-task-readonly", []string{sel}, permReadonly); err != nil {
		t.Fatal(err)
	}
	before = batch16ReadAtomic(env.selectedHits)
	out, err = batch14CallConnector(eco, map[string]any{"connector_id": sel, "tool": "http_request", "scope": "task", "key": "perm-task-readonly", "args": writeArgs})
	if err != nil || out["status"] != "blocked_by_policy" || out["reason"] != "permission_readonly" || out["permission"] != permReadonly || out["permission_source"] != "task" {
		t.Fatalf("task readonly should override global allow_all: %+v err=%v", out, err)
	}
	if batch16ReadAtomic(env.selectedHits) != before {
		t.Fatal("task readonly write reached upstream")
	}

	// ask：写挂起 waiting_approval，不执行；批准后执行一次；拒绝不执行；超时不执行。
	// 用任务级作用域（权限 ask）验证，审批记录 task_id 归属任务。
	_, _ = e.prefs.setPermission(permAllowAll)
	if err := eco.setMiniTaskConnectorScope("perm-ask-task", []string{sel}, permAsk); err != nil {
		t.Fatal(err)
	}
	askPayload := map[string]any{"connector_id": sel, "tool": "http_request", "scope": "task", "key": "perm-ask-task", "args": writeArgs}
	before = batch16ReadAtomic(env.selectedHits)
	out, err = batch14CallConnector(eco, askPayload)
	if err != nil || out["status"] != "waiting_approval" || out["executed"] != false || out["approval_id"] == nil || out["permission"] != permAsk || out["permission_source"] != "task" {
		t.Fatalf("ask write should wait approval: %+v err=%v", out, err)
	}
	if batch16ReadAtomic(env.selectedHits) != before {
		t.Fatal("ask write executed before approval")
	}
	approvalID := out["approval_id"].(string)
	// 列表可查
	listRaw, _ := json.Marshal(map[string]any{"task_id": "perm-ask-task"})
	lv, _, _ := eco.action("tester", "mini_task_approval_list", listRaw)
	lm, _ := lv.(map[string]any)
	if lm == nil || fmt.Sprint(lm["count"]) == "0" || lm["count"] == nil {
		t.Fatalf("approval list missing pending record: %+v", lv)
	}
	dec, err := eco.ApprovalDecide(context.Background(), approvalID, "approve")
	if err != nil || dec.Status != "executed" || dec.ResultSummary == "" {
		t.Fatalf("approve failed: %+v err=%v", dec, err)
	}
	if batch16ReadAtomic(env.selectedHits) != before+1 {
		t.Fatalf("approved write did not execute exactly once: hits=%d before=%d", batch16ReadAtomic(env.selectedHits), before)
	}
	// 拒绝：不执行
	out, _ = batch14CallConnector(eco, askPayload)
	denyID, _ := out["approval_id"].(string)
	if _, err := eco.ApprovalDecide(context.Background(), denyID, "deny"); err != nil {
		t.Fatalf("deny failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if batch16ReadAtomic(env.selectedHits) != before+1 {
		t.Fatal("denied write executed")
	}
	// 超时：审批时钟推进 20 分钟后决定 → approval_expired，不执行
	out, _ = batch14CallConnector(eco, askPayload)
	expID, _ := out["approval_id"].(string)
	e.approvals.mu.Lock()
	e.approvals.now = func() time.Time { return time.Now().Add(20 * time.Minute) }
	e.approvals.mu.Unlock()
	if _, err := eco.ApprovalDecide(context.Background(), expID, "approve"); err == nil {
		t.Fatal("expired approval must be rejected")
	}
	time.Sleep(50 * time.Millisecond)
	if batch16ReadAtomic(env.selectedHits) != before+1 {
		t.Fatal("expired approval executed")
	}

	// HTTP 控制入口 /migration/connectors/call（handleCallTool）同样按权限档拦截写类。
	_, _ = e.prefs.setPermission(permReadonly)
	code, body, raw := batch16PostJSON(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.cs.handleCallTool(w, r.Context(), connectorRequest{ID: sel, Tool: "http_request", Args: json.RawMessage(`{"method":"POST","path":"/write"}`)})
	}), "/x", map[string]any{})
	if code != 403 || body["error_code"] != "permission_readonly" || body["executed"] != false {
		t.Fatalf("HTTP handleCallTool readonly gate wrong: %d %s", code, raw)
	}
}

func TestBatch16PermissionChatToolExpertAndMiniTaskPaths(t *testing.T) {
	e := batch16NewPermEnv(t)
	env := e.env
	eco := env.eco
	eco.approvals = e.approvals
	_, _ = e.prefs.setPermission(permReadonly)

	// 1) 聊天工具 HTTP 入口：写类 import_library_item 被只读拒绝且无副作用；读类 list_library 放行。
	code, body, raw := batch16PostJSON(t, http.HandlerFunc(eco.handleChatToolHTTP), "/migration/chat/tool", map[string]any{
		"tool": "import_library_item", "args": map[string]any{"name": "perm-denied.md", "text": "secret write should not happen"},
	})
	if code != 200 || body["error_code"] != "permission_readonly" || body["status"] != "blocked_by_policy" {
		t.Fatalf("chat tool readonly write wrong: %d %s", code, raw)
	}
	code, body, raw = batch16PostJSON(t, http.HandlerFunc(eco.handleChatToolHTTP), "/migration/chat/tool", map[string]any{"tool": "list_library", "args": map[string]any{}})
	if code != 200 || body["error_code"] != nil || body["items"] == nil {
		t.Fatalf("chat tool readonly read should pass: %d %s", code, raw)
	}
	lv, _, _ := eco.action("tester", "list_library", json.RawMessage(`{}`))
	if strings.Contains(mustJSON(lv), "perm-denied.md") {
		t.Fatalf("readonly import took effect: %+v", lv)
	}

	// 2) 专家/技能执行路径：run_sandbox_task 属写类；只读直接拒绝且不创建任务。
	beforeRuns := len(eco.sandboxRunnerValue().list(50))
	rawRun := json.RawMessage(`{"kind":"expert","expert_id":"hydrogeochemistry","script_path":"no-such-script.cmd","wait":true}`)
	// eco.action 不带 task_id，使用全局 readonly
	out, handled, err := eco.action("tester", "run_sandbox_task", rawRun)
	if err != nil || !handled {
		t.Fatalf("sandbox action handled err: %v handled=%v", err, handled)
	}
	om, _ := out.(map[string]any)
	if om["error_code"] != "permission_readonly" || om["status"] != "blocked_by_policy" {
		t.Fatalf("expert/skill execution should be readonly-blocked: %+v", out)
	}
	if len(eco.sandboxRunnerValue().list(50)) != beforeRuns {
		t.Fatal("readonly run_sandbox_task created a run")
	}
	// ask：专家/技能写类执行挂起审批（不执行、不创建 run）；allow_all：过权限门进入真实执行（无脚本则如实报错/失败）。
	_, _ = e.prefs.setPermission(permAsk)
	out, handled, err = eco.action("tester", "run_sandbox_task", rawRun)
	if err != nil || !handled {
		t.Fatalf("ask sandbox handled err: %v handled=%v", err, handled)
	}
	if om, _ := out.(map[string]any); om["status"] != "waiting_approval" || om["executed"] != false || om["approval_id"] == nil || om["permission"] != permAsk {
		t.Fatalf("expert/skill ask execution should wait approval: %+v", out)
	}
	if len(eco.sandboxRunnerValue().list(50)) != beforeRuns {
		t.Fatal("ask run_sandbox_task executed before approval")
	}
	_, _ = e.prefs.setPermission(permAllowAll)
	out, handled, err = eco.action("tester", "run_sandbox_task", rawRun)
	if handled {
		if om, ok := out.(map[string]any); ok {
			if om["status"] == "waiting_approval" || om["error_code"] == "permission_readonly" {
				t.Fatalf("allow_all sandbox must pass permission gate: %+v", out)
			}
		}
	}
	if len(eco.sandboxRunnerValue().list(50)) > beforeRuns {
		// 允许测试留下已结束/失败的 run 记录，但结束前取消避免异步残留（测试脚本不存在应立即失败）。
		for _, rr := range eco.sandboxRunnerValue().list(50) {
			if rr.Status == "running" || rr.Status == "queued" {
				_, _, _ = eco.action("tester", "cancel_sandbox_task", json.RawMessage(`{"run_id":"`+rr.ID+`"}`))
			}
		}
	}

	// 3) 小程序任务路径：任务级权限优先于全局（全局 ask，任务 allow_all / readonly / ask）。
	_, _ = e.prefs.setPermission(permAsk)
	// 3a) 全局 ask + 任务 readonly → adopted readonly，写连接器被只读拒绝
	f := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f.tasks = []miniTaskSummary{{ID: "b16-task-ro", Title: "任务只读", Content: "x", Model: "task-model-a", Permission: "readonly", Connectors: []string{"报告 API"}}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f, "pc"); err != nil {
		t.Fatal(err)
	}
	done := batch14LastUpdate(t, f, "done")
	if ad := batch14Adopted(t, done); ad["permission_mode"] != permReadonly || ad["permission_source"] != "task" {
		t.Fatalf("mini task readonly priority wrong: %+v", ad)
	}
	roOut, _ := batch14CallConnector(eco, map[string]any{"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": "b16-task-ro", "args": map[string]any{"method": "POST", "path": "/write"}})
	if roOut["status"] != "blocked_by_policy" || roOut["reason"] != "permission_readonly" {
		t.Fatalf("mini task readonly write not blocked: %+v", roOut)
	}
	// 3b) 全局 readonly + 任务 allow_all → adopted allow_all，写连接器真执行
	_, _ = e.prefs.setPermission(permReadonly)
	f2 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f2.tasks = []miniTaskSummary{{ID: "b16-task-allow", Title: "任务全允许", Content: "x", Model: "task-model-a", Permission: "allow_all", Connectors: []string{"报告 API"}}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f2, "pc"); err != nil {
		t.Fatal(err)
	}
	done2 := batch14LastUpdate(t, f2, "done")
	if ad := batch14Adopted(t, done2); ad["permission_mode"] != permAllowAll || ad["permission_source"] != "task" {
		t.Fatalf("mini task allow_all priority wrong: %+v", ad)
	}
	alOut, _ := batch14CallConnector(eco, map[string]any{"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": "b16-task-allow", "args": map[string]any{"method": "POST", "path": "/write"}})
	if alOut["status"] != "executed" {
		t.Fatalf("mini task allow_all write should execute despite global readonly: %+v", alOut)
	}
	// 3c) 任务未设权限 → 继承全局
	f3 := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	f3.tasks = []miniTaskSummary{{ID: "b16-task-inherit", Title: "继承", Content: "x", Model: "task-model-a"}}
	if _, err := env.executor.claimAndExecute(context.Background(), "tok", f3, "pc"); err != nil {
		t.Fatal(err)
	}
	if ad := batch14Adopted(t, batch14LastUpdate(t, f3, "done")); ad["permission_mode"] != permReadonly || ad["permission_source"] != "global" {
		t.Fatalf("mini task should inherit global readonly: %+v", ad)
	}

	// 4) allow_all 下写类 import_library_item 真执行（副作用可查）。
	_, _ = e.prefs.setPermission(permAllowAll)
	code, body, raw = batch16PostJSON(t, http.HandlerFunc(eco.handleChatToolHTTP), "/migration/chat/tool", map[string]any{
		"tool": "import_library_item", "args": map[string]any{"name": "perm-allow.md", "text": "allow all write content"},
	})
	if code != 200 || body["status"] != "imported" || body["error_code"] != nil {
		t.Fatalf("chat tool allow_all should execute: %d %s", code, raw)
	}
	// 5) ask 下写类挂起 waiting_approval；批准后真执行并落盘；拒绝/超时不执行。
	_, _ = e.prefs.setPermission(permAsk)
	code, body, raw = batch16PostJSON(t, http.HandlerFunc(eco.handleChatToolHTTP), "/migration/chat/tool", map[string]any{
		"tool": "import_library_item", "args": map[string]any{"name": "perm-ask.md", "text": "ask write content"},
	})
	if code != 200 || body["status"] != "waiting_approval" || body["executed"] != false || body["approval_id"] == nil || body["error_code"] != nil {
		t.Fatalf("chat tool ask write should wait approval: %d %s", code, raw)
	}
	askID := body["approval_id"].(string)
	if strings.Contains(mustJSON(mustEcoAction(t, eco, "list_library", `{}`)), "perm-ask.md") {
		t.Fatal("ask write executed before approval")
	}
	// 审批列表可见 kind=ecosystem_action
	lraw, _ := json.Marshal(map[string]any{})
	_ = lraw
	lv2, _, _ := eco.action("tester", "mini_task_approval_list", json.RawMessage(`{}`))
	if !strings.Contains(mustJSON(lv2), "ecosystem_action") {
		t.Fatalf("ecosystem approval not listed with kind: %+v", lv2)
	}
	dec, err := eco.ApprovalDecide(context.Background(), askID, "approve")
	if err != nil || dec.Status != "executed" {
		t.Fatalf("ecosystem approval approve failed: %+v err=%v", dec, err)
	}
	if !strings.Contains(mustJSON(mustEcoAction(t, eco, "list_library", `{}`)), "perm-ask.md") {
		t.Fatal("approved ecosystem action did not execute")
	}
}

func TestBatch16DesktopControlPermissionAndFakeDriver(t *testing.T) {
	e := batch16NewPermEnv(t)
	eco := e.env.eco
	// 只读：status 放行；capture/authorize 被拒且驱动零调用。
	_, _ = e.prefs.setPermission(permReadonly)
	out, err := ecoAction(t, eco, "desktop_control", `{"action":"status"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := out.(map[string]any); m["ok"] != true || m["action"] != "status" {
		t.Fatalf("desktop_control status should be readonly-allowed: %+v", out)
	}
	beforeCaps, _ := e.driver.counts()
	out, err = ecoAction(t, eco, "desktop_control", `{"action":"capture"}`)
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := out.(map[string]any); m["error_code"] != "permission_readonly" || m["status"] != "blocked_by_policy" {
		t.Fatalf("desktop_control capture must be readonly-blocked: %+v", out)
	}
	if caps, _ := e.driver.counts(); caps != beforeCaps {
		t.Fatal("desktop_control capture reached driver under readonly")
	}

	// allow_all：authorize → begin → capture 真调 fake driver；perform 真调用 driver.Do。
	_, _ = e.prefs.setPermission(permAllowAll)
	if _, err := ecoAction(t, eco, "desktop_control", `{"action":"authorize","enabled":true}`); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := ecoAction(t, eco, "desktop_control", `{"action":"begin","task_id":"b16-control-task"}`); err != nil {
		t.Fatalf("begin: %v", err)
	}
	out, err = ecoAction(t, eco, "desktop_control", `{"action":"capture"}`)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	cm, _ := out.(map[string]any)
	if cm["ok"] != true || fmt.Sprint(cm["width"]) != "1920" || cm["png_base64"] == "" {
		t.Fatalf("desktop_control capture allow_all wrong: %+v", out)
	}
	if caps, _ := e.driver.counts(); caps != beforeCaps+1 {
		t.Fatalf("fake driver capture count wrong: %d", caps)
	}
	// 危险动作（win+r 组合）需 confirm：不直接执行
	out, err = ecoAction(t, eco, "desktop_control", `{"action":"perform","kind":"key","key":"win+r"}`)
	if err != nil {
		t.Fatalf("dangerous perform: %v", err)
	}
	if m, _ := out.(map[string]any); m["needs_confirmation"] != true || m["confirm_id"] == nil || m["ok"] != false {
		t.Fatalf("dangerous action should need confirmation: %+v", out)
	}
	if _, acts := e.driver.counts(); acts != 0 {
		t.Fatalf("dangerous action executed without confirm: %d", acts)
	}

	// ask：capture 挂起审批且不调驱动；批准后真执行；拒绝/超时不执行。
	_, _ = e.prefs.setPermission(permAsk)
	out, err = ecoAction(t, eco, "desktop_control", `{"action":"capture"}`)
	if err != nil {
		t.Fatal(err)
	}
	wm, _ := out.(map[string]any)
	if wm["status"] != "waiting_approval" || wm["approval_id"] == nil || wm["executed"] != false {
		t.Fatalf("desktop_control ask should wait approval: %+v", out)
	}
	if caps, _ := e.driver.counts(); caps != beforeCaps+1 {
		t.Fatal("desktop_control capture ran before approval")
	}
	aid := wm["approval_id"].(string)
	dec, err := eco.ApprovalDecide(context.Background(), aid, "approve")
	if err != nil || dec.Status != "executed" {
		t.Fatalf("desktop_control approval failed: %+v err=%v", dec, err)
	}
	if caps, _ := e.driver.counts(); caps != beforeCaps+2 {
		t.Fatalf("approved desktop_control capture did not reach driver: %d", caps)
	}
	// deny
	out, _ = ecoAction(t, eco, "desktop_control", `{"action":"capture"}`)
	aid2 := out.(map[string]any)["approval_id"].(string)
	if _, err := eco.ApprovalDecide(context.Background(), aid2, "deny"); err != nil {
		t.Fatal(err)
	}
	if caps, _ := e.driver.counts(); caps != beforeCaps+2 {
		t.Fatal("denied desktop_control capture ran")
	}
	// 释放控制（stop 后驱动 esc stop 被调用）
	if _, err := ecoAction(t, eco, "desktop_control", `{"action":"stop"}`); err != nil {
		t.Fatal(err)
	}
}

func batch16ReadAtomic(v any) int64 {
	if x, ok := v.(*int64); ok && x != nil {
		return atomic.LoadInt64(x)
	}
	if x, ok := v.(interface{ Load() int64 }); ok {
		return x.Load()
	}
	return 0
}