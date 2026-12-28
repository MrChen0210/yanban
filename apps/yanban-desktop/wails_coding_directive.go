package main

// 自动注入版 coding directive：蒸馏核心 + 按意图选段，硬上限 8000 rune。
// 全文仍在 builtin_packs/skills.json，显式选技能 / HTTP directive 可取全文；
// 每轮自动注入不再塞 65,837 字符全文。段标头保留【Name】形，
// 停用政策与已选去重按技能 id 生效。

import "strings"

const codingDirectiveBudgetRunes = 8000

var codingDirectiveDistilled = map[string]string{
	"ponytail": "最小范围改动；先复用现有实现与标准库，不为小功能加依赖、不顺手重构无关代码；删冗余优先于加抽象。用户当次明确指令优先于本规则，明确的小任务直接做，不设设计门。",
	"superpowers-verification-before-completion": "宣称完成/通过必须有本轮新鲜验证证据：跑了什么、结果如何；没跑不许说通过。没有工具或文件时如实说明，不假装派活、commit 或跑测试。",
	"superpowers-test-driven-development":        "有行为变更先写能失败的测试，看它红，再写最小实现转绿，最后重构；bug 先复现再修，修完跑回归。测试测行为不测实现细节。",
	"superpowers-systematic-debugging":           "先复现、读完整报错、定位根因再改；不猜修、不叠补丁。改一处验一处，假设被证伪就换假设并说明。",
	"superpowers-brainstorming":                  "非平凡且需求不清时，先给方案与取舍、等批准再动手；需求已明确或 trivial 时跳过设计门直接执行。",
	"superpowers-writing-plans":                  "多步任务先拆成可独立验证的小步，写清每步文件、动作与验收；计划与实际偏离时先更新计划再继续。",
	"superpowers-requesting-code-review":         "review 按严重程度列问题（阻断/重要/建议），每条给位置与修法；阻断项先修，修完复验再交付。",
	"superpowers-subagent-driven-development":    "仅大任务/可并行时拆子任务：每份写清范围、输入、验收，互不重叠文件；汇总后统一验收，不直接拼凑子结果交付。",
}

// builtinPacksCodingDirectiveForPrompt 组装自动注入版 directive。
func builtinPacksCodingDirectiveForPrompt(prompt string, enabled func(string) bool) string {
	skills, err := builtinPackSkills()
	if err != nil {
		return ""
	}
	byID := map[string]builtinPackSkill{}
	for _, s := range skills {
		byID[s.ID] = s
	}
	p := strings.ToLower(prompt)
	intent := []string{}
	add := func(id string) {
		for _, x := range intent {
			if x == id {
				return
			}
		}
		if len(intent) < 2 {
			intent = append(intent, id)
		}
	}
	containsAny := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(p, w) {
				return true
			}
		}
		return false
	}
	switch {
	case containsAny("bug", "报错", "失败", "debug", "修复", "不工作", "崩溃"):
		add("superpowers-systematic-debugging")
		add("superpowers-test-driven-development")
	case containsAny("review", "审查", "pull request", "pr "):
		add("superpowers-requesting-code-review")
	case containsAny("并行", "多 agent", "多agent", "子智能体", "大项目"):
		add("superpowers-subagent-driven-development")
		add("superpowers-writing-plans")
	case containsAny("新功能", "设计", "需求", "方案", "feature"):
		add("superpowers-brainstorming")
		add("superpowers-writing-plans")
	case containsAny("测试", "验证", "验收"):
		add("superpowers-test-driven-development")
	default:
		add("superpowers-test-driven-development")
	}
	ids := append([]string{"ponytail", "superpowers-verification-before-completion"}, intent...)
	var text strings.Builder
	text.WriteString("\n<yanban-coding-workflow>\n写代码/改功能/修 bug 时的合并执行规则（蒸馏版，全文可显式选技能取用）：\n")
	omitted := 0
	for _, id := range ids {
		if enabled != nil && !enabled(id) {
			continue
		}
		skill, ok := byID[id]
		body, distilled := codingDirectiveDistilled[id]
		if !ok || !distilled {
			continue
		}
		section := "【" + skill.Name + "】" + body + "\n"
		if len([]rune(text.String()))+len([]rune(section)) > codingDirectiveBudgetRunes {
			omitted++
			continue
		}
		text.WriteString(section)
	}
	if omitted > 0 {
		text.WriteString("（已省略部分段，可显式选技能取全文）\n")
	}
	text.WriteString("</yanban-coding-workflow>\n")
	return text.String()
}
