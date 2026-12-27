package main

// 本地向量 embedding 配置（BATCH6 第 2 项）：
//   - 持久化文件：与 knowledge.json 同目录的 embedding-config.json（0600）。
//   - action=embedding_config（ecosystem 与 /migration/knowledge 均支持）：
//     读取 {} / {action:"status"}；设置 {endpoint,model,enabled,timeout_seconds}。
//   - 设置时立即做一次真实连通性探测（POST 一条 "ping" 文本计算 embedding），
//     成功则 semantic_mode=local_embedding_hybrid；失败如实返回 probe.ok=false、
//     effective_enabled=false、semantic_mode=local_tfidf_synonym 并附 semantic_error，
//     绝不假装启用。
//   - 配置优先级：测试字段 embeddingURL/embeddingModel > 持久化配置（enabled=false
//     可显式停用，连环境变量/自动探测也不启用）> 环境变量 > 本机自动探测。
//   - 配置文件损坏时隔离为 embedding-config.json.corrupt-<时间戳>，按空配置继续，
//     响应带 recovered=true 与 recovered_file。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	embeddingConfigVersion      = 1
	embeddingConfigMaxBytes     = 1 << 20
	embeddingConfigDefaultProbe = 4 * time.Second
	embeddingConfigMaxProbe     = 15 * time.Second
)

type embeddingConfig struct {
	Version     int    `json:"version"`
	Endpoint    string `json:"endpoint"`
	Model       string `json:"model"`
	Enabled     bool   `json:"enabled"`
	UpdatedAtMS int64  `json:"updated_at_ms,omitempty"`
}

type embeddingConfigRequest struct {
	Action         string  `json:"action,omitempty"`
	Endpoint       *string `json:"endpoint,omitempty"`
	Model          *string `json:"model,omitempty"`
	Enabled        *bool   `json:"enabled,omitempty"`
	TimeoutSeconds int     `json:"timeout_seconds,omitempty"`
}

type embeddingProbeResult struct {
	Attempted bool   `json:"attempted"`
	OK        bool   `json:"ok"`
	Endpoint  string `json:"endpoint,omitempty"`
	Model     string `json:"model,omitempty"`
	Dim       int    `json:"dim,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (s *knowledgeStore) embeddingConfigPath() string {
	dir := "."
	if strings.TrimSpace(s.path) != "" {
		dir = filepath.Dir(s.path)
	}
	return filepath.Join(dir, "embedding-config.json")
}

func (s *knowledgeStore) resetEmbeddingProbeLocked() {
	s.embedProbeDone = false
	s.embedReady = false
	s.embedEndpoint = ""
	s.embedDim = 0
	s.embedErr = ""
	s.embedRetryAfter = time.Time{}
	s.embedClient = nil
}

func (s *knowledgeStore) readEmbeddingConfigLocked() (cfg embeddingConfig, exists bool, err error) {
	path := s.embeddingConfigPath()
	exists, recovered, backup, re := durableReadJSON(path, embeddingConfigMaxBytes, &cfg, s.clock)
	if re != nil {
		return embeddingConfig{}, false, fmt.Errorf("读取 embedding 配置失败：%v", re)
	}
	if recovered {
		s.embeddingConfigRecovered = true
		s.embeddingConfigBackup = backup
		return embeddingConfig{Version: embeddingConfigVersion}, false, nil
	}
	if !exists {
		return embeddingConfig{Version: embeddingConfigVersion}, false, nil
	}
	if cfg.Version != 0 && cfg.Version != embeddingConfigVersion {
		// 未知版本视为损坏：隔离备份，按空配置继续并标注 recovered。
		mu := durablePathLock(path)
		mu.Lock()
		bp, ie := durableIsolateCorruptLocked(path, s.clock)
		mu.Unlock()
		if ie != nil {
			return embeddingConfig{}, false, fmt.Errorf("embedding 配置版本未知且隔离失败：%v", ie)
		}
		s.embeddingConfigRecovered = true
		s.embeddingConfigBackup = bp
		return embeddingConfig{Version: embeddingConfigVersion}, false, nil
	}
	cfg.Version = embeddingConfigVersion
	cfg.Endpoint = strings.TrimSpace(cfg.Endpoint)
	cfg.Model = strings.TrimSpace(cfg.Model)
	return cfg, true, nil
}

func validateEmbeddingEndpoint(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if len(raw) > 2048 || strings.IndexFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return errors.New("endpoint 过长（上限 2048 字节）或包含控制字符")
	}
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("endpoint 必须是合法的 http/https URL，例如 http://127.0.0.1:8080/v1/embeddings")
	}
	if u.User != nil {
		return errors.New("endpoint 不允许包含用户名或密码")
	}
	return nil
}

func (s *knowledgeStore) effectiveEmbeddingModelLocked(cfg embeddingConfig, exists bool) string {
	if v := strings.TrimSpace(s.embeddingModel); v != "" {
		return v
	}
	if exists && strings.TrimSpace(cfg.Model) != "" {
		return strings.TrimSpace(cfg.Model)
	}
	if v := strings.TrimSpace(osGetenvEmbeddingModel()); v != "" {
		return v
	}
	return knowledgeVectorDefaultModel
}

func osGetenvEmbeddingModel() string {
	return os.Getenv("YANBAN_EMBEDDING_MODEL")
}

func embeddingProbeTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return embeddingConfigDefaultProbe
	}
	d := time.Duration(seconds) * time.Second
	if d > embeddingConfigMaxProbe {
		return embeddingConfigMaxProbe
	}
	if d < time.Second {
		return time.Second
	}
	return d
}

// probeEmbeddingConfigLocked 对配置的 endpoint 发起真实探测并更新缓存字段。
// 成功/失败均如实写入 embed* 缓存，失败会设置重试冷却，避免反复打上游。
func (s *knowledgeStore) probeEmbeddingConfigLocked(cfg embeddingConfig, model string, timeout time.Duration) embeddingProbeResult {
	res := embeddingProbeResult{Attempted: true, Model: model}
	endpoint := normalizeEmbeddingEndpoint(cfg.Endpoint)
	res.Endpoint = endpoint
	if strings.TrimSpace(cfg.Endpoint) == "" {
		res.Error = "embedding 配置缺少 endpoint"
		s.markEmbeddingFailedLocked(res.Error)
		return res
	}
	if err := validateEmbeddingEndpoint(cfg.Endpoint); err != nil {
		res.Error = err.Error()
		s.markEmbeddingFailedLocked(res.Error)
		return res
	}
	client := s.embeddingHTTPClientLocked()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	vecs, e := s.embedCallWithClient(ctx, client, endpoint, model, []string{"ping"})
	cancel()
	res.LatencyMS = time.Since(start).Milliseconds()
	if e != nil {
		res.Error = connectorTruncate(e.Error(), 240)
		s.embedProbeDone = true
		s.embedReady = false
		s.embedModelName = model
		s.embedErr = res.Error
		s.embedClient = client
		s.embedRetryAfter = s.clock().Add(15 * time.Second)
		return res
	}
	if len(vecs) != 1 || len(vecs[0]) == 0 {
		res.Error = "embedding 探测返回空向量"
		s.markEmbeddingFailedLocked(res.Error)
		return res
	}
	res.OK = true
	res.Dim = len(vecs[0])
	s.embedProbeDone = true
	s.embedReady = true
	s.embedEndpoint = endpoint
	s.embedModelName = model
	s.embedDim = len(vecs[0])
	s.embedErr = ""
	s.embedRetryAfter = time.Time{}
	s.embedClient = client
	return res
}

func (s *knowledgeStore) embeddingConfigResponseLocked(cfg embeddingConfig, exists bool, saved bool, probe embeddingProbeResult, syncRes knowledgeVectorSyncResult) map[string]any {
	model := s.effectiveEmbeddingModelLocked(cfg, exists)
	meta := s.vectorMetaLocked(syncRes)
	resp := map[string]any{
		"ok":                true,
		"saved":             saved,
		"configured":        exists,
		"endpoint":          cfg.Endpoint,
		"model":             model,
		"enabled":           cfg.Enabled,
		"effective_enabled": syncRes.Active,
		"active":            syncRes.Active,
		"probe":             browserResponseMap(probe),
		"updated_at_ms":     cfg.UpdatedAtMS,
		"recovered":         s.embeddingConfigRecovered,
		"config_path":       s.embeddingConfigPath(),
		"fallback":          !syncRes.Active,
		"semantic_fallback": !syncRes.Active,
	}
	if s.embeddingConfigBackup != "" {
		resp["recovered_file"] = s.embeddingConfigBackup
	}
	for k, v := range meta {
		resp[k] = v
	}
	if syncRes.Active {
		resp["note"] = "embedding 配置已保存并探测通过，当前使用本地真向量混合检索（" + syncRes.Model + "，维度 " + fmt.Sprintf("%d", syncRes.Dim) + "）"
	} else {
		if syncRes.Err != "" {
			resp["note"] = "embedding 配置未生效：" + syncRes.Err + "；已回退本地 TF-IDF+同义扩展混合检索，semantic_mode=local_tfidf_synonym"
		} else {
			resp["note"] = "未启用本地 embedding，当前使用本地 TF-IDF+同义扩展混合检索，semantic_mode=local_tfidf_synonym"
		}
	}
	return resp
}

// embeddingConfigActionLocked 处理 embedding_config 读取/设置；调用方必须持有 s.mu。
func (s *knowledgeStore) embeddingConfigActionLocked(in embeddingConfigRequest) (map[string]any, error) {
	cfg, exists, err := s.readEmbeddingConfigLocked()
	if err != nil {
		return nil, err
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "" && action != "read" && action != "get" && action != "status" && action != "set" && action != "save" {
		return nil, fmt.Errorf("未知的 embedding_config action %q（支持 read/status/set）", in.Action)
	}
	hasChange := in.Endpoint != nil || in.Model != nil || in.Enabled != nil
	if action == "read" || action == "get" || action == "status" {
		hasChange = false
	}
	if !hasChange {
		// 读取：若启用则做一次重新探测，保证返回的 effective_enabled/semantic_mode 是当前真实状态。
		s.resetEmbeddingProbeLocked()
		var probe embeddingProbeResult
		if exists && cfg.Enabled {
			model := s.effectiveEmbeddingModelLocked(cfg, exists)
			probe = s.probeEmbeddingConfigLocked(cfg, model, embeddingConfigDefaultProbe)
		} else if exists && !cfg.Enabled {
			model := s.effectiveEmbeddingModelLocked(cfg, exists)
			s.embedProbeDone = true
			s.embedReady = false
			s.embedErr = "embedding 配置已停用（enabled=false）"
			s.embedModelName = model
			s.embedRetryAfter = time.Time{}
			probe = embeddingProbeResult{Attempted: false, OK: false, Model: model, Error: s.embedErr}
		}
		all, re := s.read()
		if re != nil {
			return nil, fmt.Errorf("读取知识库失败：%v", re)
		}
		syncRes := s.syncVectorsLocked(all)
		if !exists {
			probe = embeddingProbeResult{Attempted: s.embedProbeDone, OK: s.embedReady, Endpoint: s.embedEndpoint, Model: s.embedModelName, Dim: s.embedDim, Error: s.embedErr}
		} else if !cfg.Enabled {
			probe = embeddingProbeResult{Attempted: false, OK: false, Model: s.embedModelName, Error: "embedding 配置已停用（enabled=false）"}
		}
		return s.embeddingConfigResponseLocked(cfg, exists, false, probe, syncRes), nil
	}

	// 设置：基于现有配置（或损坏隔离后的空配置）局部更新。
	if in.Endpoint != nil {
		v := strings.TrimSpace(*in.Endpoint)
		if err := validateEmbeddingEndpoint(v); err != nil {
			return nil, err
		}
		cfg.Endpoint = v
	}
	if in.Model != nil {
		v := strings.TrimSpace(*in.Model)
		if len(v) > 200 || strings.IndexFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, errors.New("model 名称过长（上限 200 字节）或包含控制字符")
		}
		cfg.Model = v
	}
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	} else if !exists && in.Endpoint != nil && strings.TrimSpace(cfg.Endpoint) != "" {
		// 首次配置只给 endpoint/model 未显式给 enabled 时，按启用处理。
		cfg.Enabled = true
	}
	if cfg.Enabled {
		if strings.TrimSpace(cfg.Endpoint) == "" {
			return nil, errors.New("启用 embedding 需要提供 endpoint（例如 http://127.0.0.1:8080/v1/embeddings）")
		}
		if err := validateEmbeddingEndpoint(cfg.Endpoint); err != nil {
			return nil, err
		}
	}
	cfg.Version = embeddingConfigVersion
	cfg.UpdatedAtMS = s.clock().UnixMilli()
	if werr := durableWriteJSON(s.embeddingConfigPath(), cfg, 0600); werr != nil {
		return nil, fmt.Errorf("保存 embedding 配置失败：%v", werr)
	}
	exists = true
	s.resetEmbeddingProbeLocked()
	model := s.effectiveEmbeddingModelLocked(cfg, exists)
	var probe embeddingProbeResult
	if cfg.Enabled {
		probe = s.probeEmbeddingConfigLocked(cfg, model, embeddingProbeTimeout(in.TimeoutSeconds))
	} else {
		s.embedProbeDone = true
		s.embedReady = false
		s.embedModelName = model
		s.embedErr = "embedding 配置已停用（enabled=false）"
		s.embedRetryAfter = time.Time{}
		probe = embeddingProbeResult{Attempted: false, OK: false, Model: model, Error: s.embedErr}
	}
	all, re := s.read()
	if re != nil {
		return nil, fmt.Errorf("读取知识库失败：%v", re)
	}
	syncRes := s.syncVectorsLocked(all)
	// syncVectorsLocked 在探测失败时会复用上面的失败缓存，不再重复请求上游。
	return s.embeddingConfigResponseLocked(cfg, exists, true, probe, syncRes), nil
}

// actionEmbeddingConfig 是 ecosystem list_actions 中 embedding_config 的处理入口。
func (s *ecosystemService) actionEmbeddingConfig(raw json.RawMessage) (any, bool, error) {
	if s.knowledge == nil {
		return nil, true, errors.New("knowledge store unavailable")
	}
	var in embeddingConfigRequest
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	s.knowledge.mu.Lock()
	defer s.knowledge.mu.Unlock()
	resp, e := s.knowledge.embeddingConfigActionLocked(in)
	if e != nil {
		return nil, true, e
	}
	return resp, true, nil
}
