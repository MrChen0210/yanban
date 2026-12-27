package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type batch15HTTPCloud struct {
	*batch14FakeCloud
	mu       sync.Mutex
	updates2 []map[string]any
}

func (c *batch15HTTPCloud) start(context.Context) (miniQRStart, error) { return miniQRStart{}, nil }
func (c *batch15HTTPCloud) poll(context.Context, miniQRStart) (miniQRPoll, error) {
	return miniQRPoll{}, nil
}

func TestBatch15MiniTaskApprovalPendingDecideDenyTimeout(t *testing.T) {
	env := batch14NewEnv(t)
	fixed := time.Unix(1798350000, 0)
	env.eco.approvals.now = func() time.Time { return fixed }
	var events []string
	env.eco.approvals.setOnChange(func(rec miniApprovalRecord, event string) {
		events = append(events, rec.ID+":"+event+":"+rec.Status)
	})
	callWrite := func(taskID, body string) map[string]any {
		t.Helper()
		out, err := batch14CallConnector(env.eco, map[string]any{
			"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": taskID,
			"args": map[string]any{"method": "POST", "path": "/echo?token=should-not-be-logged", "body": body},
		})
		if err != nil {
			t.Fatalf("call connector: %v", err)
		}
		return out
	}

	// 1) ask 写入类调用挂起 waiting_approval（不执行上游），参数 DPAPI 加密不落明文。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-ask-1", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	secretBody := "super-secret-body-xyz-123"
	wait := callWrite("task-b15-ask-1", secretBody)
	if wait["status"] != "waiting_approval" || wait["executed"] != false || wait["authorized"] != true {
		t.Fatalf("ask write should wait approval: %+v", wait)
	}
	approvalID, _ := wait["approval_id"].(string)
	if approvalID == "" || wait["next_action"] != "approve_or_deny" || fmtAny(wait["expires_at_ms"]) != "1798350600000" {
		t.Fatalf("waiting_approval contract wrong: %+v", wait)
	}
	if !strings.Contains(fmtAny(wait["args_summary"]), "POST /echo") || strings.Contains(fmtAny(wait["args_summary"]), "should-not-be-logged") {
		t.Fatalf("args summary wrong: %v", wait["args_summary"])
	}
	if atomicHits := *env.selectedHits; atomicHits != 0 {
		t.Fatalf("waiting approval must not execute upstream, hits=%d", atomicHits)
	}
	rawFile, rerr := os.ReadFile(filepath.Join(env.dir, "mini-task-approvals.json"))
	if rerr != nil {
		t.Fatalf("approval file missing: %v", rerr)
	}
	if strings.Contains(string(rawFile), secretBody) || strings.Contains(string(rawFile), "should-not-be-logged") {
		t.Fatal("approval args stored in plaintext")
	}
	if len(events) != 1 || !strings.Contains(events[0], ":waiting_approval:pending") {
		t.Fatalf("waiting event not fired: %v", events)
	}

	// 2) list action：pending，且不返回加密参数。
	listVal, _, lerr := env.eco.action("tester", "mini_task_approval_list", json.RawMessage(`{"task_id":"task-b15-ask-1"}`))
	if lerr != nil {
		t.Fatal(lerr)
	}
	listMap := listVal.(map[string]any)
	if listMap["ok"] != true || listMap["count"] != 1 {
		t.Fatalf("approval list wrong: %+v", listMap)
	}
	row := listMap["approvals"].([]map[string]any)[0]
	if row["approval_id"] != approvalID || row["status"] != "pending" || row["args_enc"] != nil {
		t.Fatalf("approval row wrong: %+v", row)
	}

	// 3) approve：真实执行连接器调用（上游命中 1），记录 executed；重复决定明确拒绝。
	decVal, _, derr := env.eco.action("tester", "mini_task_approval_decide", json.RawMessage(`{"approval_id":"`+approvalID+`","decision":"approve"}`))
	if derr != nil {
		t.Fatal(derr)
	}
	decMap := decVal.(map[string]any)
	if decMap["ok"] != true {
		t.Fatalf("approve failed: %+v", decMap)
	}
	ap := decMap["approval"].(map[string]any)
	if ap["status"] != "executed" || fmtAny(ap["result_summary"]) == "" || ap["finished_at_ms"] == nil {
		t.Fatalf("approved record wrong: %+v", ap)
	}
	if *env.selectedHits != 1 {
		t.Fatalf("approved write should hit upstream once, hits=%d", *env.selectedHits)
	}
	againVal, _, _ := env.eco.action("tester", "mini_task_approval_decide", json.RawMessage(`{"approval_id":"`+approvalID+`","decision":"approve"}`))
	againMap := againVal.(map[string]any)
	if againMap["ok"] != false || againMap["error_code"] != "approval_not_pending" {
		t.Fatalf("repeat decide should fail approval_not_pending: %+v", againMap)
	}
	if *env.selectedHits != 1 {
		t.Fatal("repeat decide must not execute again")
	}
	if rawFile, _ := os.ReadFile(filepath.Join(env.dir, "mini-task-approvals.json")); strings.Contains(string(rawFile), secretBody) {
		t.Fatal("approval file leaked plaintext body after decide")
	}

	// 4) deny：不执行上游，记录 denied；重启（重开 store）后状态仍在。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-ask-2", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	wait2 := callWrite("task-b15-ask-2", "deny-body")
	id2 := wait2["approval_id"].(string)
	denyVal, _, _ := env.eco.action("tester", "mini_task_approval_decide", json.RawMessage(`{"approval_id":"`+id2+`","decision":"deny"}`))
	denyMap := denyVal.(map[string]any)
	if denyMap["ok"] != true || denyMap["approval"].(map[string]any)["status"] != "denied" {
		t.Fatalf("deny wrong: %+v", denyMap)
	}
	if *env.selectedHits != 1 {
		t.Fatalf("denied call must not hit upstream, hits=%d", *env.selectedHits)
	}
	reloaded := newMiniApprovalStore(filepath.Join(env.dir, "mini-task-approvals.json"), func() time.Time { return fixed })
	rows, lerr2 := reloaded.List("task-b15-ask-2")
	if lerr2 != nil || len(rows) != 1 || rows[0].Status != "denied" {
		t.Fatalf("reloaded approval wrong: %+v err=%v", rows, lerr2)
	}

	// 5) 超时：10 分钟未处理自动 expired，批准操作被拒且不执行上游。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-ask-3", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	wait3 := callWrite("task-b15-ask-3", "timeout-body")
	id3 := wait3["approval_id"].(string)
	fixed = fixed.Add(11 * time.Minute)
	expVal, _, _ := env.eco.action("tester", "mini_task_approval_decide", json.RawMessage(`{"approval_id":"`+id3+`","decision":"approve"}`))
	expMap := expVal.(map[string]any)
	if expMap["ok"] != false || expMap["error_code"] != "approval_expired" || !strings.Contains(fmtAny(expMap["message"]), "超时") {
		t.Fatalf("expired decide should fail approval_expired: %+v", expMap)
	}
	if *env.selectedHits != 1 {
		t.Fatal("expired approval must not execute upstream")
	}
	foundExpiredEvent := false
	for _, ev := range events {
		if strings.Contains(ev, ":expired:expired") {
			foundExpiredEvent = true
		}
	}
	if !foundExpiredEvent {
		t.Fatalf("expired event not fired: %v", events)
	}

	// 6) 无效 decision 明确报错。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-ask-4", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	wait4 := callWrite("task-b15-ask-4", "x")
	id4 := wait4["approval_id"].(string)
	badVal, _, _ := env.eco.action("tester", "mini_task_approval_decide", json.RawMessage(`{"approval_id":"`+id4+`","decision":"maybe"}`))
	if badVal.(map[string]any)["error_code"] != "invalid_decision" {
		t.Fatalf("invalid decision should error: %+v", badVal)
	}
}

func fmtAny(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > 0 && b[0] == '"' {
		var s string
		_ = json.Unmarshal(b, &s)
		return s
	}
	return string(b)
}

func TestBatch15MiniTaskApprovalHTTPAndCloudWriteback(t *testing.T) {
	env := batch14NewEnv(t)
	fixed := time.Unix(1798360000, 0)
	env.eco.approvals.now = func() time.Time { return fixed }
	fc := &batch14FakeCloud{downloads: map[string]batch14FakeDownload{}}
	cloud := &batch15HTTPCloud{batch14FakeCloud: fc}
	d := &miniQRDesktop{
		svc: cloud, state: "confirmed",
		session:  json.RawMessage(`{"access_token":"tok-b15-approval","expires_at_ms":9999999999999}`),
		executor: env.executor,
		now:      func() time.Time { return fixed },
	}
	h := d.taskListMiddleware(http.NotFoundHandler())
	post := func(body string) (int, map[string]any) {
		r := httptest.NewRequest("POST", "/migration/wechat/tasks/approval", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	lastCloudStatus := func() map[string]any {
		fc.mu.Lock()
		defer fc.mu.Unlock()
		if len(fc.updates) == 0 {
			return nil
		}
		return fc.updates[len(fc.updates)-1]
	}
	// 未登录 401 / 跨站 403 / 非法请求 400。
	anon := &miniQRDesktop{svc: cloud, state: "idle", executor: env.executor}
	rec := httptest.NewRecorder()
	anonReq := httptest.NewRequest("POST", "/migration/wechat/tasks/approval", strings.NewReader(`{"action":"list"}`))
	anonReq.Header.Set("Content-Type", "application/json")
	anon.taskListMiddleware(http.NotFoundHandler()).ServeHTTP(rec, anonReq)
	if rec.Code != 401 {
		t.Fatalf("anon approval should 401, got %d", rec.Code)
	}
	r := httptest.NewRequest("POST", "/migration/wechat/tasks/approval", strings.NewReader(`{"action":"list"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-site should 403, got %d", w.Code)
	}
	if code, _ := post(`{"action":"bogus"}`); code != 400 {
		t.Fatalf("unknown action should 400, got %d", code)
	}

	// 建立任务作用域（ask）后触发写类调用：本地等待 + 云端回写 waiting_approval（触发确认通知）。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-http-1", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	d.ensureApprovalHook()
	callWrite := func(taskID string) map[string]any {
		out, err := batch14CallConnector(env.eco, map[string]any{
			"connector_id": env.selectedID, "tool": "http_request", "scope": "task", "key": taskID,
			"args": map[string]any{"method": "POST", "path": "/echo", "body": "cloud-secret-body"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	wait := callWrite("task-b15-http-1")
	apID := wait["approval_id"].(string)
	upd := lastCloudStatus()
	if upd == nil || upd["task_id"] != "task-b15-http-1" || upd["status"] != "waiting_approval" {
		t.Fatalf("waiting_approval not written back to cloud: %+v", upd)
	}
	if !strings.Contains(fmtAny(upd["events"]), "waiting_approval") || *env.selectedHits != 0 {
		t.Fatalf("cloud waiting event/hits wrong: %+v hits=%d", upd, *env.selectedHits)
	}
	// 云端回写不含加密参数/原始 body。
	if raw, _ := json.Marshal(upd); strings.Contains(string(raw), "cloud-secret-body") {
		t.Fatal("cloud waiting writeback leaked args body")
	}

	// HTTP list：返回 pending，无参数密文。
	code, list := post(`{"action":"list","task_id":"task-b15-http-1"}`)
	if code != 200 || list["ok"] != true || list["count"] != float64(1) {
		t.Fatalf("HTTP list failed: %d %+v", code, list)
	}
	if strings.Contains(mustJSON(list), "args_enc") || strings.Contains(mustJSON(list), "cloud-secret-body") {
		t.Fatalf("HTTP list leaked encrypted args: %s", mustJSON(list))
	}
	// HTTP approve：真实执行 + 云端回写 done（触发完成通知）。
	code, appr := post(`{"action":"decide","approval_id":"` + apID + `","decision":"approve"}`)
	if code != 200 || appr["ok"] != true || appr["approval"].(map[string]any)["status"] != "executed" {
		t.Fatalf("HTTP approve failed: %d %+v", code, appr)
	}
	if *env.selectedHits != 1 {
		t.Fatalf("approved call should hit upstream, hits=%d", *env.selectedHits)
	}
	upd = lastCloudStatus()
	if upd["task_id"] != "task-b15-http-1" || upd["status"] != "done" || !strings.Contains(fmtAny(upd["result"]), "批准") || !strings.Contains(fmtAny(upd["events"]), "completed") {
		t.Fatalf("approve cloud writeback wrong: %+v", upd)
	}

	// HTTP deny：云端回写 cancelled，不执行上游。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-http-2", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	wait2 := callWrite("task-b15-http-2")
	id2 := wait2["approval_id"].(string)
	code, deny := post(`{"action":"decide","approval_id":"` + id2 + `","decision":"deny"}`)
	if code != 200 || deny["ok"] != true || deny["approval"].(map[string]any)["status"] != "denied" {
		t.Fatalf("HTTP deny failed: %d %+v", code, deny)
	}
	if *env.selectedHits != 1 {
		t.Fatal("denied via HTTP must not call upstream")
	}
	upd = lastCloudStatus()
	if upd["task_id"] != "task-b15-http-2" || upd["status"] != "cancelled" || !strings.Contains(fmtAny(upd["result"]), "拒绝") {
		t.Fatalf("deny cloud writeback wrong: %+v", upd)
	}
	// 重复处理 -> 409 approval_not_pending；未知审批 -> 404。
	code, again := post(`{"action":"decide","approval_id":"` + id2 + `","decision":"approve"}`)
	if code != 409 || again["code"] != "approval_not_pending" {
		t.Fatalf("repeat HTTP decide should 409: %d %+v", code, again)
	}
	code, missing := post(`{"action":"decide","approval_id":"appr-not-exist","decision":"approve"}`)
	if code != 404 || missing["code"] != "approval_not_found" {
		t.Fatalf("unknown approval should 404: %d %+v", code, missing)
	}

	// 超时：list 时惰性结算 expired，并回写云端 failed（未执行）。
	if err := env.eco.setMiniTaskConnectorScope("task-b15-http-3", []string{env.selectedID}, "ask"); err != nil {
		t.Fatal(err)
	}
	wait3 := callWrite("task-b15-http-3")
	_ = wait3
	fixed = fixed.Add(11 * time.Minute)
	code, list3 := post(`{"action":"list","task_id":"task-b15-http-3"}`)
	if code != 200 || !strings.Contains(mustJSON(list3), `"status":"expired"`) {
		t.Fatalf("expired approval should be listed expired: %d %s", code, mustJSON(list3))
	}
	upd = lastCloudStatus()
	if upd["task_id"] != "task-b15-http-3" || upd["status"] != "failed" || !strings.Contains(fmtAny(upd["result"]), "超时") {
		t.Fatalf("expired cloud writeback wrong: %+v", upd)
	}
	if *env.selectedHits != 1 {
		t.Fatal("expired approval must never hit upstream")
	}
}
