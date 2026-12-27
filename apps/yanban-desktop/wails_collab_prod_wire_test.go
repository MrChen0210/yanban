package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func prodRoomFixture(t *testing.T) (*roomMessages, roomActor, roomActor, roomActor) {
	t.Helper()
	dir := t.TempDir()
	registry := map[string]string{"asst-a": "助理A", "asst-b": "助理B"}
	r := &roomMessages{
		path: filepath.Join(dir, "room.json"), owner: "desktop-owner",
		member:    func(id string) (string, bool) { n, ok := registry[id]; return n, ok },
		memberIDs: func() []string { return []string{"asst-a", "asst-b"} },
		gate:      &roomGate{path: filepath.Join(dir, "gate.json")},
		boot:      "prod-boot",
	}
	return r, roomActor{"desktop-owner", true}, roomActor{"asst-a", false}, roomActor{"asst-b", false}
}

func mcpSendText(t *testing.T, r *roomMessages, caller, reqID string, payload string) roomWire {
	t.Helper()
	mcp := roomMCP{room: r, memberIDs: r.memberIDs}
	v, err := mcp.invoke(caller, reqID, "collab_message_send", json.RawMessage(payload))
	if err != nil {
		t.Fatalf("collab_message_send %s: %v", payload, err)
	}
	return v.(map[string]any)["message"].(roomWire)
}

func mcpListTexts(t *testing.T, r *roomMessages, caller string) []string {
	t.Helper()
	mcp := roomMCP{room: r, memberIDs: r.memberIDs}
	v, err := mcp.invoke(caller, "list-"+caller, "collab_message_list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, m := range v.(map[string]any)["messages"].([]roomWire) {
		out = append(out, m.Text)
	}
	return out
}

func TestCollabProdMCPUsesSendRich(t *testing.T) {
	r, _, a, b := prodRoomFixture(t)
	// 默认无 mentions 全体可见；reply_to 不改收件人。
	bcast := mcpSendText(t, r, a.ID, "req-bcast-1", `{"text":"普通广播"}`)
	if len(bcast.MentionIDs) != 0 {
		t.Fatalf("no-mention broadcast should not narrow recipients: %+v", bcast)
	}
	if !strings.Contains(strings.Join(mcpListTexts(t, r, b.ID), "|"), "普通广播") {
		t.Fatal("B should see default broadcast")
	}
	directed := mcpSendText(t, r, a.ID, "req-dir-1", `{"text":"只给B","mentions":["助理B"],"reply_to":1}`)
	if directed.ReplyTo != 1 || len(directed.MentionIDs) != 1 || directed.MentionIDs[0] != b.ID {
		t.Fatalf("mentions/reply_to mismatch: %+v", directed)
	}
	if strings.Contains(strings.Join(mcpListTexts(t, r, a.ID), "|"), "只给B\n") {
		t.Fatal("unexpected self list artifact")
	}
	// [PASS] 返回 kind="pass" + hidden=true，成员 B 的 collab_message_list 收不到。
	passWire := mcpSendText(t, r, a.ID, "req-pass-1", `{"text":"[PASS]"}`)
	if passWire.Kind != "pass" || !passWire.Hidden {
		t.Fatalf("[PASS] should be kind=pass hidden=true: %+v", passWire)
	}
	if strings.Contains(strings.Join(mcpListTexts(t, r, b.ID), "|"), "[PASS]") {
		t.Fatal("B must not receive [PASS] via collab_message_list")
	}
	// 接力轮次累计；达到 relay_limit 触发 kind:"stop" 停止事件并关闭全局 gate。
	// 主人通过桌面 HTTP 发起接力起点（重置接力计数）。
	ownerReq := httptest.NewRequest("POST", "/migration/collaboration", strings.NewReader(`{"action":"send","operation":"owner-relay-start","text":"开始接力","mentions":["助理A"]}`))
	ownerReq.Header.Set("Content-Type", "application/json")
	ownerRec := httptest.NewRecorder()
	r.desktop(http.NotFoundHandler()).ServeHTTP(ownerRec, ownerReq)
	if ownerRec.Code != 200 {
		t.Fatalf("owner relay start failed: %d %s", ownerRec.Code, ownerRec.Body.String())
	}
	for i := 0; i < defaultRelayLimit; i++ {
		caller, target := a.ID, "助理B"
		if i%2 == 1 {
			caller, target = b.ID, "助理A"
		}
		w := mcpSendText(t, r, caller, fmt.Sprintf("req-rl-%d", i), `{"text":"接力消息","mentions":["`+target+`"]}`)
		if w.RelayRound != i+1 {
			t.Fatalf("relay_round should accumulate: want %d got %+v", i+1, w)
		}
	}
	over := mcpSendText(t, r, a.ID, "req-rl-over", `{"text":"再接力一次","mentions":["助理B"]}`)
	if len(over.Recipients) != 0 {
		t.Fatalf("over-limit relay must not wake anyone: %+v", over)
	}
	if !r.gate.state().Stopped {
		t.Fatal("relay cap should close global gate")
	}
	page, e := r.page(a, 0)
	if e != nil {
		t.Fatal(e)
	}
	foundStop := false
	for _, m := range page.Messages {
		if m.Kind == "stop" && strings.Contains(m.Text, "接力已达上限") {
			foundStop = true
		}
	}
	if !foundStop {
		t.Fatal("relay cap did not emit kind=stop system event")
	}
}

func TestCollabProdDesktopHTTPUsesSendRichAndSettingsLocked(t *testing.T) {
	r, owner, a, b := prodRoomFixture(t)
	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/migration/collaboration", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
		return rec
	}
	// set_settings 尝试写入 last + relay_limit:2 不得持久化。
	rec := post(`{"action":"set_settings","settings":{"default_route":"last","relay_limit":2}}`)
	if rec.Code != 200 {
		t.Fatalf("set_settings status %d: %s", rec.Code, rec.Body.String())
	}
	var stOut collabSettings
	if e := json.Unmarshal(rec.Body.Bytes(), &stOut); e != nil || stOut.DefaultRoute != routeAll || stOut.RelayLimit != defaultRelayLimit {
		t.Fatalf("set_settings must normalize to fixed defaults: %+v err=%v", stOut, e)
	}
	// 持久化文件重新读取确认不回退 last/2。
	rawState, e := r.loadState()
	if e != nil || rawState.Settings.DefaultRoute != routeAll || rawState.Settings.RelayLimit != defaultRelayLimit {
		t.Fatalf("persisted settings mismatch: %+v", rawState.Settings)
	}
	rec = post(`{"action":"send","operation":"http-owner-1","text":"默认全体"}`)
	if rec.Code != 200 {
		t.Fatalf("owner send failed: %d %s", rec.Code, rec.Body.String())
	}
	var sendOut struct {
		Message roomMessageView `json:"message"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sendOut)
	if sendOut.Message.Kind != "" {
		t.Fatalf("normal owner message kind should be empty: %+v", sendOut.Message)
	}
	for _, actor := range []roomActor{a, b} {
		page, _ := r.page(actor, 0)
		if len(page.Messages) == 0 || page.Messages[0].Text != "默认全体" {
			t.Fatalf("%s should see owner default broadcast", actor.ID)
		}
	}
	// mentions 定向仅被 @ 者可见：@ 助理A 的消息 B 不可见。
	dm := post(`{"action":"send","operation":"http-dir-only-a","text":"仅A可见定向","mentions":["助理A"]}`)
	if dm.Code != 200 {
		t.Fatalf("directed send failed: %d", dm.Code)
	}
	bp, _ := r.page(b, 0)
	for _, m := range bp.Messages {
		if m.Text == "仅A可见定向" {
			t.Fatal("mentions=['助理A'] message leaked to B via desktop HTTP")
		}
	}
	// 幂等重试同一 operation 不应报 message ID already used。
	retry := post(`{"action":"send","operation":"http-dir-only-a","text":"仅A可见定向","mentions":["助理A"]}`)
	if retry.Code != 200 {
		t.Fatalf("idempotent retry failed: %d %s", retry.Code, retry.Body.String())
	}
	// 主人 @ 助理A 启动其回合后，再次插话合并到同一轮 merged_into 非 0，turns 非 idle。
	rec = post(`{"action":"send","operation":"http-owner-2","text":"@助理A 开始任务","mentions":["助理A"]}`)
	if rec.Code != 200 {
		t.Fatalf("@A send failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sendOut)
	// 助理 A 的当前运行轮 origin_seq（默认广播已唤醒 A，取其 stateView 的 origin_seq）。
	view0, _ := r.stateView()
	originSeq := uint64(0)
	for _, tv := range view0.Turns {
		if tv.Member == "助理A" {
			originSeq = tv.OriginSeq
		}
	}
	view, _ := r.stateView()
	workingA := false
	for _, tv := range view.Turns {
		if tv.Member == "助理A" && tv.State == "working" {
			workingA = true
		}
	}
	if !workingA {
		t.Fatalf("turns should progress to working: %+v", view.Turns)
	}
	rec = post(`{"action":"send","operation":"http-owner-3","text":"插话补充约束","mentions":["助理A"]}`)
	if rec.Code != 200 {
		t.Fatalf("interject failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sendOut)
	if sendOut.Message.MergedInto == 0 || sendOut.Message.MergedInto != originSeq {
		t.Fatalf("interjection merged_into expected %d got %d", originSeq, sendOut.Message.MergedInto)
	}
	// stop/resume/stop_all/resume_all 保留通过。
	if rec = post(`{"action":"stop","member":"助理A"}`); rec.Code != 200 || !r.gate.state().Paused[a.ID] || r.gate.state().Paused[b.ID] {
		t.Fatalf("single stop failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec = post(`{"action":"resume","member":"助理A"}`); rec.Code != 200 || r.gate.state().Paused[a.ID] {
		t.Fatalf("single resume failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec = post(`{"action":"stop_all"}`); rec.Code != 200 || !r.gate.state().Stopped {
		t.Fatalf("stop_all failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec = post(`{"action":"resume_all"}`); rec.Code != 200 || r.gate.state().Stopped {
		t.Fatalf("resume_all failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = owner
}
