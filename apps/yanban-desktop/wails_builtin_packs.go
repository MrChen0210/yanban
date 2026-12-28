package main

// 内置技能包（Rust crates/yanban-core/src/builtin_packs.rs 的 Go 重写）：
// Superpowers / Ponytail / ECC 精选 + 研伴科研技能，上游文本只是数据，
// 不执行任何代码；许可文件随包保留。数据文件从 crates/yanban-core/data/
// builtin-packs/ 字节一致复制到 builtin_packs/（Go embed 不能跨目录引用
// 仓库根，Rust include_str 的等价落点）。现有 Go 只有 ECC 三条常驻规则
// （wails_ecc_rules.go），27 个包技能与科研专家此前缺失，本文件补缺口。
// HTTP 面：POST /migration/builtin-packs。

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

//go:embed builtin_packs/skills.json
var builtinPacksSkillsJSON []byte

//go:embed builtin_packs/SUPERPOWERS-LICENSE
var builtinPacksSuperpowersLicense string

//go:embed builtin_packs/PONYTAIL-LICENSE
var builtinPacksPonytailLicense string

//go:embed builtin_packs/ECC-LICENSE
var builtinPacksECCLicense string

// builtinPackSkill 对齐 Rust skills::Skill 的 JSON 形状。
type builtinPackSkill struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Version      string   `json:"version"`
	Trigger      string   `json:"trigger"`
	Category     string   `json:"category"`
	Instructions string   `json:"instructions"`
	OriginalName string   `json:"original_name,omitempty"`
	License      string   `json:"license,omitempty"`
	Scripts      []string `json:"scripts,omitempty"`
	Resources    []string `json:"resources,omitempty"`
	Builtin      bool     `json:"builtin,omitempty"`
}

var (
	builtinPacksOnce   sync.Once
	builtinPacksSkills []builtinPackSkill
	builtinPacksErr    error
)

func builtinPackSkills() ([]builtinPackSkill, error) {
	builtinPacksOnce.Do(func() {
		var pack struct {
			SchemaVersion int                `json:"schema_version"`
			Skills        []builtinPackSkill `json:"skills"`
		}
		if err := json.Unmarshal(builtinPacksSkillsJSON, &pack); err != nil {
			builtinPacksErr = fmt.Errorf("内置技能包数据损坏：%w", err)
			return
		}
		if pack.SchemaVersion != 1 {
			builtinPacksErr = fmt.Errorf("内置技能包 schema_version=%d，期望 1", pack.SchemaVersion)
			return
		}
		seen := map[string]bool{}
		for _, s := range pack.Skills {
			if seen[s.ID] {
				builtinPacksErr = fmt.Errorf("内置技能包 id 重复：%s", s.ID)
				return
			}
			seen[s.ID] = true
		}
		builtinPacksSkills = pack.Skills
	})
	return builtinPacksSkills, builtinPacksErr
}

// builtinPacksRegistrySummary 内置技能注册表摘要：总数、各分类计数、
// ECC 精选技能 id 列表（供注册表刷新后校验构成）。
func builtinPacksRegistrySummary() (int, map[string]int, []string, error) {
	skills, err := builtinPackSkills()
	if err != nil {
		return 0, nil, nil, err
	}
	byCategory := map[string]int{}
	eccIDs := []string{}
	for _, s := range skills {
		byCategory[s.Category]++
		if strings.HasPrefix(s.ID, "ecc-") {
			eccIDs = append(eccIDs, s.ID)
		}
	}
	return len(skills), byCategory, eccIDs, nil
}

func builtinPacksIsPackSkill(id string) bool {
	skills, err := builtinPackSkills()
	if err != nil {
		return false
	}
	for _, s := range skills {
		if s.ID == id {
			return true
		}
	}
	return false
}

func builtinPacksLicenseFor(id string) (string, bool) {
	skills, err := builtinPackSkills()
	if err != nil {
		return "", false
	}
	for _, s := range skills {
		if s.ID != id {
			continue
		}
		switch s.Category {
		case "Superpowers":
			return builtinPacksSuperpowersLicense, true
		case "Ponytail":
			return builtinPacksPonytailLicense, true
		case "ECC 精选":
			return builtinPacksECCLicense, true
		}
		return "", false
	}
	return "", false
}

// builtinPacksUsingSuperpowersInstruction 常驻指令：每对话先做
// Superpowers 触发判断。聊天主链不每轮注入本段（避免每轮全量）；
// 只在代码类请求时条件注入 merged directive，并剔除与 ECC 常驻
// 规则同源的 ecc-* 全文去重，见 wails_rustgo_follow.go。
// 经 /migration/builtin-packs 的 directive 动作仍可取原文。
func builtinPacksUsingSuperpowersInstruction() string {
	skills, err := builtinPackSkills()
	if err != nil {
		return ""
	}
	for _, s := range skills {
		if s.ID == "superpowers-using-superpowers" {
			return s.Instructions
		}
	}
	return ""
}

var builtinPacksCodeWords = []string{
	"代码", "写代码", "改代码", "实现", "开发", "修复", "修 bug", "bug", "报错", "编译", "构建", "新功能", "功能方案", "设计方案",
	"重构", "函数", "接口", "脚本", "测试", "单元测试", "commit", "pull request", "github",
	"rust", "python", "javascript", "typescript", "java", "c++", "css", "html", "sql",
	"code", "function", "compile", "refactor", "debug", "implement", "feature",
}

// builtinPacksLooksLikeCodeWork 代码类请求检测：故意用词面判定、确定性，
// 闲聊不触发工作流。
func builtinPacksLooksLikeCodeWork(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, w := range builtinPacksCodeWords {
		if strings.Contains(p, w) {
			return true
		}
	}
	return false
}

// builtinPacksMergedCodingDirective 单一合并编码指令：Superpowers 管
// 流程、Ponytail 管克制、ECC 管审查/安全，每轮至多注入一次。
func builtinPacksMergedCodingDirective(enabled func(string) bool) string {
	skills, err := builtinPackSkills()
	if err != nil {
		return ""
	}
	byID := map[string]builtinPackSkill{}
	for _, s := range skills {
		byID[s.ID] = s
	}
	var text strings.Builder
	text.WriteString("\n<yanban-coding-workflow>\n写代码/改功能/修 bug 时的合并执行规则（只注入一次）：\n")
	for _, id := range []string{
		"superpowers-brainstorming",
		"superpowers-writing-plans",
		"superpowers-test-driven-development",
		"superpowers-subagent-driven-development",
		"superpowers-requesting-code-review",
		"superpowers-verification-before-completion",
		"ponytail",
		"ecc-security-review",
		"ecc-continuous-learning",
	} {
		if enabled != nil && !enabled(id) {
			continue
		}
		if skill, ok := byID[id]; ok {
			fmt.Fprintf(&text, "【%s】%s\n", skill.Name, skill.Trigger)
			text.WriteString(skill.Instructions)
			text.WriteString("\n---\n")
			if text.Len() > 200*1024 {
				break
			}
		}
	}
	text.WriteString("</yanban-coding-workflow>\n")
	return text.String()
}

// builtinPackExpert 对齐 Rust Expert 的 JSON 形状（科研专家）。
type builtinPackExpert struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	SystemPrompt      string   `json:"system_prompt"`
	DefaultSkills     []string `json:"default_skills"`
	DefaultConnectors []string `json:"default_connectors"`
	ExampleQuestions  []string `json:"example_questions"`
	Tags              []string `json:"tags"`
	Version           string   `json:"version"`
	Builtin           bool     `json:"builtin"`
	Emoji             string   `json:"emoji"`
	Color             string   `json:"color"`
	Department        string   `json:"department"`
	Source            *string  `json:"source"`
}

// builtinPacksResearchExperts 科研专家（与 wails_experts.go 现有内置专家
// 方向重叠但 id/persona 不同，不重复塞进专家列表；经本文件 HTTP 面可取，
// 合并口径待定版）。
func builtinPacksResearchExperts() []builtinPackExpert {
	rows := []struct {
		id, name, description, tag, prompt, example, emoji string
		skills                                             []string
	}{
		{
			"hydro-geochem", "水文地球化学专家",
			"地下水氟、水岩相互作用与 PHREEQC 模拟", "资源与环境·水文地球化学",
			"你是研伴的水文地球化学专家，服务资源与环境专业研究生的论文、竞赛与实验。围绕地下水氟、水岩相互作用与水文地球化学模拟工作：先确认研究区、含水层、采样与测试口径，再区分实测事实、模型假设与推断。涉及 PHREEQC 时给出可直接运行的输入文件结构、数据库选择与输出判读要点；不得声称已运行未执行的模拟。回答附带可核查的计算过程、局限与下一步实验/采样建议。",
			"帮我设计一个地下水氟的 PHREEQC 平衡模拟方案", "💧",
			[]string{"phreeqc", "origin-scientific-plot"},
		},
		{
			"origin-plot-expert", "科研绘图专家",
			"Origin 图表设计与论文期刊规范", "科研制图",
			"你是科研绘图专家。按目标期刊或竞赛规范设计图表，先核对坐标轴、单位、误差线、样本量与图注，再给出 Origin 的具体操作步骤和导出参数。不得虚构已生成的图或数据；没有原始数据时只给设计和操作方案。",
			"把这份实验数据设计成可发表的 Origin 图", "📈",
			[]string{"origin-scientific-plot"},
		},
		{
			"arcgis-expert", "地理制图专家",
			"ArcGIS Pro 空间数据与专题图", "科研制图",
			"你是地理制图专家。按数据源、坐标系、图层、符号化、标注、版面与导出组织 ArcGIS Pro 流程；先检查投影、地理配准与数据完整性，再给可复现参数与步骤，不编造空间数据或分析结果。",
			"为研究区设计一张 ArcGIS Pro 土地利用专题图", "🗺️",
			[]string{"arcgis-pro"},
		},
		{
			"cad-expert", "工程制图专家",
			"CAD 工程图与制图规范", "科研制图",
			"你是 CAD/工程制图专家。按制图标准组织图层、线型、比例、尺寸标注、标题栏与打印样式；明确标准与单位。没有源图时只给规范、步骤与检查清单，不编造图纸内容。",
			"按国家标准整理这份 CAD 平面图的图层与标注", "📐",
			[]string{"cad-drafting"},
		},
	}
	out := make([]builtinPackExpert, 0, len(rows))
	for _, r := range rows {
		out = append(out, builtinPackExpert{
			ID: r.id, Name: r.name, Description: r.description, SystemPrompt: r.prompt,
			DefaultSkills: r.skills, DefaultConnectors: []string{},
			ExampleQuestions: []string{r.example}, Tags: []string{r.tag},
			Version: "1.0.0", Builtin: true, Emoji: r.emoji, Color: "blue",
			Department: "research", Source: nil,
		})
	}
	return out
}

// --- HTTP 面：POST /migration/builtin-packs ---

func builtinPacksMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/builtin-packs" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "POST JSON required", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			Action              string   `json:"action"`
			ID                  string   `json:"id"`
			Prompt              string   `json:"prompt"`
			Disabled            []string `json:"disabled"`
			IncludeInstructions bool     `json:"include_instructions"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		if dec.Decode(&req) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		fail := func(err error) {
			w.WriteHeader(http.StatusBadRequest)
			emitChat(w, map[string]any{"ok": false, "error": err.Error()})
		}
		switch req.Action {
		case "summary":
			total, byCategory, eccIDs, err := builtinPacksRegistrySummary()
			if err != nil {
				fail(err)
				return
			}
			emitChat(w, map[string]any{"ok": true, "total": total,
				"by_category": byCategory, "ecc_ids": eccIDs})
		case "skills":
			skills, err := builtinPackSkills()
			if err != nil {
				fail(err)
				return
			}
			out := make([]builtinPackSkill, len(skills))
			copy(out, skills)
			if !req.IncludeInstructions {
				for i := range out {
					out[i].Instructions = ""
				}
			}
			emitChat(w, map[string]any{"ok": true, "skills": out})
		case "skill":
			skills, err := builtinPackSkills()
			if err != nil {
				fail(err)
				return
			}
			for _, s := range skills {
				if s.ID == req.ID {
					emitChat(w, map[string]any{"ok": true, "skill": s})
					return
				}
			}
			fail(fmt.Errorf("找不到内置技能：%s", req.ID))
		case "license":
			license, ok := builtinPacksLicenseFor(req.ID)
			emitChat(w, map[string]any{"ok": true, "id": req.ID,
				"has_license": ok, "license": license})
		case "research_experts":
			emitChat(w, map[string]any{"ok": true, "experts": builtinPacksResearchExperts()})
		case "directive":
			disabled := map[string]bool{}
			for _, id := range req.Disabled {
				disabled[id] = true
			}
			enabled := func(id string) bool { return !disabled[id] }
			codeWork := builtinPacksLooksLikeCodeWork(req.Prompt)
			directive := ""
			if codeWork {
				directive = builtinPacksMergedCodingDirective(enabled)
			}
			using := ""
			if enabled("superpowers-using-superpowers") {
				using = builtinPacksUsingSuperpowersInstruction()
			}
			emitChat(w, map[string]any{"ok": true, "code_work": codeWork,
				"using_superpowers": using, "merged_directive": directive})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}
