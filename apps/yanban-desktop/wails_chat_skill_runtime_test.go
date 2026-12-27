package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFSSkill(t *testing.T, eco *ecosystemService, id, desc, body string) {
	t.Helper()
	dir := eco.fsSkills.roots[1].Dir // custom scope
	skillDir := filepath.Join(dir, id)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := fsSkillFrontmatter(id, desc, body)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestChatSlashAndSelectedSkillInjectionAndDisabledBlock(t *testing.T) {
	eco, _, _, _, _, dir := newTestEcosystem(t)
	writeFSSkill(t, eco, "ridley-probe-skill", "氟含量探针检测专用流程", "RIDLEY_SKILL_TOKEN_8841 正文步骤")
	s := newChatStore(filepath.Join(dir, "chat.json"))
	s.ecosystem = eco
	f := &chatAttachmentFixture{}
	s.models["demo"] = f
	h := s.middleware(http.NotFoundHandler())
	post := func(body string, wantCode int) string {
		req := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != wantCode {
			t.Fatalf("%s -> %d want %d: %s", body, w.Code, wantCode, w.Body.String())
		}
		return w.Body.String()
	}
	convRaw := post(`{"action":"create"}`, 200)
	var c conversation
	_ = json.Unmarshal([]byte(convRaw), &c)
	hasSystemToken := func() bool {
		for _, m := range f.got {
			if m.Role == "system" && strings.Contains(m.Content, "RIDLEY_SKILL_TOKEN_8841") {
				return true
			}
		}
		return false
	}
	// 1) 纯 /name 斜杠注入 SKILL.md 正文。
	post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"/ridley-probe-skill 运行"}`, 200)
	if !hasSystemToken() || f.attempts != 1 {
		t.Fatalf("slash skill not injected: attempts=%d got=%+v", f.attempts, f.got)
	}
	// 2) UI「选用」写入 ecosystem selection.skill_ids，普通 chat send（不传 skill_ids）也注入正文。
	if _, err := ecoAction(t, eco, "select_skill", `{"skill_id":"ridley-probe-skill","selected":true}`); err != nil {
		t.Fatal(err)
	}
	f.got = nil
	post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"继续处理"}`, 200)
	if !hasSystemToken() {
		t.Fatal("ecosystem selected skill (UI 选用) not injected in normal chat send")
	}
	// 3) 停用技能后 /name 与显式 skill_ids 都 400 invalid_chat_selection 且零上游请求。
	if _, err := ecoAction(t, eco, "set_skill_enabled", `{"skill_id":"ridley-probe-skill","enabled":false}`); err != nil {
		t.Fatal(err)
	}
	before := f.attempts
	req := httptest.NewRequest("POST", "/migration/chat", strings.NewReader(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"/ridley-probe-skill 运行"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_chat_selection") || f.attempts != before {
		t.Fatalf("disabled /name must 400 invalid_chat_selection with zero upstream: code=%d attempts=%d body=%s", w.Code, f.attempts, w.Body.String())
	}
	// 重新启用后继续覆盖/清空语义测试。
	_, _ = ecoAction(t, eco, "set_skill_enabled", `{"skill_id":"ridley-probe-skill","enabled":true}`)
	_ = post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"ok","expert_id":"hydrogeochemistry"}`, 200)
	// 4) 会话已有 expert_id 时，send 只传 expert_team_id -> 400 互斥。
	post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"冲突","expert_team_id":"fluoride-research-team"}`, 400)
	// 5) send 传 skill_ids:[] 清空当轮并写回会话；下一轮省略字段旧 expert 不复活。
	_ = post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"清空选择","skill_ids":[]}`, 200)
	all, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	stored := all[findConversation(all, c.ID)].chatSelection
	if stored.ExpertID != "" || stored.SkillIDs == nil || len(stored.SkillIDs) != 0 {
		t.Fatalf("skill_ids:[] should persist overwrite selection: %+v", stored)
	}
	// 下一轮省略字段不再注入旧 expert 人设。
	f.got = nil
	post(`{"action":"send","id":"`+c.ID+`","model":"demo","text":"下一轮"}`, 200)
	for _, m := range f.got {
		if m.Role == "system" && strings.Contains(m.Content, "【专家设定】") {
			t.Fatalf("old expert revived after skill_ids:[] clear: %s", m.Content)
		}
	}
}
