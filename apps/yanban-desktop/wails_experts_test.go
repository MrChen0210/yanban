package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func expertCall(t *testing.T, s *expertStore, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/migration/experts", bytes.NewBufferString(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.middleware(http.NotFoundHandler()).ServeHTTP(w, r)
	return w
}

type expertCatalog struct {
	Experts []expertView `json:"experts"`
	Teams   []expertTeam `json:"teams"`
}

func expertList(t *testing.T, s *expertStore, body string) expertCatalog {
	t.Helper()
	w := expertCall(t, s, body)
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", body, w.Code, w.Body)
	}
	var c expertCatalog
	if json.Unmarshal(w.Body.Bytes(), &c) != nil {
		t.Fatalf("bad catalog %s", w.Body)
	}
	return c
}

func TestExpertCatalogShape(t *testing.T) {
	s := &expertStore{path: filepath.Join(t.TempDir(), "experts-state.json")}
	c := expertList(t, s, `{"action":"list"}`)
	if len(c.Experts) < 12 {
		t.Fatalf("experts=%d want >=12", len(c.Experts))
	}
	if len(c.Teams) < 3 {
		t.Fatalf("teams=%d want >=3", len(c.Teams))
	}
	ids := map[string]bool{}
	for _, e := range c.Experts {
		if e.ID == "" || e.Name == "" || e.Department == "" || e.Description == "" ||
			e.AvatarText == "" || e.AvatarColor == "" || len(e.Deliverables) == 0 || ids[e.ID] {
			t.Fatalf("bad expert %+v", e)
		}
		ids[e.ID] = true
	}
	for _, team := range c.Teams {
		if len(team.Members) == 0 {
			t.Fatalf("empty team %s", team.ID)
		}
		for _, m := range team.Members {
			if !ids[m.ExpertID] || m.Role == "" {
				t.Fatalf("team %s bad member %+v", team.ID, m)
			}
		}
	}
	// 主人方向专家必须在目录里
	for _, want := range []string{"hydrogeochemistry", "groundwater-fluoride", "origin-plotting", "arcgis-pro", "cad-drafting"} {
		if !ids[want] {
			t.Fatalf("missing expert %s", want)
		}
	}
}

func TestExpertPinRecentOrderingAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "experts-state.json")
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.Local)
	s := &expertStore{path: path, now: func() time.Time { return now }}

	// touch 两位：后用的靠前
	expertList(t, s, `{"action":"touch","id":"data-analysis"}`)
	now = now.Add(time.Minute)
	c := expertList(t, s, `{"action":"touch","id":"paper-writing"}`)
	if c.Experts[0].ID != "paper-writing" || c.Experts[1].ID != "data-analysis" {
		t.Fatalf("recent order: %s,%s", c.Experts[0].ID, c.Experts[1].ID)
	}
	if c.Experts[0].UseCount != 1 || c.Experts[0].LastUsedAt != now.UnixMilli() {
		t.Fatalf("touch state %+v", c.Experts[0])
	}
	// 置顶一位未用过的：应压过最近使用排最前
	c = expertList(t, s, `{"action":"pin","id":"cad-drafting"}`)
	if c.Experts[0].ID != "cad-drafting" || !c.Experts[0].Pinned || c.Experts[1].ID != "paper-writing" {
		t.Fatalf("pin order: %s,%s", c.Experts[0].ID, c.Experts[1].ID)
	}
	// 重启（新 store 同路径）置顶与最近保持
	s2 := &expertStore{path: path, now: s.now}
	c = expertList(t, s2, `{"action":"list"}`)
	if c.Experts[0].ID != "cad-drafting" || c.Experts[1].ID != "paper-writing" {
		t.Fatalf("after restart: %s,%s", c.Experts[0].ID, c.Experts[1].ID)
	}
	// 取消置顶后回到最近使用序
	c = expertList(t, s2, `{"action":"unpin","id":"cad-drafting"}`)
	if c.Experts[0].ID != "paper-writing" {
		t.Fatalf("after unpin first=%s", c.Experts[0].ID)
	}
	// 未知专家 404
	if w := expertCall(t, s, `{"action":"pin","id":"nope"}`); w.Code != 404 {
		t.Fatalf("pin unknown: %d", w.Code)
	}
}

func TestExpertSearch(t *testing.T) {
	s := &expertStore{path: filepath.Join(t.TempDir(), "experts-state.json")}
	c := expertList(t, s, `{"action":"search","query":"氟"}`)
	found := false
	for _, e := range c.Experts {
		if e.ID == "groundwater-fluoride" {
			found = true
		}
		if !strings.Contains(e.Name+e.Description+e.Department, "氟") {
			t.Fatalf("search leak: %s", e.ID)
		}
	}
	if !found {
		t.Fatal("fluoride expert not in search results")
	}
	// 按分类搜
	c = expertList(t, s, `{"action":"search","query":"科研绘图"}`)
	if len(c.Experts) == 0 {
		t.Fatal("category search empty")
	}
	// 无结果是空数组不是 null
	w := expertCall(t, s, `{"action":"search","query":"不存在的词xyz"}`)
	if !strings.Contains(w.Body.String(), `"experts":[]`) {
		t.Fatalf("empty search body %s", w.Body)
	}
}

func TestExpertRunAssemblesTaskHonestly(t *testing.T) {
	s := &expertStore{path: filepath.Join(t.TempDir(), "experts-state.json")}
	w := expertCall(t, s, `{"action":"run","id":"arcgis-pro","input":"把 41 个采样点做氟含量插值图"}`)
	if w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	var resp struct {
		Status string `json:"status"`
		Task   struct {
			ExpertID string   `json:"expert_id"`
			Persona  string   `json:"persona"`
			Input    string   `json:"input"`
			Expected []string `json:"expected_deliverables"`
			Prompt   string   `json:"prompt"`
		} `json:"task"`
	}
	if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Status != "ready_for_task" ||
		resp.Task.ExpertID != "arcgis-pro" || resp.Task.Persona == "" ||
		!strings.Contains(resp.Task.Prompt, "41 个采样点") || len(resp.Task.Expected) == 0 {
		t.Fatalf("bad run resp %s", w.Body)
	}
	// run 记最近使用
	c := expertList(t, s, `{"action":"list"}`)
	if c.Experts[0].ID != "arcgis-pro" || c.Experts[0].UseCount != 1 {
		t.Fatalf("run should touch: %+v", c.Experts[0])
	}
	// 空输入拒绝、未知专家 404
	if w := expertCall(t, s, `{"action":"run","id":"arcgis-pro","input":"  "}`); w.Code != 400 {
		t.Fatalf("empty input: %d", w.Code)
	}
	if w := expertCall(t, s, `{"action":"run","id":"nope","input":"x"}`); w.Code != 404 {
		t.Fatalf("unknown expert run: %d", w.Code)
	}
	// 专家团 run：成员与分工齐全
	w = expertCall(t, s, `{"action":"run","team_id":"fluoride-research-team","input":"分析高氟成因"}`)
	var teamResp struct {
		Status string `json:"status"`
		Task   struct {
			Kind    string `json:"kind"`
			Members []struct {
				ExpertID string `json:"expert_id"`
				Role     string `json:"role"`
			} `json:"members"`
		} `json:"task"`
	}
	if json.Unmarshal(w.Body.Bytes(), &teamResp) != nil || teamResp.Status != "ready_for_task" ||
		teamResp.Task.Kind != "team" || len(teamResp.Task.Members) < 3 {
		t.Fatalf("bad team run %s", w.Body)
	}
	// 未知字段拒绝（DisallowUnknownFields）
	if w := expertCall(t, s, `{"action":"list","bogus":1}`); w.Code != 400 {
		t.Fatalf("unknown field: %d", w.Code)
	}
}
