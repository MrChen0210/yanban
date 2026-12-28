package main

// 对话自动入库开关：落盘在 knowledge.json 同目录的
// knowledge-auto-ingest.json。开启后前端在每轮对话完成时把整段对话
// 以固定文件名 import 进知识库（同名文档后端自动更新去重，不堆副本）；
// 关闭后不再入库，已入库的文档保留，可在知识库页手动删除。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

func (s *knowledgeStore) autoIngestPath() string {
	return filepath.Join(filepath.Dir(s.path), "knowledge-auto-ingest.json")
}

func (s *knowledgeStore) autoIngestEnabled() bool {
	raw, err := os.ReadFile(s.autoIngestPath())
	if err != nil {
		return false
	}
	var cfg struct {
		Enabled bool `json:"enabled"`
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return false
	}
	return cfg.Enabled
}

func (s *knowledgeStore) setAutoIngest(enabled bool) error {
	raw, err := json.Marshal(map[string]bool{"enabled": enabled})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	if err := durableAtomicWrite(s.autoIngestPath(), raw, 0600); err != nil {
		return errors.New("自动入库开关保存失败，未生效")
	}
	return nil
}
