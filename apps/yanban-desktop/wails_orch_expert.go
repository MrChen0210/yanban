package main

// Go 重写 orchestration.rs 的专家选择（select_expert/score_expert/
// search_terms/infer_department），权重与阈值逐项对齐 Rust。
//
// 候选池差异（如实标注）：Rust 打包 builtin_catalog + agency-agents-zh
// 全量专家包；Go 现行目录是内置科研专家（builtinExperts）+ 本地已下载
// 缓存/自定义专家（expertStore 状态），agency 全量包未打包进 Go
// （远程下载缓存才有）。算法不变，池子跟 Go 现行目录走；部门键沿用
// agencyDepartmentNames（与 Rust DEPARTMENTS 同表）。

import (
	"sort"
	"strings"
)

// orchExpertCandidate 是 select_expert 的候选形状（对齐 crate::Expert
// 用到的字段）。
type orchExpertCandidate struct {
	ID           string
	Name         string
	Description  string
	SystemPrompt string
	Tags         []string
	Version      string
	Department   string // 部门键（engineering/testing…）或中文部门名
	Source       string // builtin | agency-agents-zh | custom
}

// orchDepartmentName 对齐 expert_catalog::department_name。
func orchDepartmentName(id string) string {
	if id == "builtin" {
		return "研伴内置"
	}
	if id == "" || id == "custom" {
		return "我的专家"
	}
	if name, ok := agencyDepartmentNames[id]; ok {
		return name
	}
	return id
}

// expertCandidates 组装候选池：内置在前、缓存/自定义在后
// （Rust builtin 在前、agency 在后；同分先到者胜，顺序有意义）。
func (m *orchSupervisor) expertCandidates() []orchExpertCandidate {
	if m.experts != nil {
		return m.experts()
	}
	return orchBuiltinExpertCandidates()
}

func orchBuiltinExpertCandidates() []orchExpertCandidate {
	out := make([]orchExpertCandidate, 0, len(builtinExperts))
	for _, e := range builtinExperts {
		out = append(out, orchExpertCandidate{
			ID: e.ID, Name: e.Name, Description: e.Description,
			SystemPrompt: e.Persona, Tags: e.Deliverables, Version: "1.0.0",
			Department: e.Department, Source: "builtin",
		})
	}
	return out
}

// orchExpertCandidatesFromStore 内置 + 已下载 agency 缓存 + 自定义。
func orchExpertCandidatesFromStore(store *expertStore) []orchExpertCandidate {
	out := orchBuiltinExpertCandidates()
	if store == nil {
		return out
	}
	st, err := store.read()
	if err != nil {
		return out
	}
	cachedIDs := make([]string, 0, len(st.CachedExperts))
	for id := range st.CachedExperts {
		cachedIDs = append(cachedIDs, id)
	}
	sort.Strings(cachedIDs)
	for _, id := range cachedIDs {
		e := st.CachedExperts[id]
		dept := e.Department
		// 缓存专家 Department 存中文名；能反查部门键则用键参与 +60 部门加分。
		for key, name := range agencyDepartmentNames {
			if name == dept {
				dept = key
				break
			}
		}
		out = append(out, orchExpertCandidate{
			ID: e.ID, Name: e.Name, Description: e.Description,
			SystemPrompt: e.Persona, Tags: e.Deliverables, Version: "1.0.0",
			Department: dept, Source: "agency-agents-zh",
		})
	}
	customIDs := make([]string, 0, len(st.CustomExperts))
	for id := range st.CustomExperts {
		customIDs = append(customIDs, id)
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		e := st.CustomExperts[id]
		out = append(out, orchExpertCandidate{
			ID: e.ID, Name: e.Name, Description: e.Description,
			SystemPrompt: e.Persona, Tags: e.Deliverables, Version: "1.0.0",
			Department: e.Department, Source: "custom",
		})
	}
	return out
}

// orchSelectExpert 对齐 select_expert：任务文本驱动匹配，目标仅兜底；
// 部门命中 +60；最高分 ≥8 采用；否则按推断部门取第一个 agency 专家
// （Go 池无 agency 时取该部门第一个候选，再无则池中第一个）。
func orchSelectExpert(goal string, task *orchTask, candidates []orchExpertCandidate) (orchExpertCandidate, string, bool) {
	text := task.Title + " " + task.Instruction + " " + task.Acceptance + " " + task.Assignee.Name
	if strings.TrimSpace(text) == "" {
		text = goal
	}
	lower := strings.ToLower(text)
	hint := strings.ToLower(task.ExpertHint)
	terms := orchSearchTerms(lower)
	department := orchInferDepartment(lower)
	var best *orchExpertCandidate
	bestScore := 0
	consider := func(score int, expert orchExpertCandidate) {
		if score <= 0 {
			return
		}
		if best == nil || score > bestScore {
			cp := expert
			best = &cp
			bestScore = score
		}
	}
	for _, expert := range candidates {
		score := orchScoreExpert(expert, lower, terms, hint)
		if expert.Department == department {
			score += 60
		}
		consider(score, expert)
	}
	if best != nil && bestScore >= 8 {
		return *best, best.Source, true
	}
	for _, expert := range candidates {
		if expert.Source == "agency-agents-zh" && expert.Department == department {
			return expert, expert.Source, true
		}
	}
	for _, expert := range candidates {
		if expert.Department == department {
			return expert, expert.Source, true
		}
	}
	for _, expert := range candidates {
		if expert.Source == "agency-agents-zh" {
			return expert, expert.Source, true
		}
	}
	if len(candidates) > 0 {
		return candidates[0], candidates[0].Source, true
	}
	return orchExpertCandidate{}, "", false
}

// orchScoreExpert 对齐 score_expert 权重。
func orchScoreExpert(expert orchExpertCandidate, text string, terms map[string]bool, hint string) int {
	name := strings.ToLower(expert.Name)
	description := strings.ToLower(expert.Description)
	tags := strings.ToLower(strings.Join(expert.Tags, " "))
	department := strings.ToLower(orchDepartmentName(expert.Department))
	score := 0
	if strings.TrimSpace(hint) != "" && (strings.Contains(hint, name) || strings.Contains(name, strings.TrimSpace(hint))) {
		score += 80
	}
	for term := range orchSearchTerms(hint) {
		if strings.Contains(name, term) {
			score += 24
		}
		if strings.Contains(tags, term) {
			score += 14
		}
		if strings.Contains(department, term) {
			score += 8
		}
		if strings.Contains(description, term) {
			score += 3
		}
	}
	if strings.Contains(text, name) && len([]rune(name)) >= 2 {
		score += 60
	}
	for term := range terms {
		if strings.Contains(name, term) {
			score += 18
		}
		if strings.Contains(tags, term) {
			score += 10
		}
		if strings.Contains(department, term) {
			score += 7
		}
		if strings.Contains(description, term) {
			score += 2
		}
	}
	return score
}

// orchSearchTerms 对齐 search_terms/flush_term：ASCII 词 + CJK 串及
// 2/3 字滑窗。
func orchSearchTerms(text string) map[string]bool {
	terms := map[string]bool{}
	var token []rune
	flush := func() {
		if len(token) >= 2 {
			terms[string(token)] = true
			allCJK := true
			for _, ch := range token {
				if !orchIsCJK(ch) {
					allCJK = false
					break
				}
			}
			if allCJK {
				for _, size := range []int{2, 3} {
					if len(token) >= size {
						for i := 0; i+size <= len(token); i++ {
							terms[string(token[i:i+size])] = true
						}
					}
				}
			}
		}
		token = token[:0]
	}
	for _, ch := range text {
		switch {
		case ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_':
			if ch >= 'A' && ch <= 'Z' {
				ch += 'a' - 'A'
			}
			token = append(token, ch)
		case orchIsCJK(ch):
			token = append(token, ch)
		default:
			flush()
		}
	}
	flush()
	return terms
}

func orchIsCJK(ch rune) bool {
	return ch >= 0x3400 && ch <= 0x4DBF || ch >= 0x4E00 && ch <= 0x9FFF || ch >= 0xF900 && ch <= 0xFAFF
}

// orchInferDepartment 对齐 infer_department（顺序即优先级）。
func orchInferDepartment(text string) string {
	mappings := []struct {
		needles    []string
		department string
	}{
		{[]string{"用例", "qa", "单元测试", "集成测试", "自动化测试", "回归测试", "验收测试", "test case"}, "testing"},
		{[]string{"审查", "review", "安全", "security"}, "security"},
		{[]string{"设计", "ui", "ux", "frontend", "前端", "页面"}, "design"},
		{[]string{"营销", "运营", "推广", "品牌", "marketing"}, "marketing"},
		{[]string{"产品", "需求", "product"}, "product"},
		{[]string{"数据", "分析", "data", "sql"}, "research"},
		{[]string{"文档", "写作", "write", "docs"}, "marketing"},
		{[]string{"代码", "开发", "实现", "修改", "修复", "bug", "code", "file", "文件", "alpha", "beta", "git"}, "engineering"},
	}
	for _, m := range mappings {
		for _, needle := range m.needles {
			if strings.Contains(text, needle) {
				return m.department
			}
		}
	}
	return "engineering"
}
