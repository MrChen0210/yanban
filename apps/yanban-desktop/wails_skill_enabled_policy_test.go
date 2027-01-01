package main

import (
	"strings"
	"testing"
)

func TestSkillCreateEnabledToggleAndEnabledDrivenAutoMatch(t *testing.T) {
	eco, _, _, _, _, _ := newTestEcosystem(t)
	res := mustEcoAction(t, eco, "skill_create", `{"name":"lab-helper","description":"地下水氟含量检测与风险评价流程","content":"STEP1: 核对氟含量单位","scope":"user","enabled":false,"auto_match":false}`)
	row, _ := res["skill"].(map[string]any)
	if row == nil || row["enabled"] != false || row["auto_match"] != false {
		t.Fatalf("skill_create should honor enabled/auto_match: %+v", res)
	}

	// 停用状态：自动匹配与 /name 显式调用都不应注入。
	prep, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请帮我做地下水氟含量检测并评价风险 /lab-helper", "tester")
	if e != nil {
		t.Fatal(e)
	}
	if hasString(prep.Applied["skills"].([]string), "lab-helper") || hasString(prep.Applied["auto_skills"].([]string), "lab-helper") {
		t.Fatalf("disabled skill must not be injected: %+v", prep.Applied)
	}

	// 前端现在的调用：enabled=true 且 auto_match=false → 以 enabled 为主，description 自动匹配应生效。
	on := mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"lab-helper","enabled":true,"auto_match":false}`)
	if on["enabled"] != true {
		t.Fatalf("enable failed: %+v", on)
	}
	prep2, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请帮我做地下水氟含量检测并评价风险", "tester")
	if e != nil || !hasString(prep2.Applied["auto_skills"].([]string), "lab-helper") || !strings.Contains(prep2.SystemContext, "核对氟含量单位") {
		t.Fatalf("enabled skill should auto match even when auto_match=false: %+v err=%v", prep2, e)
	}

	// 再次停用 → 自动匹配同样被拒绝。
	off := mustEcoAction(t, eco, "set_skill_enabled", `{"skill_id":"lab-helper","enabled":false,"auto_match":false}`)
	if off["enabled"] != false {
		t.Fatalf("disable failed: %+v", off)
	}
	prep3, e := eco.prepareExecutionScoped(ecosystemSelection{ExpertID: "general"}, "请帮我做地下水氟含量检测并评价风险", "tester")
	if e != nil || hasString(prep3.Applied["auto_skills"].([]string), "lab-helper") || strings.Contains(prep3.SystemContext, "核对氟含量单位") {
		t.Fatalf("disabled skill should not auto match: %+v err=%v", prep3, e)
	}
}
