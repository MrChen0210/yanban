package main

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 真实 `agy models` 输出形态：同一模型的思考档位拆成多个带后缀的模型名。
const agyModelsSample = `Fetching available models...
gemini-4-neon-high	Gemini Neon (High)
gemini-4-neon-xhigh	Gemini Neon (XHigh)
gemini-4-neon-medium	Gemini Neon (Medium)
gemini-4-neon-low	Gemini Neon (Low)
gemini-4-carbon-medium	Gemini Carbon (Medium)
gemini-4-carbon-high	Gemini Carbon (High)
gemini-4-carbon-low	Gemini Carbon (Low)
gemini-helium-high	Gemini Helium (High)
gemini-helium-xhigh	Gemini Helium (XHigh)
gemini-helium-medium	Gemini Helium (Medium)
gemini-helium-low	Gemini Helium (Low)
gemini-4-hydrogen-high	Gemini Hydrogen (High)
gemini-4-hydrogen-xhigh	Gemini Hydrogen (XHigh)
gemini-4-hydrogen-medium	Gemini Hydrogen (Medium)
gemini-4-hydrogen-low	Gemini Hydrogen (Low)
gemini-pro-orchestrator-neon	Orchestrator (Neon)
gemini-pro-orchestrator	Orchestrator (Carbon)
claude-opus-5-5-low	Claude Opus 5.5 (Low)
claude-opus-5-5-medium	Claude Opus 5.5 (Medium)
claude-opus-5-5-high	Claude Opus 5.5 (High)
claude-sonnet-5-5-low	Claude Sonnet 5.5 (Low)
claude-sonnet-5-5-medium	Claude Sonnet 5.5 (Medium)
claude-sonnet-5-5-high	Claude Sonnet 5.5 (High)
`

func TestParseAgyModelsGroupsEffortVariants(t *testing.T) {
	models := parseAgyModels(agyModelsSample)
	if len(models) != 8 {
		t.Fatalf("expected 8 merged models, got %d: %+v", len(models), models)
	}
	wantOrder := []string{"gemini-4-neon", "gemini-4-carbon", "gemini-helium", "gemini-4-hydrogen", "gemini-pro-orchestrator-neon", "gemini-pro-orchestrator", "claude-opus-5-5", "claude-sonnet-5-5"}
	gotOrder := make([]string, 0, len(models))
	byID := map[string]cliModel{}
	for _, m := range models {
		gotOrder = append(gotOrder, m.ID)
		byID[m.ID] = m
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("merged order=%v want %v", gotOrder, wantOrder)
	}
	neon := byID["gemini-4-neon"]
	if neon.Name != "Gemini Neon" || neon.DefaultEffort != "medium" || len(neon.Efforts) != 4 {
		t.Fatalf("neon merged model wrong: %+v", neon)
	}
	var levels []string
	for _, e := range neon.Efforts {
		levels = append(levels, e.ID)
		if e.Value != e.ID || e.Zh == "" {
			t.Fatalf("neon effort shape wrong: %+v", e)
		}
	}
	if !reflect.DeepEqual(levels, []string{"low", "medium", "high", "xhigh"}) {
		t.Fatalf("neon effort levels=%v want low/medium/high/xhigh", levels)
	}
	defaultCount := 0
	for _, e := range neon.Efforts {
		if e.Default {
			defaultCount++
			if e.ID != "medium" {
				t.Fatalf("neon default should be medium, got %s", e.ID)
			}
		}
	}
	if defaultCount != 1 {
		t.Fatalf("neon default effort count=%d", defaultCount)
	}
	carbon := byID["gemini-4-carbon"]
	var carbonLevels []string
	for _, e := range carbon.Efforts {
		carbonLevels = append(carbonLevels, e.ID)
	}
	if carbon.Name != "Gemini Carbon" || !reflect.DeepEqual(carbonLevels, []string{"low", "medium", "high"}) {
		t.Fatalf("carbon merged model wrong: %+v", carbon)
	}
	opus := byID["claude-opus-5-5"]
	if opus.Name != "Claude Opus 5.5" || len(opus.Efforts) != 3 || opus.DefaultEffort != "medium" {
		t.Fatalf("opus merged model wrong: %+v", opus)
	}
	// 无档位后缀的模型保持单条、不带档位。
	orch := byID["gemini-pro-orchestrator-neon"]
	if orch.Name != "Orchestrator (Neon)" || len(orch.Efforts) != 0 || orch.DefaultEffort != "" {
		t.Fatalf("orchestrator model wrong: %+v", orch)
	}
}

func newAgyTestManager(t *testing.T, models []cliModel) *cliManager {
	t.Helper()
	mgr := newCLIManager(t.TempDir(), func(string) (string, error) { return "", os.ErrNotExist })
	mgr.cache = map[string]supportedCLI{}
	for _, s := range cliSpecs {
		mgr.cache[s.id] = supportedCLI{ID: s.id, Name: s.name, Models: []cliModel{}}
	}
	mgr.cache["antigravity"] = supportedCLI{ID: "antigravity", Name: "Antigravity CLI", Detected: true, Installed: true,
		Login: "logged_in", Usable: true, Models: models}
	mgr.cacheAt = time.Now()
	mgr.agyModels = map[string]cliModel{}
	for _, m := range models {
		mgr.agyModels[m.ID] = m
	}
	return mgr
}

func TestAgyCatalogMergesModelsAndExposesEfforts(t *testing.T) {
	mgr := newAgyTestManager(t, parseAgyModels(agyModelsSample))
	hub := newModelHub(nil, nil, nil, mgr)
	cat := hub.catalog(context.Background(), false)
	found := map[string]catalogModel{}
	agyCount := 0
	for _, m := range cat.Models {
		found[m.ID] = m
		if strings.HasPrefix(m.ID, "cli:antigravity:") {
			agyCount++
			// 目录里不能再出现按档位拆开的变体模型。
			for _, suffix := range []string{"-low", "-medium", "-high", "-xhigh"} {
				if strings.HasSuffix(m.Model, suffix) && m.Source == "cli" && !strings.HasPrefix(m.Model, "claude-opus-5-5") && !strings.HasPrefix(m.Model, "claude-sonnet-5-5") {
					t.Fatalf("variant model leaked into catalog: %+v", m)
				}
			}
		}
	}
	if agyCount != 8 {
		t.Fatalf("catalog antigravity model count=%d want 8: %+v", agyCount, cat.Models)
	}
	neon := found["cli:antigravity:gemini-4-neon"]
	if neon.Model != "gemini-4-neon" || neon.Name != "Gemini Neon" || !neon.EffortSupported || neon.DefaultEffort != "medium" || neon.EffortsSource != "cli_models" || len(neon.Efforts) != 4 {
		t.Fatalf("catalog neon entry wrong: %+v", neon)
	}
	if got := found["cli:antigravity:gemini-4-neon-high"]; got.ID != "" {
		t.Fatalf("old variant id must not be listed: %+v", got)
	}
	orch := found["cli:antigravity:gemini-pro-orchestrator-neon"]
	// 没有档位后缀的模型不支持按档位切换（沿用既有的 default_fallback 未支持标记）。
	if orch.EffortSupported || orch.EffortsSource != "default_fallback" || orch.Name != "Orchestrator (Neon)" {
		t.Fatalf("catalog orchestrator entry wrong: %+v", orch)
	}
	for _, p := range cat.Providers {
		if p.ID == "cli:antigravity" && len(p.Models) != 8 {
			t.Fatalf("provider models list not merged: %v", p.Models)
		}
	}
}

func TestAgyEffortSelectsVariantModel(t *testing.T) {
	mgr := newAgyTestManager(t, parseAgyModels(agyModelsSample))

	// 1) 基础模型 + 档位 → 变体模型 ID；不改原实例。
	base := &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-neon"}
	clone, info, err := applyEffortToModel("cli:antigravity:gemini-4-neon", base, "high")
	if err != nil || info.Ignored || !info.Supported || info.Applied != "high" || info.Source != "cli_models" {
		t.Fatalf("apply effort on merged model wrong: %+v err=%v", info, err)
	}
	c2, ok := clone.(*cliChatModel)
	if !ok || c2.effort != "high" || !c2.effortSet || base.effort != "" {
		t.Fatalf("clone wrong: orig=%+v clone=%+v", base, clone)
	}
	if got := c2.antigravityRequestModel(c2.model); got != "gemini-4-neon-high" {
		t.Fatalf("resolved variant=%q want gemini-4-neon-high", got)
	}
	// 未传档位时使用该模型默认档。
	noEffort := &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-neon"}
	if got := noEffort.antigravityRequestModel("gemini-4-neon"); got != "gemini-4-neon-medium" {
		t.Fatalf("default variant=%q want gemini-4-neon-medium", got)
	}
	// xhigh 在 neon 可用；在 carbon 只到 high，请求 xhigh 映射为 high 并如实标注。
	neonX, infoX, err := applyEffortToModel("cli:antigravity:gemini-4-neon", &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-neon"}, "xhigh")
	if err != nil || infoX.Applied != "xhigh" || infoX.Ignored {
		t.Fatalf("neon xhigh wrong: %+v err=%v", infoX, err)
	}
	if got := neonX.(*cliChatModel).antigravityRequestModel("gemini-4-neon"); got != "gemini-4-neon-xhigh" {
		t.Fatalf("neon xhigh variant=%q", got)
	}
	carbon, infoC, err := applyEffortToModel("cli:antigravity:gemini-4-carbon", &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-carbon"}, "xhigh")
	if err != nil || infoC.Ignored || infoC.Applied != "high" || infoC.MappedFrom != "xhigh" || !strings.Contains(infoC.Note, "映射") {
		t.Fatalf("carbon xhigh should map to high: %+v err=%v", infoC, err)
	}
	if got := carbon.(*cliChatModel).antigravityRequestModel("gemini-4-carbon"); got != "gemini-4-carbon-high" {
		t.Fatalf("carbon mapped variant=%q", got)
	}
	// 2) Orchestrator 这类没有档位后缀的模型：档位不支持，模型名原样。
	orch := &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-pro-orchestrator-neon"}
	_, infoO, err := applyEffortToModel("cli:antigravity:gemini-pro-orchestrator-neon", orch, "high")
	if err != nil || !infoO.Ignored || infoO.Supported {
		t.Fatalf("orchestrator effort must be ignored: %+v err=%v", infoO, err)
	}
	if got := orch.antigravityRequestModel("gemini-pro-orchestrator-neon"); got != "gemini-pro-orchestrator-neon" {
		t.Fatalf("orchestrator model changed: %q", got)
	}
	// 3) 旧版带后缀的变体模型 ID 仍可用：未指定档位保持原后缀，指定档位则替换。
	legacy := &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-neon-xhigh"}
	if got := legacy.antigravityRequestModel("gemini-4-neon-xhigh"); got != "gemini-4-neon-xhigh" {
		t.Fatalf("legacy variant without effort=%q", got)
	}
	legacyEffort := &cliChatModel{mgr: mgr, id: "antigravity", model: "gemini-4-neon-xhigh", effort: "low", effortSet: true}
	if got := legacyEffort.antigravityRequestModel("gemini-4-neon-xhigh"); got != "gemini-4-neon-low" {
		t.Fatalf("legacy variant with effort=%q", got)
	}
	// 无目录快照时：未知基础模型不支持档位（保持忽略），带后缀变体按标准四档可换档。
	unknown := &cliChatModel{id: "antigravity", model: "gemini"}
	_, infoU, err := applyEffortToModel("cli:antigravity:gemini", unknown, "high")
	if err != nil || !infoU.Ignored || infoU.Supported {
		t.Fatalf("unknown antigravity model should ignore effort: %+v err=%v", infoU, err)
	}
}
