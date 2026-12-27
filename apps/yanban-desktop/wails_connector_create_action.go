package main

import (
	"encoding/json"
	"errors"
	"strings"
)

// BATCH13: connector_create —— 创建自定义连接器（名称/URL/密钥 DPAPI 存本机、不回显明文）。
func (s *ecosystemService) actionConnectorCreate(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Name        string `json:"name"`
		URL         string `json:"url"`
		Description string `json:"description"`
		APIKey      string `json:"api_key"`
		Secret      string `json:"secret"`
		Key         string `json:"key"`
		Token       string `json:"token"`
		AuthHeader  string `json:"auth_header"`
		AuthPrefix  string `json:"auth_prefix"`
		Method      string `json:"method"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.connectors == nil {
		return nil, true, errors.New("connectors unavailable")
	}
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		apiKey = strings.TrimSpace(in.Secret)
	}
	if apiKey == "" {
		apiKey = strings.TrimSpace(in.Key)
	}
	if apiKey == "" {
		apiKey = strings.TrimSpace(in.Token)
	}
	view, rec, err := s.connectors.createCustomConnector(in.Name, in.URL, in.Description, apiKey, in.AuthHeader, in.AuthPrefix, in.Method)
	if err != nil {
		return nil, true, err
	}
	rows, _ := s.connectors.snapshot()
	return map[string]any{
		"ok": true, "created": true, "connector_id": rec.ID,
		"connector": view, "connectors": rows,
		"secret_saved": view.Secrets["api_key"].Set,
		"secret_echoed": false,
		"message":       "自定义连接器已保存；密钥仅以 DPAPI 加密落盘并在列表中以掩码展示，不回显明文",
	}, true, nil
}