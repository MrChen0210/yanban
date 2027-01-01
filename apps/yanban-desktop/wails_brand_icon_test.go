package main

import "testing"

func TestCPBrandIconHunyuanModels(t *testing.T) {
	cases := []struct {
		provider, id, name, want string
	}{
		{"workbuddy", "hy4std", "Hy4", "hunyuan"},
		{"workbuddy", "workbuddy/hy4std", "Hy4", "hunyuan"},
		{"tencent", "hy-4-pro", "HY-4 Pro", "hunyuan"},
		{"hunyuan", "hunyuan-turbo", "Hunyuan Turbo", "hunyuan"},
		{"magpie", "hy", "HY", "hunyuan"},
		// 不能把含 hy 的普通模型名误认成混元
		{"google", "gemini-4-hydrogen", "Gemini Hydrogen", "gemini"},
		{"custom", "hyper-model", "Hyper Model", ""},
		{"openai", "gpt-6.3-astra", "GPT-6.3 Astra", "openai"},
	}
	for _, c := range cases {
		if got := cpBrandIconFor(c.provider, c.id, c.name, nil); got != c.want {
			t.Fatalf("cpBrandIconFor(%q,%q,%q)=%q want %q", c.provider, c.id, c.name, got, c.want)
		}
	}
	// 上游已报告 brand_icon 时优先用它（不覆盖显式图标）。
	rep := "custom-icon"
	if got := cpBrandIconFor("workbuddy", "hy4std", "Hy4", &rep); got != "custom-icon" {
		t.Fatalf("reported brand icon should win, got %q", got)
	}
}
