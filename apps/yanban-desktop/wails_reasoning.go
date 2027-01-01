package main

import (
	"errors"
	"strings"
)

// BATCH16: 模型思考等级（reasoning effort）真实档位与真实传参。
// - efforts 来源严格区分：upstream（Magpie /models 真实元数据）、vendor_known（厂商官方文档明确枚举）、
//   cli_help（CLI --help 明确列出）、default_fallback（无真实档位数据，前端默认五档，不冒充模型真档位）。
// - 用户选择必须经各厂商协议映射后真实写入上游请求；不支持的模型明确忽略并在响应/用量账本标注。
// - 默认五档：low / medium / high / xhigh / max，默认档 medium。

type modelEffort struct {
	ID          string `json:"id"`
	Value       string `json:"value"`
	Label       string `json:"label"`
	Zh          string `json:"zh"`
	Description string `json:"description,omitempty"`
	Default     bool   `json:"default"`
}

type effortProfile struct {
	Key           string // custom | magpie | deepseek | kimi_k3 | kimi_thinking | zhipu | dashscope | volcengine | minimax | claude_cli | codex_cli | none_cli
	Efforts       []modelEffort
	Source        string // upstream | vendor_known | cli_help | default_fallback
	DefaultEffort string
	Parameter     string
	Note          string
	Supported     bool
}

// streamEffortInfo 随聊天响应（非流式 conversation.effort / 流式 start+end 事件）与用量/账本下发。
type streamEffortInfo struct {
	Requested  string `json:"requested,omitempty"`
	Applied    string `json:"applied,omitempty"`
	Supported  bool   `json:"supported"`
	Source     string `json:"source,omitempty"`
	Note       string `json:"note,omitempty"`
	Ignored    bool   `json:"ignored,omitempty"`
	MappedFrom string `json:"mapped_from,omitempty"`
}

var effortZhLabels = map[string]string{
	"none": "无", "minimal": "极低", "low": "低", "medium": "中等", "high": "高", "xhigh": "极高", "max": "最大",
}

func normalizeEffortRequest(v string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	switch s {
	case "", "auto", "default":
		return "", true
	case "none", "minimal", "low", "medium", "high", "max":
		return s, true
	case "xhigh", "extra_high", "extra-high", "x-high":
		return "xhigh", true
	case "ultra":
		return "max", true
	}
	return "", false
}

func effortRank(id string) int {
	switch id {
	case "none":
		return 0
	case "minimal":
		return 1
	case "low":
		return 2
	case "medium":
		return 3
	case "high":
		return 4
	case "xhigh":
		return 5
	case "max":
		return 6
	}
	return -1
}

func makeModelEfforts(ids []string, defaultID string, descs map[string]string) []modelEffort {
	out := []modelEffort{}
	seen := map[string]bool{}
	for _, raw := range ids {
		id, ok := normalizeEffortRequest(raw)
		if !ok || id == "" || id == "auto" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, modelEffort{
			ID: id, Value: id, Label: effortZhLabels[id], Zh: effortZhLabels[id],
			Description: func() string {
				if descs != nil {
					return descs[id]
				}
				return ""
			}(),
		})
	}
	if len(out) == 0 {
		ids = []string{"low", "medium", "high", "xhigh", "max"}
		defaultID = "medium"
		return makeModelEfforts(ids, defaultID, nil)
	}
	if _, ok := normalizeEffortRequest(defaultID); !ok || defaultID == "" {
		defaultID = out[len(out)/2].ID
	}
	found := false
	for i := range out {
		if out[i].ID == defaultID {
			out[i].Default = true
			found = true
		}
	}
	if !found {
		out[len(out)/2].Default = true
	}
	return out
}

func defaultFiveEfforts(defaultID string) []modelEffort {
	if defaultID == "" {
		defaultID = "medium"
	}
	return makeModelEfforts([]string{"low", "medium", "high", "xhigh", "max"}, defaultID, nil)
}

func defaultEffortFromIDs(ids []string) string {
	has := map[string]bool{}
	for _, id := range ids {
		has[id] = true
	}
	for _, pref := range []string{"medium", "high", "low", "xhigh", "max", "minimal", "none"} {
		if has[pref] {
			return pref
		}
	}
	return ""
}

func defaultFallbackProfile(key string, supported bool, parameter, note, defaultID string) effortProfile {
	if defaultID == "" {
		defaultID = "medium"
	}
	if note == "" {
		note = "模型目录未提供思考档位元数据，前端按默认五档显示，不代表模型真实档位"
	}
	return effortProfile{
		Key: key, Efforts: defaultFiveEfforts(defaultID), Source: "default_fallback",
		DefaultEffort: defaultID, Parameter: parameter, Note: note, Supported: supported,
	}
}

func customEffortProfile() effortProfile {
	return defaultFallbackProfile("custom", true, "reasoning_effort",
		"未提供商真实档位数据，使用默认五档；请求按 OpenAI 兼容 reasoning_effort 传递（xhigh/max 映射为 high）", "medium")
}

// vendorEffortProfile 按厂商官方协议给出真实档位/参数映射（无逐模型数据时明确标 default_fallback）。
func vendorEffortProfile(vendorID, modelID string) effortProfile {
	vendor := strings.ToLower(strings.TrimSpace(vendorID))
	model := strings.ToLower(strings.TrimSpace(modelID))
	switch vendor {
	case "deepseek":
		return effortProfile{
			Key: "deepseek", Efforts: makeModelEfforts([]string{"none", "low", "high", "max"}, "high", nil),
			Source: "vendor_known", DefaultEffort: "high", Parameter: "reasoning_effort+thinking.type", Supported: true,
			Note: "按 DeepSeek 官方 OpenAI 兼容文档：reasoning_effort 取值 none/low/high/max（minimal→low，medium/xhigh→high），并附带 thinking.type=enabled/disabled",
		}
	case "kimi":
		if strings.Contains(model, "k3") {
			return effortProfile{
				Key: "kimi_k3", Efforts: makeModelEfforts([]string{"low", "high", "max"}, "max", nil),
				Source: "vendor_known", DefaultEffort: "max", Parameter: "reasoning_effort", Supported: true,
				Note: "按 Kimi K3 官方文档：顶层 reasoning_effort 取值 low/high/max，默认 max（medium/high→high，xhigh/max→max）",
			}
		}
		if strings.Contains(model, "k2") {
			return defaultFallbackProfile("kimi_thinking", true, "thinking.type",
				"Kimi K2 系模型仅支持思考开关 thinking.type=enabled/disabled；默认五档映射为开关，不冒充多档强度", "medium")
		}
		return defaultFallbackProfile("kimi_k3", true, "reasoning_effort",
			"未识别 Kimi 模型代际，使用默认五档；按 Kimi 顶层 reasoning_effort 传递", "medium")
	case "zhipu":
		return defaultFallbackProfile("zhipu", true, "reasoning_effort+thinking.type",
			"智谱 GLM 模型目录未提供逐模型思考档位元数据，使用默认五档；请求按 GLM 协议传 reasoning_effort + thinking.type", "medium")
	case "dashscope":
		return effortProfile{
			Key: "dashscope", Efforts: makeModelEfforts([]string{"low", "medium", "high", "xhigh", "max"}, "high", nil),
			Source: "vendor_known", DefaultEffort: "high", Parameter: "enable_thinking+reasoning_effort", Supported: true,
			Note: "按阿里云百炼 OpenAI 兼容文档：enable_thinking 开关 + reasoning_effort（low/medium/high/xhigh/max）；具体模型映射以厂商为准",
		}
	case "volcengine":
		return effortProfile{
			Key: "volcengine", Efforts: makeModelEfforts([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, "medium", nil),
			Source: "vendor_known", DefaultEffort: "medium", Parameter: "reasoning_effort", Supported: true,
			Note: "按火山方舟 Chat Completions 文档：reasoning_effort 支持 none/minimal/low/medium/high/xhigh/max",
		}
	case "minimax":
		return defaultFallbackProfile("minimax", true, "reasoning_effort",
			"MiniMax 模型目录未提供逐模型思考档位元数据，使用默认五档；按 reasoning_effort 传递（none 不被思考模型支持，会被忽略并标注）", "medium")
	}
	return customEffortProfile()
}

func magpieEffortProfile(m magpieModel) effortProfile {
	ids := append([]string{}, m.ReasoningLevels...)
	canonical := []string{}
	seen := map[string]bool{}
	for _, raw := range ids {
		id, ok := normalizeEffortRequest(raw)
		if !ok || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		canonical = append(canonical, id)
	}
	if len(canonical) > 0 {
		defaultID := m.DefaultReasoningLevel
		if n, ok := normalizeEffortRequest(defaultID); !ok || n == "" || n == "auto" {
			defaultID = defaultEffortFromIDs(canonical)
		}
		return effortProfile{
			Key: "magpie", Efforts: makeModelEfforts(canonical, defaultID, m.ReasoningDescriptions),
			Source: "upstream", DefaultEffort: defaultID, Parameter: "reasoning_effort", Supported: true,
			Note: "来自 Magpie /models 上游 reasoning_levels / supported_reasoning_levels 真实元数据",
		}
	}
	if m.Reasoning {
		return defaultFallbackProfile("magpie", true, "reasoning_effort",
			"Magpie 上游声明 reasoning=true 但未返回 reasoning_levels；前端使用默认五档，请求按 OpenAI 兼容 reasoning_effort 传递，实际生效以模型为准", "medium")
	}
	return defaultFallbackProfile("magpie", false, "reasoning_effort",
		"Magpie 上游声明该模型不支持思考（reasoning=false）；选择档位将被忽略并在响应/用量中如实标注", "medium")
}

// antigravityModelEffortProfile：Antigravity CLI 没有 --effort 参数，思考档位编码在
// 模型名后缀里（-low/-medium/-high/-xhigh）。目录合并后每个基础模型可用的档位就是
// 它真实存在的变体后缀，选定档位后由 cliChatModel 拼回对应的变体模型 ID。
func antigravityModelEffortProfile(efforts []modelEffort, defaultID string) effortProfile {
	ids := make([]string, 0, len(efforts))
	for _, e := range efforts {
		ids = append(ids, e.ID)
	}
	if defaultID == "" {
		defaultID = defaultEffortFromIDs(ids)
	}
	if defaultID == "" {
		defaultID = "medium"
	}
	return effortProfile{
		Key: "antigravity_model", Efforts: append([]modelEffort{}, efforts...),
		Source: "cli_models", DefaultEffort: defaultID, Parameter: "model", Supported: len(efforts) > 0,
		Note: "Antigravity CLI 按模型名后缀区分思考档位（low/medium/high/xhigh）；选择档位会切换到对应的模型变体，不传额外参数",
	}
}

// antigravityCliEffortProfile 解析 Antigravity 模型的档位配置：优先取最近一次
// 探测到的该基础模型真实可用后缀；没有目录快照时，仅对旧版带后缀的变体 ID 回落到标准四档。
func antigravityCliEffortProfile(mgr *cliManager, model string) (effortProfile, bool) {
	if mm, ok := mgr.antigravityModel(model); ok {
		if len(mm.Efforts) == 0 {
			return effortProfile{}, false // Orchestrator 等无档位后缀的模型
		}
		return antigravityModelEffortProfile(mm.Efforts, mm.DefaultEffort), true
	}
	if _, lv, ok := splitAgyEffortSuffix(strings.TrimSpace(model)); ok && lv != "" {
		prof := antigravityModelEffortProfile(makeModelEfforts([]string{"low", "medium", "high", "xhigh"}, "medium", nil), "medium")
		return prof, true
	}
	return effortProfile{}, false
}

// effortProfile 返回该 CLI 模型的真实思考档位配置：Antigravity 走模型名后缀，
// 其余 CLI 沿用 cliEffortProfile（Claude/Codex 用 --effort）。
func (c *cliChatModel) effortProfile() effortProfile {
	if strings.EqualFold(strings.TrimSpace(c.id), "antigravity") {
		if prof, ok := antigravityCliEffortProfile(c.mgr, c.model); ok {
			return prof
		}
	}
	return cliEffortProfile(c.id, c.model)
}

// antigravityRequestModel 把「合并后的基础模型 + 思考档位」还原成 agy 认识的具体
// 变体模型 ID（如 gemini-4-neon + high → gemini-4-neon-high）。未指定档位时：
// 旧版带后缀 ID 保持原后缀，基础模型用该模型默认档；无档位变体的模型原样返回。
func (c *cliChatModel) antigravityRequestModel(model string) string {
	model = strings.TrimSpace(model)
	base, existing, hasSuffix := splitAgyEffortSuffix(model)
	effort := ""
	if c.effortSet || strings.TrimSpace(c.effort) != "" {
		effort, _ = normalizeEffortRequest(c.effort)
	}
	allowed := []string{}
	defaultID := ""
	if mm, ok := c.mgr.antigravityModel(base); ok {
		for _, e := range mm.Efforts {
			allowed = append(allowed, e.ID)
		}
		defaultID = mm.DefaultEffort
	}
	if len(allowed) == 0 {
		if !hasSuffix {
			return model // 无档位后缀的模型（如 Orchestrator）原样使用
		}
		allowed = []string{"low", "medium", "high", "xhigh"}
		defaultID = "medium"
	}
	if effort == "" {
		if hasSuffix {
			effort = existing
		} else {
			effort = defaultID
		}
	}
	if effort == "" {
		effort = "medium"
	}
	effort = mapEffortToAllowed(effort, allowed)
	return base + "-" + effort
}

func cliEffortProfile(cliID, modelID string) effortProfile {
	switch strings.ToLower(strings.TrimSpace(cliID)) {
	case "claude":
		return effortProfile{
			Key: "claude_cli", Efforts: makeModelEfforts([]string{"low", "medium", "high", "xhigh", "max"}, "high", nil),
			Source: "cli_help", DefaultEffort: "high", Parameter: "--effort", Supported: true,
			Note: "来自本机 Claude Code --help：--effort 支持 low/medium/high/xhigh/max",
		}
	case "codex":
		return defaultFallbackProfile("codex_cli", true, "--effort",
			"本机 codex exec 提供 --effort，但帮助未声明完整枚举；默认五档展示，low/medium/high 原样传递，xhigh/max 映射为 high，实际支持以 CLI 为准", "medium")
	default:
		return defaultFallbackProfile("none_cli", false, "",
			"该 CLI 未检测到可选思考档位（Antigravity 仅在模型带档位后缀时支持按档位切换），选择档位将被忽略并在响应/用量中如实标注", "medium")
	}
}

// protocolEffortProfile 是非 OpenAI 协议的思考档位：优先模型家族真实档位
// （cpThinkingLevelsFor，与目录拉取同一口径），未知家族按协议本身能接受的
// 取值给档，不套 OpenAI custom 的 xhigh/max→high 映射（Anthropic thinking
// budget 与 Responses reasoning.effort 都真区分 xhigh/max）。
func protocolEffortProfile(protocol cpProtocol, modelID string) effortProfile {
	levels, def := cpThinkingLevelsFor(modelID, nil)
	source := "vendor_known"
	var parameter, note string
	switch protocol {
	case cpAnthropic:
		parameter = "thinking.budget_tokens"
		note = "按 Anthropic 兼容协议传 thinking.budget_tokens（none=不启用 thinking）"
		if len(levels) == 0 {
			levels, def = []string{"low", "medium", "high", "xhigh", "max"}, "high"
		}
	case cpGemini:
		parameter = "generationConfig.thinkingLevel"
		note = "按 Gemini 兼容协议传 generationConfig.thinkingLevel（minimal/low/medium/high；none=不传）"
		// Gemini thinkingLevel 只认 minimal/low/medium/high，家族档位里的
		// xhigh/max 在此收敛，请求时不再被上游拒。
		filtered := []string{}
		for _, l := range levels {
			if l == "minimal" || l == "low" || l == "medium" || l == "high" {
				filtered = append(filtered, l)
			}
		}
		levels = filtered
		if len(levels) == 0 {
			levels, def = []string{"minimal", "low", "medium", "high"}, "medium"
		}
	case cpOpenAIResponses:
		parameter = "reasoning.effort"
		note = "按 OpenAI Responses 协议传 reasoning.effort（none/minimal/low/medium/high/xhigh）"
		if len(levels) == 0 {
			levels, def = []string{"minimal", "low", "medium", "high", "xhigh"}, "medium"
		}
	case cpSystemOne:
		parameter = "reasoning_effort"
		note = "按 System One 协议传 reasoning_effort"
		if len(levels) == 0 {
			levels, def = []string{"low", "medium", "high", "xhigh", "max"}, "medium"
		}
	default:
		return customEffortProfile()
	}
	if def == "" || effortRank(def) < 0 {
		def = defaultEffortFromIDs(levels)
	}
	found := false
	for _, l := range levels {
		if l == def {
			found = true
		}
	}
	if !found {
		def = levels[len(levels)/2]
		source = "default_fallback"
	}
	return effortProfile{
		Key: "protocol:" + protocol.key(), Efforts: makeModelEfforts(levels, def, nil),
		Source: source, DefaultEffort: def, Parameter: parameter, Note: note, Supported: true,
	}
}

func effortProfileForCompatibleModel(m *compatibleModel) effortProfile {
	if m == nil {
		return customEffortProfile()
	}
	if protocol, e := m.cpProtocolOrDefault(); e == nil && protocol != cpOpenAIChat {
		return protocolEffortProfile(protocol, m.name)
	}
	if m.effortCaps != nil {
		return *m.effortCaps
	}
	prof := strings.TrimSpace(m.effortProfile)
	switch {
	case strings.HasPrefix(prof, "preset:"):
		return vendorEffortProfile(strings.TrimPrefix(prof, "preset:"), m.name)
	case prof == "magpie":
		return defaultFallbackProfile("magpie", true, "reasoning_effort",
			"Magpie 模型缺少上游档位元数据（如未刷新目录）；默认五档展示，按 reasoning_effort 传递", "medium")
	}
	return customEffortProfile()
}

func mapEffortToAllowed(requested string, allowed []string) string {
	has := map[string]bool{}
	for _, a := range allowed {
		has[a] = true
	}
	if has[requested] {
		return requested
	}
	// 取不高于请求档位的最高可用档；没有则取最低可用档。
	best := ""
	lowest := ""
	for _, a := range allowed {
		if lowest == "" || effortRank(a) < effortRank(lowest) {
			lowest = a
		}
		if effortRank(a) <= effortRank(requested) && (best == "" || effortRank(a) > effortRank(best)) {
			best = a
		}
	}
	if best != "" {
		return best
	}
	return lowest
}

func profileAllowedIDs(profile effortProfile) []string {
	out := make([]string, 0, len(profile.Efforts))
	for _, e := range profile.Efforts {
		out = append(out, e.ID)
	}
	return out
}

// applyEffortProfile 生成上游请求字段（按厂商协议映射），并如实返回 applied/ignored/note/mapped_from。
func applyEffortProfile(profile effortProfile, requested string) (fields map[string]any, applied string, ignored bool, note, mappedFrom string, err error) {
	req, ok := normalizeEffortRequest(requested)
	if !ok {
		return nil, "", false, "", "", errors.New("invalid reasoning effort: only auto/none/minimal/low/medium/high/xhigh/max are supported")
	}
	if req == "" {
		return nil, "", false, profile.Note, "", nil
	}
	if !profile.Supported || profile.Key == "none_cli" {
		return nil, "", true, profile.Note, req, nil
	}
	fields = map[string]any{}
	baseNote := profile.Note
	mapped := req
	if strings.HasPrefix(profile.Key, "protocol:") {
		// 非 OpenAI 协议：档位收敛到该协议/家族真档位，载体字段
		// reasoning_effort 由 cpChat 分发按协议翻译（thinking budget /
		// thinkingLevel / reasoning.effort），none 原样保留给分发清洗。
		if req != "none" {
			allowed := profileAllowedIDs(profile)
			if len(allowed) > 0 {
				mapped = mapEffortToAllowed(req, allowed)
			}
		}
		fields["reasoning_effort"] = mapped
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（" + profile.Parameter + " 真实档位）"
			mappedFrom = req
		} else {
			note = baseNote
		}
		return fields, applied, false, note, mappedFrom, nil
	}
	switch profile.Key {
	case "custom":
		if req == "xhigh" || req == "max" {
			mapped = "high"
		}
		fields["reasoning_effort"] = mapped
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（兼容接口 reasoning_effort 上限）"
		} else {
			note = baseNote
		}
	case "magpie":
		allowed := profileAllowedIDs(profile)
		if profile.Source == "upstream" && len(allowed) > 0 {
			mapped = mapEffortToAllowed(req, allowed)
		}
		fields["reasoning_effort"] = mapped
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（该模型上游仅声明支持 " + strings.Join(allowed, "/") + "）"
		} else {
			note = baseNote
		}
	case "deepseek":
		switch req {
		case "none":
			mapped = "none"
		case "minimal", "low":
			mapped = "low"
		case "medium", "high", "xhigh":
			mapped = "high"
		case "max":
			mapped = "max"
		}
		fields["reasoning_effort"] = mapped
		thinkingType := "enabled"
		if mapped == "none" {
			thinkingType = "disabled"
		}
		fields["thinking"] = map[string]any{"type": thinkingType}
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（DeepSeek 官方兼容映射）"
		} else {
			note = baseNote
		}
	case "kimi_k3":
		if req == "none" {
			return nil, "", true, "Kimi K3 始终开启思考，不支持 none；已忽略并标注", req, nil
		}
		switch req {
		case "minimal", "low":
			mapped = "low"
		case "medium", "high":
			mapped = "high"
		case "xhigh", "max":
			mapped = "max"
		}
		fields["reasoning_effort"] = mapped
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（Kimi K3 官方取值 low/high/max）"
		} else {
			note = baseNote
		}
	case "kimi_thinking":
		thinkingType := "enabled"
		if req == "none" {
			thinkingType = "disabled"
		}
		fields["thinking"] = map[string]any{"type": thinkingType}
		applied = thinkingType
		mappedFrom = req
		note = "Kimi K2 仅支持思考开关：选择的 " + req + " 映射为 thinking.type=" + thinkingType
	case "zhipu":
		switch req {
		case "none":
			mapped = "none"
		case "minimal", "low":
			mapped = "low"
		case "medium", "high":
			mapped = "high"
		case "xhigh", "max":
			mapped = "max"
		}
		thinkingType := "enabled"
		if mapped == "none" {
			thinkingType = "disabled"
		}
		fields["thinking"] = map[string]any{"type": thinkingType}
		if mapped != "none" {
			fields["reasoning_effort"] = mapped
		}
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（GLM 兼容映射）"
		} else {
			note = baseNote
		}
	case "dashscope":
		if req == "none" {
			fields["enable_thinking"] = false
			applied = "none"
			note = "关闭思考（enable_thinking=false）"
		} else {
			allowed := profileAllowedIDs(profile)
			mapped = mapEffortToAllowed(req, allowed)
			fields["enable_thinking"] = true
			fields["reasoning_effort"] = mapped
			applied = mapped
			if mapped != req {
				note = req + " 映射为 " + mapped + "（百炼兼容取值）"
			} else {
				note = baseNote
			}
		}
	case "volcengine":
		fields["reasoning_effort"] = req
		applied = req
		note = baseNote
	case "minimax":
		if req == "none" || req == "minimal" {
			return nil, "", true, "MiniMax 思考模型不支持关闭/极低档，已忽略 " + req + " 并标注", req, nil
		}
		fields["reasoning_effort"] = req
		applied = req
		note = baseNote
	case "claude_cli":
		applied = req
		note = baseNote
	case "antigravity_model":
		// 档位通过模型名后缀生效：把请求档位收敛到该模型真实存在的后缀，
		// 具体变体模型 ID 由 cliChatModel.antigravityRequestModel 拼出。
		allowed := profileAllowedIDs(profile)
		if len(allowed) > 0 {
			mapped = mapEffortToAllowed(req, allowed)
		}
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（Antigravity 该模型可用档位 " + strings.Join(allowed, "/") + "）"
		} else {
			note = baseNote
		}
	case "codex_cli":
		if req == "none" {
			return nil, "", true, "Codex CLI --effort 未声明 none，已忽略并标注", req, nil
		}
		switch req {
		case "minimal", "low":
			mapped = "low"
		case "medium":
			mapped = "medium"
		case "high", "xhigh", "max":
			mapped = "high"
		}
		applied = mapped
		if mapped != req {
			note = req + " 映射为 " + mapped + "（Codex CLI --effort 已确认档位 low/medium/high）"
		} else {
			note = baseNote
		}
	default:
		return nil, "", true, profile.Note, req, nil
	}
	if mappedFrom == "" && applied != req {
		mappedFrom = req
	}
	return fields, applied, false, note, mappedFrom, nil
}

// applyEffortToModel 按模型真实能力解析并克隆出带本次思考参数的模型实例；不改共享模型指针，避免并发污染。
func applyEffortToModel(modelID string, model chatModel, requested string) (chatModel, streamEffortInfo, error) {
	if model == nil {
		return nil, streamEffortInfo{}, errors.New("model unavailable")
	}
	req, ok := normalizeEffortRequest(requested)
	if !ok {
		return model, streamEffortInfo{}, errors.New("invalid reasoning effort: only auto/none/minimal/low/medium/high/xhigh/max are supported")
	}
	// 无显式请求：若是任务/配置预先克隆的 compatibleModel 已带 reasoningEffort，仍如实报告。
	if req == "" {
		if cm, ok := model.(*compatibleModel); ok && strings.TrimSpace(cm.reasoningEffort) != "" {
			prof := effortProfileForCompatibleModel(cm)
			fields, applied, ignored, note, mappedFrom, err := applyEffortProfile(prof, cm.reasoningEffort)
			if err == nil && !ignored && applied != "" {
				// 克隆并确保字段已按厂商协议生成（兼容旧配置存 high 等原值）。
				cp := cm.cloneWithEffort(fields, applied)
				return cp, streamEffortInfo{Requested: cm.reasoningEffort, Applied: applied, Supported: true, Source: prof.Source, Note: note, MappedFrom: mappedFrom}, nil
			}
		}
		info := streamEffortInfo{Supported: true}
		if cm, ok := model.(*compatibleModel); ok {
			prof := effortProfileForCompatibleModel(cm)
			info.Supported, info.Source, info.Note = prof.Supported, prof.Source, prof.Note
		} else if cli, ok := model.(*cliChatModel); ok {
			prof := cli.effortProfile()
			info.Supported, info.Source, info.Note = prof.Supported, prof.Source, prof.Note
		} else {
			info.Supported, info.Source = true, "custom"
		}
		return model, info, nil
	}
	var prof effortProfile
	switch m := model.(type) {
	case *compatibleModel:
		prof = effortProfileForCompatibleModel(m)
	case *cliChatModel:
		prof = m.effortProfile()
	default:
		// 未知/测试替身模型：不支持透传，明确忽略并标注（不假称已生效）。
		prof = effortProfile{Key: "none_cli", Source: "unsupported", Supported: false, Note: "该模型通道不支持按请求传参思考等级，选择 " + req + " 已忽略并如实标注"}
	}
	fields, applied, ignored, note, mappedFrom, err := applyEffortProfile(prof, req)
	if err != nil {
		return model, streamEffortInfo{}, err
	}
	info := streamEffortInfo{
		Requested: req, Applied: applied, Supported: prof.Supported && !ignored, Source: prof.Source,
		Note: note, Ignored: ignored || prof.Key == "none_cli", MappedFrom: mappedFrom,
	}
	if info.Ignored || !prof.Supported {
		return model, info, nil
	}
	switch m := model.(type) {
	case *compatibleModel:
		cp := m.cloneWithEffort(fields, applied)
		return cp, info, nil
	case *cliChatModel:
		cp := *m
		cp.effort = applied
		cp.effortSet = applied != ""
		return &cp, info, nil
	}
	return model, info, nil
}

// cliEffortArgs 返回 CLI 需要追加的思考等级参数（隐藏窗口由现有 hiddenCommand 保证）。
func cliEffortArgs(cliID, applied string) []string {
	applied = strings.TrimSpace(applied)
	if applied == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(cliID)) {
	case "claude", "codex":
		return []string{"--effort", applied}
	}
	return nil
}

// requestEffortFromChat 提取聊天请求中的思考等级字段（reasoning_effort / thinking_level / effort 别名）。
func requestEffortFromChat(q chatRequest) string {
	for _, v := range []string{q.ReasoningEffort, q.ThinkingLevel, q.Effort} {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
