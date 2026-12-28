package main

// 夜里第二轮假功能大项接线验证：设置全字段落盘、脱敏自定义词/记录、
// 产物主页面动作与多格式导出、分享中继、Bot 删除、清空数据。
import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prefCall(t *testing.T, p *preferences, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/migration/preferences", nil)
	} else {
		r = httptest.NewRequest(method, "/migration/preferences", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	p.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

func TestSettingsFullFieldsPersistAndPartialMerge(t *testing.T) {
	dir := t.TempDir()
	p := &preferences{path: filepath.Join(dir, "preferences.json")}
	// 旧存档只有六字段：读出来补齐默认值
	if err := os.WriteFile(p.path, []byte(`{"appearance":"dark","font_scale":4,"permission":"ask"}`), 0600); err != nil {
		t.Fatal(err)
	}
	w := prefCall(t, p, "GET", "")
	var got map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if got["appearance"] != "dark" || got["language"] != "zh-CN" || got["mem_local"] != true ||
		got["auto_start"] != false || got["pers_name"] != "研伴" || got["permission_mode"] != "ask" {
		t.Fatalf("defaults not filled: %v", got)
	}
	// 设置页整包保存（preferences_set 形状）
	w = prefCall(t, p, "PUT", `{"appearance":"light","font_scale":2,"language":"en","accent":"pine","close_behavior":"tray","mem_local":false,"agent_economy":false,"pers_call":"主人","pers_instruction":"先查后答","agent_blocked_apps":["微信"],"flow_queue":"immediate","proxy_mode":"manual","proxy_url":"http://127.0.0.1:7890"}`)
	if w.Code != 200 {
		t.Fatalf("put full: %d %s", w.Code, w.Body)
	}
	// 重启回读
	p2 := &preferences{path: p.path}
	w = prefCall(t, p2, "GET", "")
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["accent"] != "pine" || got["mem_local"] != false || got["pers_call"] != "主人" ||
		got["flow_queue"] != "immediate" || got["proxy_url"] != "http://127.0.0.1:7890" {
		t.Fatalf("not persisted: %v", got)
	}
	if apps, _ := got["agent_blocked_apps"].([]any); len(apps) != 1 || apps[0] != "微信" {
		t.Fatalf("blocked apps: %v", got["agent_blocked_apps"])
	}
	// 部分 PUT（旧前端只改字号）不冲掉其余设置
	w = prefCall(t, p2, "PUT", `{"appearance":"light","font_scale":5}`)
	if w.Code != 200 {
		t.Fatalf("put partial: %d %s", w.Code, w.Body)
	}
	w = prefCall(t, p2, "GET", "")
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["font_scale"] != float64(5) || got["accent"] != "pine" || got["permission"] != "ask" {
		t.Fatalf("partial merge clobbered: %v", got)
	}
	// 非法枚举拒绝且不落盘
	if w = prefCall(t, p2, "PUT", `{"accent":"rainbow"}`); w.Code != 400 {
		t.Fatalf("invalid enum accepted: %d %s", w.Code, w.Body)
	}
}

func TestRedactCustomWordsAndLog(t *testing.T) {
	dir := t.TempDir()
	initRedactWords(dir)
	defer initRedactWords("")
	if _, err := redactWords.set([]string{"氟计划", "ZK01"}); err != nil {
		t.Fatal(err)
	}
	masked, mapping, err := Redact("氟计划的 ZK01 样品，手机 13800138000")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, "氟计划") || strings.Contains(masked, "ZK01") || strings.Contains(masked, "13800138000") {
		t.Fatalf("not masked: %s", masked)
	}
	if restored := Restore(masked, mapping); !strings.Contains(restored, "氟计划") {
		t.Fatalf("restore: %s", restored)
	}
	// 重启后自定义词仍在（落盘）
	initRedactWords(dir)
	if words := redactWords.get(); len(words) != 2 {
		t.Fatalf("words not persisted: %v", words)
	}
	// 记录只含类型/数量/时间
	rows := redactionLogList(50)
	found := false
	for _, row := range rows {
		if row.KindLabel == "自定义词" && row.Count == 2 && row.AtMS > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("log missing custom words: %+v", rows)
	}
	// HTTP 动作
	h := redactMiddleware(http.NotFoundHandler())
	r := httptest.NewRequest("POST", "/migration/redact", strings.NewReader(`{"action":"words_get"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "氟计划") {
		t.Fatalf("words_get: %d %s", w.Code, w.Body)
	}
	if _, err := redactWords.set(nil); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactMainPageActionsAndExport(t *testing.T) {
	dir := t.TempDir()
	s := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	// 新建空白产物（前端只传 kind+title，模板由后端填）
	w := artifactCall(t, s, `{"action":"create","kind":"slides","title":"未命名演示文稿"}`)
	if w.Code != 200 {
		t.Fatalf("create slides: %d %s", w.Code, w.Body)
	}
	var created struct {
		Artifact artifact `json:"artifact"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id := created.Artifact.ID
	if len(created.Artifact.Versions) != 1 || !strings.Contains(created.Artifact.Versions[0].Content, "未命名演示") {
		t.Fatalf("blank template missing: %s", w.Body)
	}
	// 保存新版本带 note、恢复旧版本、重命名、收藏显式、复制
	_ = artifactCall(t, s, `{"action":"add-version","id":"`+id+`","content":"# 第一页\n- 要点\n---\n# 第二页\n- 结论","note":"手动编辑"}`)
	w = artifactCall(t, s, `{"action":"restore-version","id":"`+id+`","version":1}`)
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if len(created.Artifact.Versions) != 3 {
		t.Fatalf("restore-version: %s", w.Body)
	}
	_ = artifactCall(t, s, `{"action":"rename","id":"`+id+`","title":"氟报告演示"}`)
	w = artifactCall(t, s, `{"action":"favorite","id":"`+id+`","favorite":true}`)
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if !created.Artifact.Favorite || created.Artifact.Title != "氟报告演示" {
		t.Fatalf("rename/favorite: %s", w.Body)
	}
	w = artifactCall(t, s, `{"action":"duplicate","id":"`+id+`"}`)
	var dup struct {
		Artifact artifact `json:"artifact"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &dup)
	if dup.Artifact.ID == id || !strings.Contains(dup.Artifact.Title, "副本") {
		t.Fatalf("duplicate: %s", w.Body)
	}
	// list all 含回收站
	_ = artifactCall(t, s, `{"action":"delete","id":"`+dup.Artifact.ID+`"}`)
	w = artifactCall(t, s, `{"action":"list","all":true}`)
	var list []artifact
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 2 {
		t.Fatalf("list all: %s", w.Body)
	}
	w = artifactCall(t, s, `{"action":"empty-trash"}`)
	if !strings.Contains(w.Body.String(), `"removed_count":1`) {
		t.Fatalf("empty-trash: %s", w.Body)
	}
	// 多格式导出真落盘
	for _, format := range []string{"pptx", "pdf", "md"} {
		w = artifactCall(t, s, fmt.Sprintf(`{"action":"export-format","id":"%s","format":"%s","version":2}`, id, format))
		if format == "pdf" && w.Code != 200 {
			// 无中文字体的环境（如本机 Linux）必须如实报错，不许假成功；
			// Windows 目标机有 simhei/msyh 时走下方 %PDF 校验。
			if !strings.Contains(w.Body.String(), "字体") {
				t.Fatalf("export pdf: %d %s", w.Code, w.Body)
			}
			continue
		}
		if w.Code != 200 {
			t.Fatalf("export %s: %d %s", format, w.Code, w.Body)
		}
		var res struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		data, err := os.ReadFile(res.Path)
		if err != nil || len(data) == 0 {
			t.Fatalf("export %s file: %v", format, err)
		}
		if format == "pptx" {
			zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("pptx not zip: %v", err)
			}
			names := map[string]bool{}
			for _, f := range zr.File {
				names[f.Name] = true
			}
			if !names["ppt/slides/slide1.xml"] || !names["ppt/slides/slide2.xml"] {
				t.Fatalf("pptx slides missing: %v", names)
			}
		}
		if format == "pdf" && !bytes.HasPrefix(data, []byte("%PDF")) {
			t.Fatalf("pdf header: %q", data[:8])
		}
	}
	// 图表 PNG + Excel、表格 Excel、文档 Word
	w = artifactCall(t, s, `{"action":"create","kind":"chart","title":"氟含量图","content":"{\"title\":\"氟\",\"threshold\":1.0,\"data\":[[\"ZK01\",0.8],[\"ZK02\",1.4]]}"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	chartID := created.Artifact.ID
	for _, format := range []string{"png", "xlsx", "json"} {
		w = artifactCall(t, s, fmt.Sprintf(`{"action":"export-format","id":"%s","format":"%s"}`, chartID, format))
		if w.Code != 200 {
			t.Fatalf("chart export %s: %d %s", format, w.Code, w.Body)
		}
		var res struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		data, _ := os.ReadFile(res.Path)
		if format == "png" && !bytes.HasPrefix(data, []byte("\x89PNG")) {
			t.Fatalf("png header bad")
		}
		if format == "xlsx" && !bytes.HasPrefix(data, []byte("PK")) {
			t.Fatalf("xlsx not zip")
		}
	}
	w = artifactCall(t, s, `{"action":"create","kind":"doc","title":"报告","content":"# 标题\n\n正文"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	w = artifactCall(t, s, fmt.Sprintf(`{"action":"export-format","id":"%s","format":"docx"}`, created.Artifact.ID))
	if w.Code != 200 {
		t.Fatalf("docx export: %d %s", w.Code, w.Body)
	}
	// 产物位置设置与回读
	newBase := filepath.Join(dir, "moved")
	w = artifactCall(t, s, `{"action":"root-set","path":`+mustJSONString(newBase)+`}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Artifacts") {
		t.Fatalf("root-set: %d %s", w.Code, w.Body)
	}
	w = artifactCall(t, s, `{"action":"root"}`)
	if !strings.Contains(w.Body.String(), "moved") {
		t.Fatalf("root get: %s", w.Body)
	}
}

func TestArtifactShareRelay(t *testing.T) {
	var gotAction string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotAction, _ = body["action"].(string)
		if body["access_token"] != "tok" {
			t.Errorf("token not in body: %v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		if gotAction == "share_create" {
			fmt.Fprint(w, `{"ok":true,"data":{"url":"https://example.test/s/abc","share_token":"st1","expires_at_ms":9999999999999}}`)
		} else {
			fmt.Fprint(w, `{"ok":true,"data":{}}`)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	s := &artifactStore{path: filepath.Join(dir, "artifacts.json")}
	s.shareCreds = func() (string, string, bool) { return srv.URL, "tok", true }
	w := artifactCall(t, s, `{"action":"create","kind":"doc","title":"分享报告","content":"公开内容"}`)
	var created struct {
		Artifact artifact `json:"artifact"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	id := created.Artifact.ID
	w = artifactCall(t, s, `{"action":"share-get","id":"`+id+`"}`)
	if !strings.Contains(w.Body.String(), `"logged_in":true`) {
		t.Fatalf("share-get: %s", w.Body)
	}
	w = artifactCall(t, s, `{"action":"share-enable","id":"`+id+`","days":7,"code_on":true}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "example.test/s/abc") {
		t.Fatalf("share-enable: %d %s", w.Code, w.Body)
	}
	if gotAction != "share_create" {
		t.Fatalf("relay action: %s", gotAction)
	}
	// 列表不回 share_token
	w = artifactCall(t, s, `{"action":"list","all":true}`)
	if strings.Contains(w.Body.String(), "st1") {
		t.Fatalf("share token leaked: %s", w.Body)
	}
	w = artifactCall(t, s, `{"action":"share-disable","id":"`+id+`"}`)
	if w.Code != 200 || gotAction != "share_revoke" {
		t.Fatalf("share-disable: %d %s action=%s", w.Code, w.Body, gotAction)
	}
	// 未登录如实报错
	s.shareCreds = func() (string, string, bool) { return srv.URL, "", false }
	w = artifactCall(t, s, `{"action":"share-enable","id":"`+id+`","days":7}`)
	if w.Code == 200 || !strings.Contains(w.Body.String(), "登录") {
		t.Fatalf("share without login: %d %s", w.Code, w.Body)
	}
}

func TestBotDeleteAndDataClear(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"demo"}]}`)
	}))
	defer srv.Close()
	gateway := newMagpieGateway()
	gateway.key = func() string { return "" }
	gateway.candidates = func() []magpieCandidate { return []magpieCandidate{{Base: srv.URL + "/v1"}} }
	eco.delegation.hub = newModelHub(nil, nil, gateway, nil)
	p := &projects{path: filepath.Join(dir, "projects.json"), bots: newProjectBots(dir, eco, func() string { return "acct" })}
	h := p.middleware(http.NotFoundHandler())
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/migration/projects", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := call(`{"action":"bot_save","role":"后端","goal":"写接口","model":"magpie:demo"}`)
	if w.Code != 200 {
		t.Fatalf("bot_save: %d %s", w.Code, w.Body)
	}
	var res struct {
		Bots []projectBot `json:"bots"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if len(res.Bots) != 1 {
		t.Fatalf("bots: %s", w.Body)
	}
	botID := res.Bots[0].ID
	w = call(`{"action":"bot_delete","bot_id":"` + botID + `"}`)
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || len(res.Bots) != 0 {
		t.Fatalf("bot_delete: %d %s", w.Code, w.Body)
	}
	if w = call(`{"action":"bot_delete","bot_id":"` + botID + `"}`); w.Code != 404 {
		t.Fatalf("bot_delete missing: %d %s", w.Code, w.Body)
	}

	// 清空数据：对话/项目/记忆清零，设置保留，日志落盘
	for name, content := range map[string]string{
		"conversations.json": `[{"id":"c1"},{"id":"c2"}]`,
		"projects.json":      `[{"id":"p1"}]`,
		"shared-memory.json": `[{"id":1},{"id":2},{"id":3}]`,
		"preferences.json":   `{"appearance":"dark"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	v, handled, err := eco.action("desktop", "clear_user_data", json.RawMessage(`{"confirm":true}`))
	if !handled || err != nil {
		t.Fatalf("clear: handled=%v err=%v", handled, err)
	}
	out, _ := v.(map[string]any)
	if out["removed_tasks"] != 2 || out["removed_projects"] != 1 || out["removed_memories"] != 3 {
		t.Fatalf("clear counts: %v", out)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "preferences.json")); !strings.Contains(string(data), "dark") {
		t.Fatalf("preferences clobbered: %s", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "data-clear-log.json")); err != nil {
		t.Fatalf("clear log: %v", err)
	}
	// 未确认拒绝
	if _, _, err := eco.action("desktop", "clear_user_data", json.RawMessage(`{}`)); err == nil {
		t.Fatal("clear without confirm accepted")
	}
}
