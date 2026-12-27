package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type batch13BlockingChatModel struct {
	started chan struct{}
	once    sync.Once
}

func (m *batch13BlockingChatModel) reply(ctx context.Context, _ []chatMessage) (string, error) {
	m.once.Do(func() { close(m.started) })
	<-ctx.Done()
	return "", ctx.Err()
}

func batch13PairMember(t *testing.T, c *roomPairController, fake *roomFakeRelay, id, name string) {
	t.Helper()
	args := json.RawMessage(`{"assistant":"` + name + `","confirm":true}`)
	fake.want = roomRelayRequest{"req-pair-a-" + id, "pair", args}
	if e := c.poll(context.Background(), id); e != nil {
		t.Fatalf("pair request %s: %v", name, e)
	}
	if v, ok := fake.value.(map[string]any); !ok || v["pending"] != true {
		t.Fatalf("pair %s should enter pending state: %#v err=%v", name, fake.value, fake.result)
	}
	if e := c.decide(context.Background(), id, true); e != nil {
		t.Fatalf("allow %s: %v", name, e)
	}
	fake.want = roomRelayRequest{"req-pair-b-" + id, "pair", args}
	if e := c.poll(context.Background(), id); e != nil {
		t.Fatalf("pair confirm %s: %v", name, e)
	}
	if v, ok := fake.value.(map[string]any); !ok || v["bound"] != true {
		t.Fatalf("pair %s not bound: %#v err=%v", name, fake.value, fake.result)
	}
}

func TestBatch13RoomMentionsAutoProfileAndStopAll(t *testing.T) {
	dir := t.TempDir()
	room := &roomMessages{path: filepath.Join(dir, "room.json"), owner: "desktop-owner"}
	fake := &roomFakeRelay{}
	c := newRoomPairController(fake, room, func(roomPairBinding, bool) error { return nil })
	c.gate = &roomGate{path: filepath.Join(dir, "gate.json")}
	ctx := context.Background()

	// 1) 空名称自动生成唯一名称与头像；持久化资料稳定可复现。
	ids := []string{}
	names := []string{}
	for i := 0; i < 3; i++ {
		id, _, e := c.invite(ctx, "")
		if e != nil {
			t.Fatalf("invite empty name #%d: %v", i, e)
		}
		ids = append(ids, id)
	}
	if len(c.snapshot()) != 3 {
		t.Fatalf("snapshot count=%d", len(c.snapshot()))
	}
	seenName := map[string]bool{}
	nameByID := map[string]string{}
	for _, p := range c.snapshot() {
		if strings.TrimSpace(p.Name) == "" || seenName[p.Name] {
			t.Fatalf("auto name invalid/duplicate: %+v", p)
		}
		seenName[p.Name] = true
		nameByID[p.ID] = p.Name
		if !strings.HasPrefix(p.Avatar, "data:image/svg+xml;base64,") || p.IconKey == "" || p.AvatarText == "" {
			t.Fatalf("auto avatar/icon missing: %+v", p)
		}
	}
	names = make([]string, len(ids))
	for i, id := range ids {
		names[i] = nameByID[id]
		if names[i] == "" {
			t.Fatalf("invite id %s missing from snapshot", id)
		}
	}
	// 头像由后端确定性生成，同一 ID/名称重复生成一致。
	if autoRoomProfile(ids[0], names[0]).Avatar != autoRoomProfile(ids[0], names[0]).Avatar {
		t.Fatal("auto avatar not deterministic")
	}
	for i := range ids {
		batch13PairMember(t, c, fake, ids[i], names[i])
	}
	a, b, cc := ids[0], ids[1], ids[2]
	actorA := roomActor{ID: a}
	actorB := roomActor{ID: b}
	actorC := roomActor{ID: cc}

	// 2) 旧字段 mode/default_route/to 被接受但忽略；mentions 为空 = 全体收到。
	postCollab := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/migration/collaboration", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		room.desktop(http.NotFoundHandler()).ServeHTTP(rec, req)
		return rec
	}
	rec := postCollab(`{"action":"send","operation":"op-all","text":"全体通知","mode":"parallel","default_route":"relay","to":"` + a + `"}`)
	if rec.Code != 200 {
		t.Fatalf("broadcast send failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"mode"`) || strings.Contains(rec.Body.String(), `"default_route"`) {
		t.Fatalf("legacy mode/default_route should not be echoed: %s", rec.Body.String())
	}
	for label, act := range map[string]roomActor{"A": actorA, "B": actorB, "C": actorC} {
		page, e := room.page(act, 0)
		if e != nil || len(page.Messages) != 1 || page.Messages[0].Text != "全体通知" || len(page.Messages[0].Mentions) != 0 || page.Messages[0].To != "" {
			t.Fatalf("%s should see broadcast: %+v e=%v", label, page, e)
		}
	}

	// 3) @ 单个：只发给被 @ 的 A；旧 mode/default_route 不得改变收件人集合。
	rec = postCollab(`{"action":"send","operation":"op-one","text":"@A 单聊","mentions":["` + names[0] + `"],"mode":"relay","default_route":"last"}`)
	if rec.Code != 200 {
		t.Fatalf("directed send failed: %d %s", rec.Code, rec.Body.String())
	}
	for label, act := range map[string]roomActor{"A": actorA, "B": actorB, "C": actorC} {
		page, _ := room.page(act, 0)
		got := false
		for _, m := range page.Messages {
			if m.Text == "@A 单聊" {
				got = true
				if m.To != a || len(m.Mentions) != 1 || m.Mentions[0] != a {
					t.Fatalf("directed message recipient wrong: %+v", m)
				}
			}
		}
		if got != (label == "A") {
			t.Fatalf("mentions=[A] visibility %s got=%v", label, got)
		}
	}

	// 4) @ 多个：只发给被 @ 的 A 和 C，B 收不到。
	rec = postCollab(`{"action":"send","operation":"op-multi","text":"@A @C 多聊","mentions":["@` + names[0] + `","` + cc + `"],"mode":"review","default_route":"relay"}`)
	if rec.Code != 200 {
		t.Fatalf("multi mention send failed: %d %s", rec.Code, rec.Body.String())
	}
	for label, act := range map[string]roomActor{"A": actorA, "B": actorB, "C": actorC} {
		page, _ := room.page(act, 0)
		got := false
		for _, m := range page.Messages {
			if m.Text == "@A @C 多聊" {
				got = true
				if len(m.Mentions) != 2 || len(m.MentionIDsCompat()) != 2 {
					t.Fatalf("multi recipients wrong: %+v", m)
				}
			}
		}
		if got != (label == "A" || label == "C") {
			t.Fatalf("mentions=[A,C] visibility %s got=%v", label, got)
		}
	}

	// 5) 未知 @ 明确报错不广播；旧 to 单独传也不能定向。
	rec = postCollab(`{"action":"send","operation":"op-unknown","text":"hi","mentions":["Nobody"]}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unknown mention should 409, got %d %s", rec.Code, rec.Body.String())
	}
	rec = postCollab(`{"action":"send","operation":"op-legacyto","text":"旧to不应定向","to":"` + a + `"}`)
	if rec.Code != 200 {
		t.Fatalf("legacy to send failed: %d %s", rec.Code, rec.Body.String())
	}
	if p, _ := room.page(actorB, 0); !batch13PageHasText(p, "旧to不应定向") {
		t.Fatal("legacy to field overrode new rule: B did not receive broadcast")
	}

	// 6) MCP 助理发送：无 mentions 全体；@ 单个只到被 @ 者；未知报错。
	v, e := c.room.invoke(a, "req-a1", "collab_message_send", json.RawMessage(`{"text":"助理全体通知"}`))
	if e != nil {
		t.Fatal(e)
	}
	wireMsg := v.(map[string]any)["message"].(roomWire)
	if wireMsg.From == "" || wireMsg.Avatar == "" || wireMsg.IconKey == "" {
		t.Fatalf("message missing sender auto profile: %+v", wireMsg)
	}
	if p, _ := room.page(actorC, 0); !batch13PageHasText(p, "助理全体通知") {
		t.Fatal("assistant broadcast missing for C")
	}
	if _, e = c.room.invoke(a, "req-a2", "collab_message_send", json.RawMessage(`{"text":"只给B","mentions":["`+names[1]+`"],"mode":"relay","default_route":"chain"}`)); e != nil {
		t.Fatal(e)
	}
	if p, _ := room.page(actorB, 0); !batch13PageHasText(p, "只给B") {
		t.Fatal("assistant directed message missing for B")
	}
	if p, _ := room.page(actorC, 0); batch13PageHasText(p, "只给B") {
		t.Fatal("assistant directed message leaked to C")
	}
	if _, e = c.room.invoke(a, "req-a3", "collab_message_send", json.RawMessage(`{"text":"x","mentions":["Nobody"]}`)); e == nil {
		t.Fatal("assistant unknown mention accepted")
	}
	// MCP collab_message_list 返回 messages/members/member_profiles，消息带名称头像。
	listRaw, e := c.room.invoke(b, "req-b1", "collab_message_list", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	listMap := listRaw.(map[string]any)
	rows := listMap["messages"].([]roomWire)
	if len(rows) == 0 || rows[0].Avatar == "" || rows[0].IconKey == "" || rows[0].From == "" {
		t.Fatalf("mcp message list lacks auto profile fields: %+v", rows)
	}
	if len(listMap["member_profiles"].([]roomMemberProfile)) < 3 {
		t.Fatalf("mcp member_profiles missing: %+v", listMap)
	}

	// 7) 前端列表契约：/migration/collaboration list 返回 messages 含 sender_avatar/icon_key/mentions 和 members 对象。
	rec = postCollab(`{"action":"list","after":0}`)
	if rec.Code != 200 {
		t.Fatalf("list failed: %d", rec.Code)
	}
	var listOut struct {
		Messages []roomMessageView   `json:"messages"`
		Members  []roomMemberProfile `json:"members"`
	}
	if e := json.Unmarshal(rec.Body.Bytes(), &listOut); e != nil || len(listOut.Messages) == 0 {
		t.Fatalf("list decode: %v %s", e, rec.Body.String())
	}
	if listOut.Messages[0].SenderName == "" || listOut.Messages[0].Avatar == "" || listOut.Messages[0].IconKey == "" {
		t.Fatalf("message view missing sender profile: %+v", listOut.Messages[0])
	}
	foundProfile := false
	for _, m := range listOut.Members {
		if m.Name == names[0] && m.Avatar != "" && m.IconKey != "" {
			foundProfile = true
		}
	}
	if !foundProfile {
		t.Fatalf("members missing auto avatar profile: %+v", listOut.Members)
	}
	// room-pair overview 成员对象带自动头像字段，顶层忽略旧路由，嵌套协作设置仍可读。
	pairReq := httptest.NewRequest("POST", "/migration/room-pair", strings.NewReader(`{"action":"overview","mode":"parallel","default_route":"relay"}`))
	pairReq.Header.Set("Content-Type", "application/json")
	pairRec := httptest.NewRecorder()
	c.desktopPair(http.NotFoundHandler()).ServeHTTP(pairRec, pairReq)
	if pairRec.Code != 200 {
		t.Fatalf("overview failed: %d %s", pairRec.Code, pairRec.Body.String())
	}
	var overview struct {
		Members []publicRoomPair `json:"members"`
		Collab  struct {
			Settings collabSettings `json:"settings"`
		} `json:"collab"`
	}
	if e := json.Unmarshal(pairRec.Body.Bytes(), &overview); e != nil || len(overview.Members) != 3 {
		t.Fatalf("overview decode: %v %s", e, pairRec.Body.String())
	}
	for _, m := range overview.Members {
		if m.Name == "" || m.Avatar == "" || m.IconKey == "" {
			t.Fatalf("overview member profile incomplete: %+v", m)
		}
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(pairRec.Body.Bytes(), &top) != nil || top["mode"] != nil || top["default_route"] != nil || overview.Collab.Settings.DefaultRoute != routeAll || overview.Collab.Settings.RelayLimit == 0 {
		t.Fatalf("overview leaked legacy route fields: %s", pairRec.Body.String())
	}

	// 8) 全部停止：真实取消助理窗口在跑任务并逐个返回结果；聊天流式/非流式取消通道也真实取消。
	chat := newChatStore(filepath.Join(dir, "conversations.json"))
	chat.models["compatible"] = staticChatModel{text: "占位"}
	win := &assistantWindows{chat: chat, path: filepath.Join(dir, "windows.json")}
	entered := make(chan struct{})
	doneRun := make(chan struct{})
	win.run = func(runCtx context.Context, q chatRequest) {
		close(entered)
		<-runCtx.Done()
		close(doneRun)
	}
	c.windows = win
	winDone := make(chan map[string]any, 1)
	go func() {
		// 与 controller poll 真实路径一致：assistantWindows.invokeFor 的 actor 是助理名称。
		v, _, e := win.invokeFor(names[0], "new_window", json.RawMessage(`{"prompt":"持续运行任务","request_id":"stop-all-req-1"}`))
		if e != nil {
			winDone <- map[string]any{"error": e.Error()}
			return
		}
		winDone <- v.(map[string]any)
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("assistant window run did not start")
	}
	stopReq := httptest.NewRequest("POST", "/migration/room-pair", strings.NewReader(`{"action":"stop_all"}`))
	stopReq.Header.Set("Content-Type", "application/json")
	stopRec := httptest.NewRecorder()
	c.desktopPair(http.NotFoundHandler()).ServeHTTP(stopRec, stopReq)
	if stopRec.Code != 200 {
		t.Fatalf("stop_all failed: %d %s", stopRec.Code, stopRec.Body.String())
	}
	var stopOut struct {
		OK           bool             `json:"ok"`
		Stopped      bool             `json:"stopped"`
		StoppedCount int              `json:"stopped_count"`
		Results      []map[string]any `json:"results"`
	}
	if e := json.Unmarshal(stopRec.Body.Bytes(), &stopOut); e != nil || !stopOut.OK || !stopOut.Stopped {
		t.Fatalf("stop_all response invalid: %v %s", e, stopRec.Body.String())
	}
	select {
	case <-doneRun:
	case <-time.After(3 * time.Second):
		t.Fatal("stop_all did not cancel running assistant task")
	}
	if stopOut.StoppedCount != 1 || len(stopOut.Results) != 3 {
		t.Fatalf("stop_all results mismatch: %+v", stopOut)
	}
	stoppedA, idleB := false, false
	for _, r := range stopOut.Results {
		if r["id"] == a && r["status"] == "stopped" && len(r["stopped_tasks"].([]any)) == 1 {
			stoppedA = true
			if r["avatar"] == "" || r["icon_key"] == "" {
				t.Fatalf("stop result missing profile: %+v", r)
			}
		}
		if r["id"] == b && r["status"] == "idle" {
			idleB = true
		}
	}
	if !stoppedA || !idleB {
		t.Fatalf("per-assistant stop results wrong: %+v", stopOut.Results)
	}
	if !c.gate.state().Stopped {
		t.Fatal("stop_all did not set emergency gate")
	}
	// 全局门禁阻止后续工具调用（poll 返回 nil 但内部 dispatch 返回 blocked 错误，不产生假派发）；resume 恢复。
	fake.want = roomRelayRequest{"req-blocked", "list_windows", json.RawMessage(`{}`)}
	fake.value, fake.result = nil, nil
	if e := c.poll(ctx, a); e != nil {
		t.Fatalf("poll transport failed: %v", e)
	}
	if fake.result == nil || !strings.Contains(fake.result.Error(), "急停") {
		t.Fatalf("gate stopped should block non-status tool: value=%#v err=%v", fake.value, fake.result)
	}
	resumed := false
	if _, e := c.gate.set(&resumed, "", nil); e != nil {
		t.Fatal(e)
	}
	// 非流式 chat performSend 也被 cancelAllFlights 真实取消（模型 context 被取消）。
	chat2 := newChatStore(filepath.Join(dir, "conversations2.json"))
	bm := &batch13BlockingChatModel{started: make(chan struct{})}
	chat2.models["compatible"] = bm
	conv, e := chat2.createConversation()
	if e != nil {
		t.Fatal(e)
	}
	sendDone := make(chan error, 1)
	go func() {
		_, err := chat2.performSend(context.Background(), chatRequest{Action: "send", ID: conv.ID, Model: "compatible", Text: "阻塞测试"})
		sendDone <- err
	}()
	select {
	case <-bm.started:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking chat model did not start")
	}
	canceled := chat2.cancelAllFlights()
	if len(canceled) != 1 || canceled[0] != conv.ID {
		t.Fatalf("cancelAllFlights=%v, want [%s]", canceled, conv.ID)
	}
	select {
	case err := <-sendDone:
		if err == nil {
			t.Fatal("canceled chat send returned success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("chat model was not canceled by cancelAllFlights")
	}
}

func (m roomMessage) MentionsCompat() []string   { return m.Mentions }
func (m roomMessage) MentionIDsCompat() []string { return m.Mentions }

func batch13PageHasText(p roomPage, text string) bool {
	for _, m := range p.Messages {
		if m.Text == text {
			return true
		}
	}
	return false
}
