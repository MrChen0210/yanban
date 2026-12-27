package main

import (
	"context"
	"errors"
)

var (
	errModelListPath = errors.New("models route unavailable for this endpoint")
	errModelListAuth = errors.New("model list authentication failed")
	errModelList     = errors.New("model list unavailable")
)

// listModels 兼容旧调用：内部走结构化 fetchModelListDetailed，映射回旧哨兵错误。
// 新入口（预设/自定义模型拉取）应直接调用 fetchModelListDetailed 以获得结构化错误码/上游脱敏信息/下一步。
func (m *compatibleModel) listModels(ctx context.Context) ([]string, error) {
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