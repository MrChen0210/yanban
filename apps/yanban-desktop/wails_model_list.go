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

// listModelMetas 拉取模型目录并保留每个模型的展示全称（上游 name/display_name 规范化后），
// 返回结构错误时映射回既有哨兵错误。
func (m *compatibleModel) listModelMetas(ctx context.Context) ([]providerModelMeta, error) {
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
		metas := make([]providerModelMeta, 0, len(models))
		for _, model := range models {
			metas = append(metas, providerModelMeta{ID: model.ID, Name: prettyProviderModelName(model.ID, model.Name)})
		}
		return metas, nil
	}
	metas, fe := fetchModelCatalogDetailed(ctx, m.client, m.endpoint, m.key, m.effortProfile)
	if fe == nil {
		return metas, nil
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

// listModels 兼容旧调用：返回模型 ID 列表（展示全称走 listModelMetas）。
func (m *compatibleModel) listModels(ctx context.Context) ([]string, error) {
	metas, e := m.listModelMetas(ctx)
	if e != nil {
		return nil, e
	}
	ids := make([]string, 0, len(metas))
	for _, meta := range metas {
		ids = append(ids, meta.ID)
	}
	return ids, nil
}
