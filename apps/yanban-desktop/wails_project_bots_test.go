package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProjectBotHTTP(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
		case "/v1/chat/completions":
			hits.Add(1)
			var req struct {
				Messages []chatMessage `json:"messages"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 {
				t.Error("invalid messages")
			}
			usage := `,"usage":{"prompt_tokens":2,"completion_tokens":3}`
			if strings.Contains(mustJSON(req), "unknown-test") {
				usage = ""
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"actual-output"}}]`+usage+"}")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gateway := newMagpieGateway()
	gateway.key = func() string { return "" }
	gateway.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: srv.URL + "/v1"}} }
	eco.delegation.hub = newModelHub(nil, nil, gateway, nil)
	var user atomic.Value
	user.Store("a")
	newHandler := func() http.Handler {
		p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return user.Load().(string) })}
		return p.middleware(http.NotFoundHandler())
	}
	h := newHandler()
	type result struct {
		Bots         []projectBot
		Bot          projectBot
		Deduplicated bool
		Stale        []string `json:"reselect_roles"`
		Code         string   `json:"error_code"`
	}
	call := func(body string, code int) result {
		t.Helper()
		r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var res result
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		return res
	}
	call(`{"action":"bot_confirm","template_id":"dev-team","role_models":{"后端":"magpie:demo"}}`, 200)
	h = newHandler()
	res := call(`{"action":"bot_plan","template_id":"dev-team","goal":"编写文档"}`, 200)
	if len(res.Bots) != 4 || res.Bots[2].Model != "magpie:demo" || !res.Bots[0].NeedsModel {
		t.Fatal(res)
	}
	id := res.Bots[2].ID
	res = call(`{"action":"bot_save","template_id":"dev-team","bot_id":"`+id+`","name":"开发","role":"后端","goal":"write","max_tokens":5}`, 200)
	if res.Bots[2].Source != "auto" || res.Bots[2].Name != "开发" {
		t.Fatal(res)
	}
	manual := call(`{"action":"bot_save","goal":"unknown-test","role":"测试","model":"magpie:demo"}`, 200).Bots[4]
	if manual.Source != "manual" {
		t.Fatal(manual)
	}
	dispatch := func(id, key string) string {
		return `{"action":"bot_dispatch","bot_id":"` + id + `","request_id":"` + key + `"}`
	}
	wait := func(i int) projectBot {
		t.Helper()
		for j := 0; j < 200; j++ {
			bot := call(`{"action":"bot_list"}`, 200).Bots[i]
			if bot.Status != "running" {
				return bot
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timeout")
		return projectBot{}
	}
	if r := call(dispatch(id, "one"), 200); r.Bot.Status != "running" {
		t.Fatal(r)
	}
	if !call(dispatch(id, "one"), 200).Deduplicated {
		t.Fatal("retry not deduplicated")
	}
	if bot := wait(2); bot.Output != "actual-output" || bot.Tokens != 5 || bot.Status != "completed" {
		t.Fatal(bot)
	}
	h = newHandler()
	if !call(dispatch(id, "one"), 200).Deduplicated || hits.Load() != 1 {
		t.Fatal(hits.Load())
	}
	if call(dispatch(manual.ID, "one"), 409).Code != "request_id_conflict" {
		t.Fatal("wrong scope")
	}
	if call(dispatch(id, "two"), 409).Code != "usage_limit" {
		t.Fatal("budget")
	}
	call(dispatch(manual.ID, "three"), 200)
	if !wait(4).UsageUnknown || call(dispatch(manual.ID, "four"), 409).Code != "usage_limit" || hits.Load() != 2 {
		t.Fatal("unknown usage")
	}
	if call(`{"action":"bot_dispatch","goal":"different","bot_id":"`+id+`","request_id":"one"}`, 400).Code != "invalid_request" {
		t.Fatal("dispatch override")
	}
	path := filepath.Join(dir, "project-bots-a.json")
	b := newProjectBots(dir, eco, func() string { return "a" })
	file, err := b.load(path)
	if err != nil {
		t.Fatal(err)
	}
	file.Bots[4].Status = "running"
	file.Bots[4].UsageUnknown = false
	if err = saveBotFile(path, file); err != nil {
		t.Fatal(err)
	}
	h = newHandler()
	if !call(dispatch(manual.ID, "three"), 200).Deduplicated || wait(4).Status != "interrupted" || hits.Load() != 2 {
		t.Fatal("restart replayed")
	}
	if call(dispatch(manual.ID, "new-request"), 409).Code != "usage_limit" {
		t.Fatal("interrupted did not block")
	}
	call(`{"action":"bot_ack_usage","bot_id":"`+manual.ID+`","request_id":"three"}`, 200)
	call(dispatch(manual.ID, "new-request"), 200)
	if !wait(4).UsageUnknown || hits.Load() != 3 {
		t.Fatal("unexpected retry")
	}
	user.Store("b")
	if len(call(`{"action":"bot_list"}`, 200).Bots) != 0 {
		t.Fatal("account leaked")
	}
	user.Store("a")
	eco.delegation.connected = func(context.Context) (map[string]bool, error) { return map[string]bool{}, nil }
	res = call(`{"action":"bot_list","template_id":"dev-team"}`, 200)
	if len(res.Stale) != 1 || !res.Bots[2].NeedsModel {
		t.Fatal(res)
	}
	if call(dispatch(id, "retry"), 409).Code != "model_not_connected" {
		t.Fatal("stale")
	}
	if rows := splitProjectGoal("前端组件\n后端接口"); len(rows) != 3 || rows[1][0] != "后端" {
		t.Fatal(rows)
	}
}

func TestProjectBotExplicitModelPriority(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	eco.delegation.connected = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"magpie:m1": true, "magpie:m2": true, "magpie:m3": true}, nil
	}
	p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return "acct-prio" })}
	h := p.middleware(http.NotFoundHandler())
	call := func(body string, code int) map[string]any {
		t.Helper()
		r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s => %d %s", body, w.Code, w.Body.String())
		}
		var out map[string]any
		if json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("bad json: %s", w.Body.String())
		}
		return out
	}
	call(`{"action":"bot_confirm","template_id":"dev-team","role_models":{"前端":"magpie:m1","后端":"magpie:m1"}}`, 200)
	raw := call(`{"action":"bot_plan","template_id":"dev-team","goal":"开发页面"}`, 200)
	botsJSON, _ := json.Marshal(raw["bots"])
	var planned []projectBot
	_ = json.Unmarshal(botsJSON, &planned)
	if len(planned) != 4 || planned[1].Source != "auto" || planned[1].Model != "magpie:m1" {
		t.Fatalf("unexpected planned bots: %+v", planned)
	}
	// 编辑自动生成的 Bot，显式指定 model=magpie:m2，保留 source=auto
	call(`{"action":"bot_save","template_id":"dev-team","bot_id":"`+planned[1].ID+`","role":"前端","goal":"精修页面","model":"magpie:m2"}`, 200)
	// 新建手动 Bot，省略 model 走 role_models[后端]=magpie:m1
	call(`{"action":"bot_save","template_id":"dev-team","role":"后端","goal":"补接口"}`, 200)
	// 更新模板映射为 magpie:m3：未显式指定模型的 Bot 跟随更新，显式指定 magpie:m2 的 Bot 保持优先
	listRaw := call(`{"action":"bot_confirm","template_id":"dev-team","role_models":{"前端":"magpie:m3","后端":"magpie:m3"}}`, 200)
	botsJSON, _ = json.Marshal(listRaw["bots"])
	var after []projectBot
	_ = json.Unmarshal(botsJSON, &after)
	if len(after) != 5 {
		t.Fatalf("expected 5 bots, got %d", len(after))
	}
	if after[1].Source != "auto" || after[1].Model != "magpie:m2" || !after[1].ExplicitModel {
		t.Fatalf("explicit model not preserved: %+v", after[1])
	}
	if after[2].Source != "auto" || after[2].Model != "magpie:m3" {
		t.Fatalf("mapped auto bot not updated: %+v", after[2])
	}
	if after[4].Source != "manual" || after[4].Model != "magpie:m3" {
		t.Fatalf("mapped manual bot not updated: %+v", after[4])
	}
}

func TestProjectBotAccountSwitchInterruptsRunning(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	started := make(chan struct{}, 1)
	canceled := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
		case "/v1/chat/completions":
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
				select {
				case canceled <- struct{}{}:
				default:
				}
				return
			case <-time.After(5 * time.Second):
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"late"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gateway := newMagpieGateway()
	gateway.key = func() string { return "" }
	gateway.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: srv.URL + "/v1"}} }
	eco.delegation.hub = newModelHub(nil, nil, gateway, nil)

	var user atomic.Value
	user.Store("acct-a")
	p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return user.Load().(string) })}
	h := p.middleware(http.NotFoundHandler())
	call := func(body string, code int) struct {
		Bots []projectBot `json:"bots"`
		Bot  projectBot   `json:"bot"`
	} {
		t.Helper()
		r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var res struct {
			Bots []projectBot `json:"bots"`
			Bot  projectBot   `json:"bot"`
		}
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s => %d %s", body, w.Code, w.Body.String())
		}
		return res
	}
	bot := call(`{"action":"bot_save","role":"后端","goal":"long task","model":"magpie:demo"}`, 200).Bots[0]
	call(`{"action":"bot_dispatch","bot_id":"`+bot.ID+`","request_id":"req-switch-1"}`, 200)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream model call did not start")
	}
	// 切换账号：应中断旧请求，不串写到 acct-b
	user.Store("acct-b")
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream call was not canceled on account switch")
	}
	if len(call(`{"action":"bot_list"}`, 200).Bots) != 0 {
		t.Fatal("acct-a bot leaked into acct-b")
	}
	user.Store("acct-a")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got := call(`{"action":"bot_list"}`, 200).Bots[0]
		if got.Status == "interrupted" && got.Error == "account_changed" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("acct-a bot was not marked interrupted after account switch: %+v", call(`{"action":"bot_list"}`, 200).Bots[0])
}

func TestProjectBotWorkdirAgentTemplateAndPermissionOut(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	gateway := newMagpieGateway()
	gateway.key = func() string { return "" }
	gateway.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: srv.URL + "/v1"}} }
	eco.delegation.hub = newModelHub(nil, nil, gateway, nil)
	newHandler := func() http.Handler {
		p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return "u" })}
		return p.middleware(http.NotFoundHandler())
	}
	h := newHandler()
	type result struct {
		Bots []projectBot
		Code string `json:"error_code"`
	}
	call := func(body string, code int) result {
		t.Helper()
		r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var res result
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		return res
	}

	first := call(`{"action":"bot_save","role":"文献调研","goal":"整理文献","model":"magpie:demo","workdir":"D:/research/lab","agent":"claude","templateId":"bth-abc","permission":"confirm"}`, 200)
	if len(first.Bots) != 1 {
		t.Fatalf("bots: %+v", first.Bots)
	}
	b := first.Bots[0]
	if b.Workdir != "D:/research/lab" || b.Agent != "claude" || b.TemplateRef != "bth-abc" || b.Permission != "confirm" {
		t.Fatalf("new bot fields: %+v", b)
	}

	// 未提交这些字段的编辑保留旧值
	edit := call(`{"action":"bot_save","bot_id":"`+b.ID+`","role":"文献调研","goal":"整理文献2","model":"magpie:demo"}`, 200).Bots[0]
	if edit.Workdir != "D:/research/lab" || edit.Agent != "claude" || edit.TemplateRef != "bth-abc" || edit.Permission != "confirm" {
		t.Fatalf("edit should keep fields: %+v", edit)
	}

	// 显式清空 + 改为 full 回读为 full
	edit2 := call(`{"action":"bot_save","bot_id":"`+b.ID+`","role":"文献调研","goal":"整理文献3","model":"magpie:demo","workdir":"","agent":"","templateId":"","permission":"full"}`, 200).Bots[0]
	if edit2.Workdir != "" || edit2.Agent != "" || edit2.TemplateRef != "" || edit2.Permission != "full" {
		t.Fatalf("explicit clear: %+v", edit2)
	}

	ro := call(`{"action":"bot_save","bot_id":"`+b.ID+`","role":"文献调研","goal":"整理文献4","model":"magpie:demo","permission":"readonly"}`, 200).Bots[0]
	if ro.Permission != "readonly" {
		t.Fatalf("readonly should round-trip: %+v", ro)
	}

	bad := call(`{"action":"bot_save","role":"文献调研","goal":"x","model":"magpie:demo","agent":"unknown"}`, 400)
	if bad.Code != "invalid_agent" {
		t.Fatalf("invalid agent should be rejected: %+v", bad)
	}

	// 重启后字段仍落盘：worker 账本文件按账号区分，重新挂一个 handler 读回
	h = newHandler()
	list := call(`{"action":"bot_list"}`, 200)
	if len(list.Bots) != 1 || list.Bots[0].Permission != "readonly" || list.Bots[0].Agent != "" || list.Bots[0].TemplateRef != "" {
		t.Fatalf("persisted bot: %+v", list.Bots)
	}
}
