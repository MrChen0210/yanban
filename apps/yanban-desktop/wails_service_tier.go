package main

import "strings"

// Codex Fast 加速（服务档位 service_tier）：
// 前端统一只传语义值 "fast"（Standard 不带字段）；各通道按真实能力映射——
//   - Codex CLI：`codex exec --service-tier fast`
//   - Magpie / OpenAI 兼容 HTTP：按模型元数据 service_tiers 里的 Fast 档真实 id
//     （如 codex/* 的 priority）写入请求体 service_tier
// 不支持 Fast 的模型/通道静默忽略，不报错中断。

// serviceTierMeta 是模型元数据 service_tiers 的一项（与 Magpie / Codex 目录同构）。
type serviceTierMeta struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// normalizeServiceTierRequest 归一前端语义值：只有 fast 生效；standard/空/其它一律按标准（不启用）。
func normalizeServiceTierRequest(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "fast") {
		return "fast"
	}
	return ""
}

// serviceFastTierID 从模型 service_tiers 元数据找到 Fast 档的真实档位 id（priority / fast 等）。
// 没有 Fast 档返回空。
func serviceFastTierID(tiers []serviceTierMeta) string {
	for _, t := range tiers {
		id := strings.TrimSpace(t.ID)
		if strings.EqualFold(id, "fast") || strings.EqualFold(id, "priority") || strings.EqualFold(strings.TrimSpace(t.Name), "Fast") {
			if id != "" {
				return id
			}
			return "fast"
		}
	}
	return ""
}

// applyServiceTierToModel 按模型真实能力克隆带服务档位的模型实例；不改共享指针。
// 不支持 Fast 的通道保持原模型（忽略）。
func applyServiceTierToModel(model chatModel, requested string) chatModel {
	if model == nil || normalizeServiceTierRequest(requested) == "" {
		return model
	}
	switch m := model.(type) {
	case *cliChatModel:
		if strings.EqualFold(strings.TrimSpace(m.id), "codex") {
			cp := *m
			cp.serviceTier = "fast"
			return &cp
		}
		return model
	case *compatibleModel:
		tier := serviceFastTierID(m.serviceTiers)
		if tier == "" {
			return model
		}
		return m.cloneWithServiceTier(tier)
	}
	return model
}

// cliServiceTierArgs 返回 CLI 的服务档位参数：仅 Codex 支持 --service-tier fast。
func cliServiceTierArgs(cliID, tier string) []string {
	if !strings.EqualFold(strings.TrimSpace(cliID), "codex") {
		return nil
	}
	if normalizeServiceTierRequest(tier) == "" {
		return nil
	}
	return []string{"--service-tier", "fast"}
}

// normalizeServiceTierMetas 清理并去重模型元数据里的 service_tiers（空项跳过、保持顺序）。
func normalizeServiceTierMetas(in []serviceTierMeta) []serviceTierMeta {
	out := []serviceTierMeta{}
	seen := map[string]bool{}
	for _, t := range in {
		id := strings.TrimSpace(t.ID)
		name := strings.TrimSpace(t.Name)
		if id == "" && name == "" {
			continue
		}
		key := strings.ToLower(id) + "|" + strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, serviceTierMeta{ID: id, Name: name, Description: strings.TrimSpace(t.Description)})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// normalizeStringList 清理字符串列表（去空白、去空项、保序）。
func normalizeStringList(in []string) []string {
	out := []string{}
	for _, s := range in {
		if v := strings.TrimSpace(s); v != "" {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
