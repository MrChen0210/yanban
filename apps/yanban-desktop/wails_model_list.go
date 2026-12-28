package main

import (
	"context"
	"errors"
	"strings"
)

var (
	errModelListPath = errors.New("models route unavailable for this endpoint")
	errModelListAuth = errors.New("model list authentication failed")
	errModelList     = errors.New("model list unavailable")
)

// listModels 兼容旧调用：内部走结构化 fetchModelListDetailed，映射回旧哨兵错误。
// 新入口（预设/自定义模型拉取）应直接调用 fetchModelListDetailed 以获得结构化错误码/上游脱敏信息/下一步。
func (m *compatibleModel) listModels(ctx context.Context) ([]string, error) {
	if m.usesCPChat() {
		// 非 OpenAI 协议目录形状/鉴权不同（Anthropic x-api-key、Gemini ?key=），
		// 按所选协议真拉目录，不拿 OpenAI 形状硬套。
		protocol, e := m.cpProtocolOrDefault()
		if e != nil {
			return nil, errModelListPath
		}
		client := &cpClient{}
		if m.client != nil {
			clone := *m.client
			clone.Timeout = 0
			client.http = &clone
		}
		models, e := client.cpFetchModels(ctx, m.cpBaseURL(), protocol, m.key)
		if e != nil {
			if strings.Contains(e.Error(), "401") || strings.Contains(e.Error(), "403") {
				return nil, errModelListAuth
			}
			return nil, errModelList
		}
		ids := make([]string, 0, len(models))
		for _, model := range models {
			ids = append(ids, model.ID)
		}
		return ids, nil
	}
	ids, fe := fetchModelListDetailed(ctx, m.client, m.endpoint, m.key, m.effortProfile)
	if fe == nil {
		return ids, nil
	}
	switch fe.Code {
	case "invalid_api_key":
		return nil, errModelListAuth
	case "models_not_supported", "invalid_base_url":
		return nil, errModelListPath
	default:
		return nil, errModelList
	}
}
