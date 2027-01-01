package main

// BATCH8: 多模型派活后端（模型互调派活上限）。
// 规则：
//   - 一个任务只有一个主模型（root，depth=0）；主模型可派多个子模型（depth=1）；
//     子模型可再派一层孙模型（depth=2）封顶；depth >= 配置 max_depth（默认 2）再派明确拒绝 max_depth_exceeded。
//   - 只能派已接通模型：通过 modelHub 的真实目录/连接状态校验，未接通/未登录模型删除拒绝 model_not_connected，不假派。
//   - 派活总数量（根除外）与累计 usage 上限可配置并持久化（delegation-config.json）；超限明确 dispatch_limit_exceeded / usage_limit_exceeded。
//   - 同层模型不直接互发消息：后执行的兄弟节点只通过父节点转发的消息历史（via_parent=true、forwarded_by=父节点）接收前序结果，
//     转发 seq 全局单调，顺序由父节点串行转发保证。

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	delegationDefaultMaxDispatches = 8
	delegationHardMaxDispatches    = 64
	delegationDefaultMaxTokens     = 100000
	delegationHardMaxTokens        = 10_000_000
	delegationDefaultTimeoutSec    = 120
	delegationMaxTimeoutSec        = 600
)

type delegationConfig struct {
	MaxDepth      int   `json:"max_depth"` // 0..2，默认 2（root=0, child=1, grandchild=2）
	MaxDispatches int   `json:"max_dispatches"`
	MaxTokens     int64 `json:"max_tokens"`
	UpdatedAtMS   int64 `json:"updated_at_ms,omitempty"`
}

func defaultDelegationConfig() delegationConfig {
	return delegationConfig{MaxDepth: 2, MaxDispatches: delegationDefaultMaxDispatches, MaxTokens: delegationDefaultMaxTokens}
}

func (c delegationConfig) normalized() (delegationConfig, error) {
	if c.MaxDepth == 0 {
		// 注意：0 是合法配置（只允许主模型），但未设置时也落 0；由 Load 区分：
		// 配置文件缺失时使用 default；显式设置 0 允许且含义为不可再派子模型。
	}
	if c.MaxDepth < 0 || c.MaxDepth > 2 {
		return c, errors.New("max_depth 必须在 0..2 之间")
	}
	if c.MaxDispatches <= 0 {
		c.MaxDispatches = delegationDefaultMaxDispatches
	}
	if c.MaxDispatches > delegationHardMaxDispatches {
		return c, fmt.Errorf("max_dispatches 超过上限 %d", delegationHardMaxDispatches)
	}
	if c.MaxTokens <= 0 {
		c.MaxTokens = delegationDefaultMaxTokens
	}
	if c.MaxTokens > delegationHardMaxTokens {
		return c, fmt.Errorf("max_tokens 超过上限 %d", delegationHardMaxTokens)
	}
	return c, nil
}

type delegationMessage struct {
	Role        string `json:"role"`
	Content     string `json:"content"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	ViaParent   bool   `json:"via_parent,omitempty"`
	ForwardedBy string `json:"forwarded_by,omitempty"`
	Seq         int64  `json:"seq,omitempty"`
}

type delegationModelInput struct {
	TaskID        string              `json:"task_id"`
	NodeID        string              `json:"node_id"`
	ParentID      string              `json:"parent_id,omitempty"`
	Model         string              `json:"model"`
	ModelAlias    string              `json:"model_alias,omitempty"`
	Depth         int                 `json:"depth"`
	Goal          string              `json:"goal"`
	Prompt        string              `json:"prompt"`
	Effort        string              `json:"effort,omitempty"`
	ServiceTier   string              `json:"service_tier,omitempty"`
	BotName       string              `json:"bot_name,omitempty"`
	BotID         string              `json:"bot_id,omitempty"`
	WindowID      string              `json:"window_id,omitempty"`
	Connectors    []string            `json:"connectors,omitempty"`
	Skills        []string            `json:"skills,omitempty"`
	ExpertType    string              `json:"expert_type,omitempty"`
	ExpertID      string              `json:"expert_id,omitempty"`
	ExpertName    string              `json:"expert_name,omitempty"`
	Permission    string              `json:"permission,omitempty"`
	Workdir       string              `json:"workdir,omitempty"`
	Agent         string              `json:"agent,omitempty"`
	ContextWindow int64               `json:"context_window,omitempty"`
	Messages      []delegationMessage `json:"messages"`
}

type delegationChildSpec struct {
	ID          string   `json:"id,omitempty"`
	Model       string   `json:"model"`
	Prompt      string   `json:"prompt"`
	Role        string   `json:"role,omitempty"`
	BotName     string   `json:"bot_name,omitempty"`
	BotID       string   `json:"bot_id,omitempty"`
	WindowID    string   `json:"window_id,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	ServiceTier string   `json:"service_tier,omitempty"`
	Skills      []string `json:"skills,omitempty"`
	// 上下文长度（token）：子节点可单独指定，未指定时继承顶层。
	ContextWindow      int64 `json:"context_window,omitempty"`
	ContextWindowCamel int64 `json:"contextWindow,omitempty"`
	// snake_case 为主（前端实际发送），同时兼容 camelCase 别名。
	ExpertType      string `json:"expert_type,omitempty"`
	ExpertID        string `json:"expert_id,omitempty"`
	ExpertName      string `json:"expert_name,omitempty"`
	ExpertTypeCamel string `json:"expertType,omitempty"`
	ExpertIDCamel   string `json:"expertId,omitempty"`
	ExpertNameCamel string `json:"expertName,omitempty"`
	// 执行策略：permission（readonly/confirm/full，缺省继承父级）、workdir（缺省继承父级）、agent（执行器）。
	Permission string                `json:"permission,omitempty"`
	Workdir    string                `json:"workdir,omitempty"`
	Agent      string                `json:"agent,omitempty"`
	Children   []delegationChildSpec `json:"children,omitempty"`
	Extra      map[string]any        `json:"extra,omitempty"`
}

func (c delegationChildSpec) expertTypeValue() string {
	return firstNonEmpty(strings.TrimSpace(c.ExpertType), strings.TrimSpace(c.ExpertTypeCamel))
}
func (c delegationChildSpec) expertIDValue() string {
	return firstNonEmpty(strings.TrimSpace(c.ExpertID), strings.TrimSpace(c.ExpertIDCamel))
}
func (c delegationChildSpec) expertNameValue() string {
	return firstNonEmpty(strings.TrimSpace(c.ExpertName), strings.TrimSpace(c.ExpertNameCamel))
}

func (c delegationChildSpec) contextWindowValue() int64 {
	if c.ContextWindow > 0 {
		return c.ContextWindow
	}
	if c.ContextWindowCamel > 0 {
		return c.ContextWindowCamel
	}
	return 0
}

type delegationModelReply struct {
	Text         string                `json:"text"`
	Children     []delegationChildSpec `json:"children,omitempty"`
	InputTokens  int64                 `json:"input_tokens,omitempty"`
	OutputTokens int64                 `json:"output_tokens,omitempty"`
	UsageSource  string                `json:"usage_source,omitempty"`
}

type delegationForward struct {
	Seq          int64  `json:"seq"`
	From         string `json:"from"`
	To           string `json:"to"`
	ViaParent    bool   `json:"via_parent"`
	ForwardedBy  string `json:"forwarded_by"`
	ContentChars int    `json:"content_chars"`
}

type delegationNode struct {
	ID            string              `json:"node_id"`
	ParentID      string              `json:"parent_id,omitempty"`
	Model         string              `json:"model"`
	Depth         int                 `json:"depth"`
	Role          string              `json:"role"` // main | child | grandchild
	BotName       string              `json:"bot_name,omitempty"`
	BotID         string              `json:"bot_id,omitempty"`
	WindowID      string              `json:"window_id,omitempty"`
	Effort        string              `json:"effort,omitempty"`
	ServiceTier   string              `json:"service_tier,omitempty"`
	Skills        []string            `json:"skills,omitempty"`
	ExpertType    string              `json:"expert_type,omitempty"`
	ExpertID      string              `json:"expert_id,omitempty"`
	ExpertName    string              `json:"expert_name,omitempty"`
	Permission    string              `json:"permission,omitempty"`
	Workdir       string              `json:"workdir,omitempty"`
	Agent         string              `json:"agent,omitempty"`
	ContextWindow int64               `json:"context_window,omitempty"`
	Prompt        string              `json:"prompt"`
	Status        string              `json:"status"` // completed | failed | skipped
	ErrorCode     string              `json:"error_code,omitempty"`
	Error         string              `json:"error,omitempty"`
	Output        string              `json:"output,omitempty"`
	InputTokens   int64               `json:"input_tokens"`
	OutputTokens  int64               `json:"output_tokens"`
	UsageSource   string              `json:"usage_source,omitempty"`
	Received      []delegationMessage `json:"received,omitempty"`
	Forwarded     []delegationForward `json:"forwarded,omitempty"`
	StartedAtMS   int64               `json:"started_at_ms,omitempty"`
	FinishedAtMS  int64               `json:"finished_at_ms,omitempty"`
}

type delegationRun struct {
	ID             string              `json:"run_id"`
	TaskID         string              `json:"task_id,omitempty"`
	ProjectID      string              `json:"project_id,omitempty"`
	WindowID       string              `json:"window_id,omitempty"`
	Connectors     []string            `json:"connectors,omitempty"`
	Permission     string              `json:"permission,omitempty"`
	Workdir        string              `json:"workdir,omitempty"`
	ContextWindow  int64               `json:"context_window,omitempty"`
	Goal           string              `json:"goal"`
	MainModel      string              `json:"main_model"`
	Status         string              `json:"status"` // running | completed | failed
	ErrorCode      string              `json:"error_code,omitempty"`
	Error          string              `json:"error,omitempty"`
	Config         delegationConfig    `json:"config"`
	Nodes          []delegationNode    `json:"nodes"`
	Forwards       []delegationForward `json:"forwards"`
	ForwardSeq     int64               `json:"forward_seq"`
	Dispatched     int                 `json:"dispatched"`
	InputTokens    int64               `json:"input_tokens"`
	OutputTokens   int64               `json:"output_tokens"`
	TotalTokens    int64               `json:"total_tokens"`
	UsageSource    string              `json:"usage_source"`
	CreatedAtMS    int64               `json:"created_at_ms"`
	FinishedAtMS   int64               `json:"finished_at_ms,omitempty"`
	FinalOutput    string              `json:"final_output,omitempty"`
	childNodeIndex map[string]int      `json:"-"`
}

type delegationLedger struct {
	Runs []delegationRun `json:"runs"`
}

type delegationService struct {
	path  string
	mu    sync.Mutex
	cfg   delegationConfig
	runs  map[string]*delegationRun
	order []string

	hub   *modelHub
	usage *usageStore
	// eco 提供技能库/专家库只读上下文解析；单测直接构造 delegationService 时可为空。
	eco *ecosystemService
	now func() time.Time
	// 测试接缝：connected 返回当前真正接通可派活的模型 ID 集合；runModel 执行单个模型节点。
	connected func(context.Context) (map[string]bool, error)
	runModel  func(context.Context, string, delegationModelInput) (delegationModelReply, error)
	clockFunc func() time.Time
}

func newDelegationService(path string, hub *modelHub) *delegationService {
	s := &delegationService{path: path, hub: hub, cfg: defaultDelegationConfig(), runs: map[string]*delegationRun{}, now: time.Now}
	s.loadConfig()
	s.loadRuns()
	return s
}

func (s *delegationService) clock() time.Time {
	if s.clockFunc != nil {
		return s.clockFunc()
	}
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *delegationService) configPath() string {
	if strings.TrimSpace(s.path) == "" {
		return "delegation-config.json"
	}
	return s.path + ".config.json"
}

func (s *delegationService) loadConfig() {
	cfg := defaultDelegationConfig()
	raw, exists, recovered, _, e := durableReadFile(s.configPath(), 64<<10, s.clock)
	if e == nil && exists && !recovered && len(raw) > 0 {
		var got delegationConfig
		if json.Unmarshal(raw, &got) == nil {
			// 通过指针区分未设置字段；旧/缺字段按默认补全（显式 max_depth=0 保留）。
			if got.MaxDepth >= 0 && got.MaxDepth <= 2 {
				cfg.MaxDepth = got.MaxDepth
			}
			if got.MaxDispatches > 0 && got.MaxDispatches <= delegationHardMaxDispatches {
				cfg.MaxDispatches = got.MaxDispatches
			}
			if got.MaxTokens > 0 && got.MaxTokens <= delegationHardMaxTokens {
				cfg.MaxTokens = got.MaxTokens
			}
			cfg.UpdatedAtMS = got.UpdatedAtMS
		}
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

func (s *delegationService) loadRuns() {
	if strings.TrimSpace(s.path) == "" {
		return
	}
	raw, exists, recovered, _, e := durableReadFile(s.path, 8<<20, s.clock)
	if e != nil || !exists || recovered || len(raw) == 0 {
		return
	}
	var l delegationLedger
	if json.Unmarshal(raw, &l) != nil {
		_, _ = durableBackupCorruptCopy(s.path, s.clock)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range l.Runs {
		rec := l.Runs[i]
		if rec.Status == "running" {
			rec.Status = "failed"
			rec.ErrorCode = "interrupted"
			rec.Error = "上次派活进程中断，未完成"
			rec.FinishedAtMS = s.clock().UnixMilli()
		}
		cp := rec
		s.runs[cp.ID] = &cp
		s.order = append(s.order, cp.ID)
	}
}

func (s *delegationService) persistLocked() {
	if strings.TrimSpace(s.path) == "" {
		return
	}
	if len(s.order) > 200 {
		for _, id := range s.order[:len(s.order)-200] {
			delete(s.runs, id)
		}
		s.order = append([]string{}, s.order[len(s.order)-200:]...)
	}
	l := delegationLedger{Runs: make([]delegationRun, 0, len(s.order))}
	for _, id := range s.order {
		if rec := s.runs[id]; rec != nil {
			cp := *rec
			l.Runs = append(l.Runs, cp)
		}
	}
	raw, e := json.Marshal(l)
	if e == nil {
		_ = os.MkdirAll(filepath.Dir(s.path), 0700)
		_ = durableAtomicWrite(s.path, raw, 0600)
	}
}

func delegationNewID() string {
	var b [12]byte
	if _, e := rand.Read(b[:]); e != nil {
		return fmt.Sprintf("dlg-%d", time.Now().UnixNano())
	}
	return "dlg-" + fmt.Sprintf("%x", b[:])
}

func (s *delegationService) connectedModels(ctx context.Context) (map[string]bool, error) {
	if s.connected != nil {
		return s.connected(ctx)
	}
	if s.hub == nil {
		return nil, errWith("models_unavailable", "模型目录/通道未接入，无法校验模型是否已接通")
	}
	cat := s.hub.catalog(ctx, false)
	set := map[string]bool{}
	for _, m := range cat.Models {
		set[m.ID] = true
	}
	// 兼容 catalog 里 provider 已接通但模型未展开的情况：仅把真实可用 provider 的显式模型当作可派。
	for _, p := range cat.Providers {
		if p.Available {
			for _, m := range p.Models {
				if p.Source == "magpie" {
					set["magpie:"+m] = true
				} else if p.Source == "preset" {
					set["preset:"+strings.TrimPrefix(p.ID, "preset:")+":"+m] = true
				} else if p.Source == "compatible" {
					set["compatible"] = true
				} else if p.Source == "cli" {
					set["cli:"+strings.TrimPrefix(p.ID, "cli:")+":"+m] = true
				}
			}
		}
	}
	return set, nil
}

func (s *delegationService) ensureModel(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errWith("invalid_args", "model 不能为空")
	}
	set, e := s.connectedModels(ctx)
	if e != nil {
		return e
	}
	if !set[id] {
		return errWith("model_not_connected", "模型未接通或未登录，拒绝派活："+id+"；请先配置厂商 API Key / 确认 Magpie 网关 / 完成 CLI 登录")
	}
	return nil
}

// executeModel performs one node call with redaction/restore and usage capture.
func (s *delegationService) executeModel(ctx context.Context, run *delegationRun, modelID string, in delegationModelInput) (delegationModelReply, error) {
	if s.runModel != nil {
		return s.runModel(ctx, modelID, in)
	}
	if s.hub == nil {
		return delegationModelReply{}, errWith("models_unavailable", "模型通道未接入")
	}
	m, e := s.hub.resolveDelegationModel(ctx, modelID, in.Workdir, in.Permission)
	if e != nil {
		return delegationModelReply{}, errWith("model_not_connected", "模型不可用："+modelID+"："+e.Error())
	}
	msgs := []chatMessage{}
	for _, x := range in.Messages {
		role := x.Role
		if role != "assistant" && role != "system" {
			role = "user"
		}
		msgs = append(msgs, chatMessage{Role: role, Content: x.Content})
	}
	if len(msgs) == 0 {
		msgs = append(msgs, chatMessage{Role: "user", Content: in.Prompt})
	}
	masked, mapping, e := redactModelMessagesWithMapping(msgs)
	if e != nil {
		return delegationModelReply{}, errWith("privacy_redaction_failed", "隐私脱敏失败，已拦截派活模型调用")
	}
	if in.ContextWindow > 0 {
		masked = truncateChatMessagesToWindow(masked, in.ContextWindow)
	}
	if strings.TrimSpace(in.Effort) != "" {
		if applied, _, effortErr := applyEffortToModel(modelID, m, in.Effort); effortErr == nil && applied != nil {
			m = applied
		}
	}
	if normalizeServiceTierRequest(in.ServiceTier) != "" {
		m = applyServiceTierToModel(m, in.ServiceTier)
	}
	reply, e := m.reply(ctx, masked)
	if e != nil {
		return delegationModelReply{}, e
	}
	reply = Restore(reply, mapping)
	inTok, outTok, src := modelUsageDetailed(m)
	return delegationModelReply{Text: reply, InputTokens: inTok, OutputTokens: outTok, UsageSource: src}, nil
}

// redactModelMessagesWithMapping mirrors redactModelMessages but returns the merged mapping.
func redactModelMessagesWithMapping(messages []chatMessage) ([]chatMessage, map[string]string, error) {
	// 复用聊天链路的 redactModelMessages 语义：逐条脱敏并合并全局映射。
	reserved := map[string]bool{}
	for _, m := range messages {
		for _, p := range redactPlaceholderRe.FindAllString(m.Content, -1) {
			reserved[p] = true
		}
	}
	mapping := map[string]string{}
	byValue := map[string]string{}
	counters := map[string]int{}
	out := make([]chatMessage, len(messages))
	for i, m := range messages {
		masked, local, e := chatRedact(m.Content)
		if e != nil {
			return nil, nil, e
		}
		out[i] = chatMessage{m.Role, masked}
		if len(local) == 0 {
			continue
		}
		remap := map[string]string{}
		for lp, val := range local {
			if gv, ok := byValue[val]; ok {
				remap[lp] = gv
				continue
			}
			label := lp[1:strings.LastIndex(lp, "_")]
			if label == "" {
				label = "信息"
			}
			var gp string
			for {
				counters[label]++
				gp = fmt.Sprintf("[%s_%d]", label, counters[label])
				if !reserved[gp] && mapping[gp] == "" {
					break
				}
			}
			mapping[gp] = val
			byValue[val] = gp
			remap[lp] = gp
		}
		rewrite := func(s string) string {
			return redactPlaceholderRe.ReplaceAllStringFunc(s, func(p string) string {
				if g, ok := remap[p]; ok {
					return g
				}
				return p
			})
		}
		for lp, gv := range remap {
			mapping[gv] = rewrite(local[lp])
		}
		out[i].Content = rewrite(masked)
	}
	return out, mapping, nil
}

func delegationValidateTree(children []delegationChildSpec, depth int, maxDepth int, count *int, maxDispatches int) error {
	for _, c := range children {
		if depth > maxDepth {
			return errWith("max_depth_exceeded", fmt.Sprintf("派活层级超过上限：最多允许主模型→子模型→孙模型（max_depth=%d），拒绝 depth=%d", maxDepth, depth))
		}
		*count++
		if *count > maxDispatches {
			return errWith("dispatch_limit_exceeded", fmt.Sprintf("派活数量超过上限：本次最多 %d 个（不含主模型）", maxDispatches))
		}
		if strings.TrimSpace(c.Model) == "" {
			return errWith("invalid_args", "子模型 model 不能为空")
		}
		if len(c.Prompt) > 12000 {
			return errWith("invalid_args", "子任务 prompt 最长 12000 字节")
		}
		if err := delegationValidateTree(c.Children, depth+1, maxDepth, count, maxDispatches); err != nil {
			return err
		}
	}
	return nil
}

func delegationValidateModels(ctx context.Context, s *delegationService, mainModel string, children []delegationChildSpec) error {
	if e := s.ensureModel(ctx, mainModel); e != nil {
		return e
	}
	var walk func([]delegationChildSpec) error
	walk = func(list []delegationChildSpec) error {
		for _, c := range list {
			if e := s.ensureModel(ctx, c.Model); e != nil {
				return e
			}
			if e := walk(c.Children); e != nil {
				return e
			}
		}
		return nil
	}
	return walk(children)
}

type delegationTaskRequest struct {
	TaskID             string                `json:"task_id"`
	ProjectID          string                `json:"project_id,omitempty"`
	WindowID           string                `json:"window_id,omitempty"`
	Connectors         []string              `json:"connectors,omitempty"`
	Permission         string                `json:"permission,omitempty"`
	Workdir            string                `json:"workdir,omitempty"`
	ContextWindow      int64                 `json:"context_window,omitempty"`
	ContextWindowCamel int64                 `json:"contextWindow,omitempty"`
	Goal               string                `json:"goal"`
	MainModel          string                `json:"main_model"`
	Children           []delegationChildSpec `json:"children"`
	MaxDepth           *int                  `json:"max_depth"`
	MaxDispatches      int                   `json:"max_dispatches"`
	MaxTokens          int64                 `json:"max_tokens"`
}

func (s *delegationService) currentConfig(req delegationTaskRequest) (delegationConfig, error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if req.MaxDepth != nil {
		cfg.MaxDepth = *req.MaxDepth
	}
	if req.MaxDispatches > 0 {
		cfg.MaxDispatches = req.MaxDispatches
	}
	if req.MaxTokens > 0 {
		cfg.MaxTokens = req.MaxTokens
	}
	return cfg.normalized()
}

func delegationExtraString(extra map[string]any, key string) string {
	if extra == nil {
		return ""
	}
	if v, ok := extra[key]; ok {
		if s, ok := v.(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// delegationResolveEffort returns explicit effort or parses the legacy
// 「【思考档位】xxx」line that the frontend has always embedded in prompts.
func delegationResolveEffort(effort, prompt string) string {
	effort = strings.TrimSpace(effort)
	if effort != "" {
		return effort
	}
	idx := strings.Index(prompt, "【思考档位】")
	if idx < 0 {
		return ""
	}
	rest := prompt[idx+len("【思考档位】"):]
	if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
		rest = rest[:nl]
	}
	rest = strings.TrimSpace(rest)
	if rest == "" || rest == "默认" || strings.EqualFold(rest, "default") || rest == "auto" {
		return ""
	}
	return rest
}

func delegationArtifactKind(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	dot := strings.LastIndex(lower, ".")
	ext := ""
	if dot >= 0 {
		ext = lower[dot:]
	}
	switch ext {
	case ".html", ".htm":
		return "html"
	case ".csv", ".tsv":
		return "csv"
	case ".json":
		return "json"
	case ".py", ".js", ".ts", ".go", ".rs", ".sh", ".css", ".java", ".c", ".cpp":
		return "code"
	case ".md", ".markdown":
		return "markdown"
	default:
		return "markdown"
	}
}

func (s *ecosystemService) saveDelegationArtifacts(run delegationRun) []artifact {
	if s == nil || s.artifacts == nil {
		return nil
	}
	if strings.TrimSpace(run.ProjectID) == "" && strings.TrimSpace(run.WindowID) == "" {
		return nil
	}
	saved := []artifact{}
	for _, node := range run.Nodes {
		if node.Depth <= 0 || strings.TrimSpace(node.Output) == "" {
			continue
		}
		botName := strings.TrimSpace(node.BotName)
		if botName == "" {
			botName = strings.TrimSpace(node.BotID)
		}
		if botName == "" {
			botName = "助理"
		}
		title := botName + "-任务产出.md"
		kind := delegationArtifactKind(title)
		if a, e := s.artifacts.upsertTaskArtifact(run.ProjectID, firstNonEmpty(node.WindowID, run.WindowID), "", "", title, kind, title, "任务产物", node.Output); e == nil {
			saved = append(saved, a)
		}
	}
	return saved
}

func (r *delegationRun) appendNode(n delegationNode) int {
	r.Nodes = append(r.Nodes, n)
	if r.childNodeIndex == nil {
		r.childNodeIndex = map[string]int{}
	}
	idx := len(r.Nodes) - 1
	r.childNodeIndex[n.ID] = idx
	return idx
}

func (r *delegationRun) node(id string) *delegationNode {
	idx, ok := r.childNodeIndex[id]
	if !ok || idx < 0 || idx >= len(r.Nodes) {
		return nil
	}
	return &r.Nodes[idx]
}

func (req delegationTaskRequest) contextWindowValue() int64 {
	if req.ContextWindow > 0 {
		return req.ContextWindow
	}
	if req.ContextWindowCamel > 0 {
		return req.ContextWindowCamel
	}
	return 0
}

// validateDelegationContextWindow 按 /migration/chat 同口径校验上下文长度：
// 4096~10000000 整数 token；模型有物理上限/档位时校验不超过上限且命中档位。
func (s *delegationService) validateDelegationContextWindow(ctx context.Context, model string, tokens int64) error {
	if tokens <= 0 {
		return nil
	}
	if tokens < 4096 || tokens > 10_000_000 {
		return errWith("invalid_context_window", "上下文长度不合法：需为 4096 到 10000000 之间的整数 token 值")
	}
	if s.hub != nil && strings.TrimSpace(model) != "" {
		cap, tiers := s.hub.modelContextMeta(ctx, model)
		if cap > 0 && tokens > cap {
			return errWith("context_window_exceeded", "所选上下文长度超过模型物理上限")
		}
		if len(tiers) > 0 {
			found := false
			for _, v := range tiers {
				if v == tokens {
					found = true
					break
				}
			}
			if !found {
				return errWith("context_window_unsupported", "该模型不支持所选上下文长度档位")
			}
		}
	}
	return nil
}

func (s *delegationService) validateDelegationChildrenContextWindows(ctx context.Context, children []delegationChildSpec, inherited int64) error {
	for _, c := range children {
		w := c.contextWindowValue()
		if w <= 0 {
			w = inherited
		}
		if w > 0 {
			if e := s.validateDelegationContextWindow(ctx, strings.TrimSpace(c.Model), w); e != nil {
				return e
			}
		}
		if e := s.validateDelegationChildrenContextWindows(ctx, c.Children, w); e != nil {
			return e
		}
	}
	return nil
}

// permissionRank：readonly(0) < ask(1) < allow_all(2)。任务作用域取更严格档，避免子任务放宽全局权限。
func permissionRank(v string) int {
	n, ok := normalizePermission(v)
	if !ok {
		return 0
	}
	switch n {
	case permAllowAll:
		return 2
	case permAsk:
		return 1
	}
	return 0
}

// permissionStrictest 取两个权限档里更严的一个（无法识别的值按只读处理）。
func permissionStrictest(a, b string) string {
	na, okA := normalizePermission(a)
	if !okA {
		return permReadonly
	}
	nb, okB := normalizePermission(b)
	if !okB {
		return permReadonly
	}
	if permissionRank(na) <= permissionRank(nb) {
		return na
	}
	return nb
}

// normalizeDelegationWorkdir 校验并清理工作目录：空串合法（跟随项目目录）；超长或含 NUL 拒绝。
func normalizeDelegationWorkdir(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", true
	}
	if strings.ContainsRune(v, 0) || len([]rune(v)) > 500 {
		return "", false
	}
	return filepath.Clean(v), true
}

// delegationChildPolicy 解析子节点执行策略：permission 取父级与本节点更严者；workdir 缺省继承父级；
// agent 仅支持 builtin/claude/codex/antigravity（空跟随模型）。
func delegationChildPolicy(c delegationChildSpec, parentPerm, parentWorkdir string) (perm, workdir, agent string, err error) {
	perm = parentPerm
	if strings.TrimSpace(perm) == "" {
		perm = permAllowAll
	}
	if v := strings.TrimSpace(c.Permission); v != "" {
		n, ok := normalizePermission(v)
		if !ok {
			return "", "", "", errWith("invalid_permission", "子任务权限档无效："+v)
		}
		perm = permissionStrictest(perm, n)
	}
	workdir = parentWorkdir
	if v := strings.TrimSpace(c.Workdir); v != "" {
		w, ok := normalizeDelegationWorkdir(v)
		if !ok {
			return "", "", "", errWith("invalid_workdir", "子任务工作目录无效")
		}
		workdir = w
	}
	agent = normalizeBotAgent(c.Agent)
	if agent == "invalid" {
		return "", "", "", errWith("invalid_agent", "子任务执行器无效："+strings.TrimSpace(c.Agent))
	}
	return perm, workdir, agent, nil
}

// validateDelegationPolicy 汇总并校验顶层与全部子节点的执行策略，返回任务级权限（不宽于全局）
// 与工作目录（顶层优先，子级可继承/覆盖；仅用于校验时沿树向下传递）。
func validateDelegationPolicy(reqPerm, reqWorkdir, parentPerm, parentWorkdir string, children []delegationChildSpec, depth int) (perm, workdir string, err error) {
	perm = parentPerm
	if strings.TrimSpace(perm) == "" {
		perm = permAllowAll
	}
	if v := strings.TrimSpace(reqPerm); v != "" {
		n, ok := normalizePermission(v)
		if !ok {
			return "", "", errWith("invalid_permission", "任务权限档无效："+v)
		}
		perm = permissionStrictest(perm, n)
	}
	workdir = parentWorkdir
	if v := strings.TrimSpace(reqWorkdir); v != "" {
		w, ok := normalizeDelegationWorkdir(v)
		if !ok {
			return "", "", errWith("invalid_workdir", "任务工作目录无效")
		}
		workdir = w
	}
	if depth > 8 {
		return "", "", errWith("invalid_args", "子任务层级过深")
	}
	for _, c := range children {
		cp, cw, _, e := delegationChildPolicy(c, perm, workdir)
		if e != nil {
			return "", "", e
		}
		subPerm, _, e2 := validateDelegationPolicy("", "", cp, cw, c.Children, depth+1)
		if e2 != nil {
			return "", "", e2
		}
		// 任务级取全树最严：任一子/孙节点只读都会把任务作用域收紧为只读。
		perm = permissionStrictest(perm, subPerm)
	}
	return perm, workdir, nil
}

func (s *delegationService) runTask(ctx context.Context, req delegationTaskRequest) (delegationRun, error) {
	req.Goal = strings.TrimSpace(req.Goal)
	req.MainModel = strings.TrimSpace(req.MainModel)
	if req.Goal == "" || len(req.Goal) > 12000 {
		return delegationRun{}, errWith("invalid_args", "goal 必填且最长 12000 字节")
	}
	if req.MainModel == "" {
		return delegationRun{}, errWith("invalid_args", "main_model 必填")
	}
	rootWindow := req.contextWindowValue()
	if e := s.validateDelegationContextWindow(ctx, req.MainModel, rootWindow); e != nil {
		return delegationRun{}, e
	}
	if e := s.validateDelegationChildrenContextWindows(ctx, req.Children, rootWindow); e != nil {
		return delegationRun{}, e
	}
	globalPerm := permAllowAll
	if s.eco != nil {
		if m, _ := s.eco.globalPermission(); m != "" {
			globalPerm = m
		}
	}
	effPerm, effWorkdir, pe := validateDelegationPolicy(req.Permission, req.Workdir, globalPerm, "", req.Children, 0)
	if pe != nil {
		return delegationRun{}, pe
	}
	cfg, e := s.currentConfig(req)
	if e != nil {
		return delegationRun{}, errWith("invalid_args", e.Error())
	}
	count := 0
	if e := delegationValidateTree(req.Children, 1, cfg.MaxDepth, &count, cfg.MaxDispatches); e != nil {
		return delegationRun{}, e
	}
	if e := delegationValidateModels(ctx, s, req.MainModel, req.Children); e != nil {
		return delegationRun{}, e
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, delegationDefaultTimeoutSec*time.Second)
	defer cancel()
	nowMS := s.clock().UnixMilli()
	run := &delegationRun{
		ID: delegationNewID(), TaskID: strings.TrimSpace(req.TaskID), ProjectID: strings.TrimSpace(req.ProjectID), WindowID: strings.TrimSpace(req.WindowID),
		Permission: effPerm, Workdir: effWorkdir,
		ContextWindow: rootWindow,
		Goal:          req.Goal, MainModel: req.MainModel,
		Status: "running", Config: cfg, Nodes: []delegationNode{}, Forwards: []delegationForward{},
		UsageSource: "unknown", CreatedAtMS: nowMS, childNodeIndex: map[string]int{},
	}
	if run.TaskID == "" {
		run.TaskID = run.ID
	}
	run.Connectors = normalizeDelegationConnectorKeys(req.Connectors)
	if s.eco != nil {
		// 任务级连接器白名单作用域：窗口连接器为空也建作用域，表示不开放任何连接器；
		// 权限取全局与子任务声明里更严的一档，工作目录写入作用域供执行器/审计读取。
		_ = s.eco.registerDelegationScope(run.TaskID, run.Connectors, run.Permission, run.Workdir)
	}
	s.mu.Lock()
	s.runs[run.ID] = run
	s.order = append(s.order, run.ID)
	s.persistLocked()
	s.mu.Unlock()

	root := delegationNode{
		ID: "root", Model: req.MainModel, Depth: 0, Role: "main", Prompt: req.Goal, Status: "running",
		WindowID: run.WindowID, Permission: run.Permission, Workdir: run.Workdir, ContextWindow: rootWindow,
	}
	rootID := root.ID
	run.appendNode(root)
	err := s.executeDelegationNode(runCtx, run, rootID, "", req.MainModel, 0, "main", req.Goal, nil, req.Children)
	run.FinishedAtMS = s.clock().UnixMilli()
	if err != nil {
		run.Status = "failed"
		var code string
		msg := err.Error()
		if c, m, ok := strings.Cut(msg, ": "); ok {
			code, msg = c, m
		} else {
			code = "delegation_failed"
		}
		if code == "" {
			code = "delegation_failed"
		}
		run.ErrorCode = code
		run.Error = msg
		if root := run.node(rootID); root != nil && root.Status == "running" {
			root.Status = "failed"
			root.ErrorCode = code
			root.Error = msg
			root.FinishedAtMS = s.clock().UnixMilli()
		}
	} else {
		run.Status = "completed"
		if root := run.node(rootID); root != nil {
			run.FinalOutput = root.Output
		}
	}
	s.mu.Lock()
	s.persistLocked()
	out := *run
	s.mu.Unlock()
	if err != nil {
		return out, err
	}
	return out, nil
}

func (s *delegationService) executeDelegationNode(ctx context.Context, run *delegationRun, nodeID, parentID, model string, depth int, role, prompt string, incoming []delegationMessage, plannedChildren []delegationChildSpec) error {
	if err := ctx.Err(); err != nil {
		return errWith("upstream_timeout", "派活任务超时或已取消")
	}
	if run.TotalTokens >= run.Config.MaxTokens {
		return errWith("usage_limit_exceeded", fmt.Sprintf("用量超过上限：已用 %d tokens，上限 %d", run.TotalTokens, run.Config.MaxTokens))
	}
	idx := run.childNodeIndex[nodeID]
	node := &run.Nodes[idx]
	start := s.clock()
	node.StartedAtMS = start.UnixMilli()
	node.Received = append([]delegationMessage{}, incoming...)

	sysContent := fmt.Sprintf("你是模型节点 %s（%s），层级 depth=%d。只基于真实输入回答；如需派活必须遵守层级/数量上限。", nodeID, model, depth)
	sysContent += s.delegationContextForNode(run, node)
	// 上下文窗口：节点显式指定优先，否则沿任务请求继承；仍未指定时读取对应
	// 项目窗口/会话已保存的上下文选择（set_context_window），都没有则用模型默认上限。
	ctxWindow := node.ContextWindow
	if ctxWindow <= 0 && s.eco != nil && s.eco.followChat != nil {
		ctxWindow = s.eco.followChat.savedContextWindow("", firstNonEmpty(node.WindowID, run.WindowID))
	}
	if ctxWindow > 0 {
		if e := s.validateDelegationContextWindow(ctx, model, ctxWindow); e != nil {
			code, msg := "invalid_context_window", e.Error()
			if c, m, ok := strings.Cut(msg, ": "); ok {
				code, msg = c, m
			}
			node.Status, node.ErrorCode, node.Error = "failed", code, msg
			node.FinishedAtMS = s.clock().UnixMilli()
			s.recordDelegationUsage(run, model, nodeID, delegationModelReply{}, false, code)
			return e
		}
		node.ContextWindow = ctxWindow
	}
	msgs := []delegationMessage{}
	msgs = append(msgs, delegationMessage{Role: "system", Content: sysContent})
	msgs = append(msgs, incoming...)
	msgs = append(msgs, delegationMessage{Role: "user", Content: prompt})
	if ctxWindow > 0 {
		cm := make([]chatMessage, 0, len(msgs))
		for _, m := range msgs {
			cm = append(cm, chatMessage{Role: m.Role, Content: m.Content})
		}
		trimmed := truncateChatMessagesToWindow(cm, ctxWindow)
		msgs = msgs[:0]
		for _, m := range trimmed {
			msgs = append(msgs, delegationMessage{Role: m.Role, Content: m.Content})
		}
	}
	effort := delegationResolveEffort(node.Effort, prompt)
	input := delegationModelInput{
		TaskID: run.TaskID, NodeID: nodeID, ParentID: parentID, Model: model, Depth: depth, Goal: run.Goal,
		Prompt: prompt, Effort: effort, ServiceTier: node.ServiceTier, BotName: node.BotName, BotID: node.BotID, WindowID: node.WindowID,
		Connectors: append([]string{}, run.Connectors...), Skills: append([]string{}, node.Skills...),
		ExpertType: node.ExpertType, ExpertID: node.ExpertID, ExpertName: node.ExpertName, ContextWindow: ctxWindow,
		Permission: node.Permission, Workdir: node.Workdir, Agent: node.Agent,
		Messages: msgs,
	}
	reply, err := s.executeModel(ctx, run, model, input)
	if err != nil {
		code := "model_error"
		msg := err.Error()
		if c, m, ok := strings.Cut(msg, ": "); ok {
			code, msg = c, m
		}
		node.Status, node.ErrorCode, node.Error = "failed", code, msg
		node.FinishedAtMS = s.clock().UnixMilli()
		s.recordDelegationUsage(run, model, nodeID, reply, false, code)
		return err
	}
	node.Output = reply.Text
	node.InputTokens, node.OutputTokens = reply.InputTokens, reply.OutputTokens
	node.UsageSource = reply.UsageSource
	if node.UsageSource == "" {
		node.UsageSource = "unknown"
	}
	run.InputTokens += reply.InputTokens
	run.OutputTokens += reply.OutputTokens
	run.TotalTokens = run.InputTokens + run.OutputTokens
	if run.UsageSource != "provider" {
		if node.UsageSource == "provider" {
			run.UsageSource = "provider"
		} else if run.UsageSource == "" || run.UsageSource == "unknown" {
			run.UsageSource = node.UsageSource
		}
	}
	if run.TotalTokens > run.Config.MaxTokens {
		node.Status, node.ErrorCode, node.Error = "failed", "usage_limit_exceeded", fmt.Sprintf("用量超过上限：%d > %d", run.TotalTokens, run.Config.MaxTokens)
		node.FinishedAtMS = s.clock().UnixMilli()
		s.recordDelegationUsage(run, model, nodeID, reply, false, "usage_limit_exceeded")
		return errWith("usage_limit_exceeded", node.Error)
	}

	children := plannedChildren
	if len(reply.Children) > 0 {
		children = append(append([]delegationChildSpec{}, children...), reply.Children...)
	}
	if len(children) > 0 {
		if depth >= run.Config.MaxDepth {
			node.Status, node.ErrorCode, node.Error = "failed", "max_depth_exceeded", fmt.Sprintf("层级封顶：depth=%d 不允许再派子模型（max_depth=%d）", depth, run.Config.MaxDepth)
			node.FinishedAtMS = s.clock().UnixMilli()
			s.recordDelegationUsage(run, model, nodeID, reply, false, "max_depth_exceeded")
			return errWith("max_depth_exceeded", node.Error)
		}
		// 运行时新增的子模型也必须已接通；数量上限按每个父节点实际直接派发的子任务累计
		// （顶层计划树的递归总数已在 runTask 入口校验，这里不重复计数）。
		for _, c := range children {
			if strings.TrimSpace(c.Model) == "" {
				node.Status, node.ErrorCode, node.Error = "failed", "invalid_args", "子模型 model 不能为空"
				return errWith("invalid_args", node.Error)
			}
			if e := s.ensureModel(ctx, c.Model); e != nil {
				node.Status, node.ErrorCode, node.Error = "failed", "model_not_connected", e.Error()
				node.FinishedAtMS = s.clock().UnixMilli()
				s.recordDelegationUsage(run, model, nodeID, reply, false, "model_not_connected")
				return e
			}
		}
		depthCount := 0
		if e := delegationValidateTree(children, depth+1, run.Config.MaxDepth, &depthCount, delegationHardMaxDispatches); e != nil {
			node.Status, node.ErrorCode, node.Error = "failed", "max_depth_exceeded", e.Error()
			node.FinishedAtMS = s.clock().UnixMilli()
			s.recordDelegationUsage(run, model, nodeID, reply, false, "max_depth_exceeded")
			return e
		}
		if run.Dispatched+len(children) > run.Config.MaxDispatches {
			msg := fmt.Sprintf("派活数量超过上限：本次最多 %d 个（不含主模型）", run.Config.MaxDispatches)
			node.Status, node.ErrorCode, node.Error = "failed", "dispatch_limit_exceeded", msg
			node.FinishedAtMS = s.clock().UnixMilli()
			s.recordDelegationUsage(run, model, nodeID, reply, false, "dispatch_limit_exceeded")
			return errWith("dispatch_limit_exceeded", msg)
		}
		run.Dispatched += len(children)

		var forwarded []delegationMessage
		for i, c := range children {
			cid := strings.TrimSpace(c.ID)
			if cid == "" {
				cid = fmt.Sprintf("%s-c%d", nodeID, i+1)
			}
			// 防止 id 冲突（同一父节点下重复）。
			baseCID := cid
			for dup := 2; cid == "root" || run.childNodeIndex[cid] != 0; dup++ {
				cid = fmt.Sprintf("%s-%d", baseCID, dup)
			}
			childRole := "child"
			if depth+1 >= 2 {
				childRole = "grandchild"
			}
			childPrompt := strings.TrimSpace(c.Prompt)
			if childPrompt == "" {
				childPrompt = fmt.Sprintf("父节点 %s 的分工：基于共同目标提供你可核查的结果与限制。", nodeID)
			}
			childMsgs := []delegationMessage{}
			for _, m := range forwarded {
				// 同层兄弟不直连：前序兄弟结果只经当前父节点转发，seq 全局单调。
				run.ForwardSeq++
				msg := m
				msg.Role = "assistant"
				msg.To = cid
				msg.From = m.From
				msg.ViaParent = true
				msg.ForwardedBy = nodeID
				msg.Seq = run.ForwardSeq
				fwd := delegationForward{
					Seq: msg.Seq, From: msg.From, To: cid, ViaParent: true, ForwardedBy: nodeID,
					ContentChars: utf8.RuneCountInString(msg.Content),
				}
				run.Forwards = append(run.Forwards, fwd)
				node = run.node(nodeID)
				if node != nil {
					node.Forwarded = append(node.Forwarded, fwd)
				}
				childMsgs = append(childMsgs, msg)
			}
			childBotName := firstNonEmpty(c.BotName, delegationExtraString(c.Extra, "bot_name"))
			childBotID := firstNonEmpty(c.BotID, delegationExtraString(c.Extra, "bot_id"))
			childWindowID := firstNonEmpty(c.WindowID, run.WindowID)
			childEffort := firstNonEmpty(c.Effort, delegationExtraString(c.Extra, "effort"))
			childServiceTier := firstNonEmpty(c.ServiceTier, delegationExtraString(c.Extra, "service_tier"))
			childSkills := normalizeBotSkills(c.Skills)
			childExpertType, childExpertID, childExpertName, _ := normalizeBotExpertBinding(
				c.expertTypeValue(), c.expertIDValue(), c.expertNameValue(), "")
			childWindow := c.contextWindowValue()
			if childWindow <= 0 {
				childWindow = run.ContextWindow
			}
			parentNode := run.node(nodeID)
			parentPerm, parentWorkdir := run.Permission, run.Workdir
			if parentNode != nil {
				if strings.TrimSpace(parentNode.Permission) != "" {
					parentPerm = parentNode.Permission
				}
				if strings.TrimSpace(parentNode.Workdir) != "" {
					parentWorkdir = parentNode.Workdir
				}
			}
			childPerm, childWorkdir, childAgent, pe := delegationChildPolicy(c, parentPerm, parentWorkdir)
			if pe != nil {
				node = run.node(nodeID)
				if node != nil {
					node.Status, node.ErrorCode, node.Error = "failed", "invalid_policy", pe.Error()
					node.FinishedAtMS = s.clock().UnixMilli()
				}
				return pe
			}
			childNode := delegationNode{
				ID: cid, ParentID: nodeID, Model: c.Model, Depth: depth + 1, Role: childRole,
				BotName: childBotName, BotID: childBotID, WindowID: childWindowID, Effort: childEffort, ServiceTier: childServiceTier,
				Skills: childSkills, ExpertType: childExpertType, ExpertID: childExpertID, ExpertName: childExpertName,
				Permission: childPerm, Workdir: childWorkdir, Agent: childAgent,
				ContextWindow: childWindow, Prompt: childPrompt, Status: "running",
			}
			run.appendNode(childNode)
			// 刷新当前父节点指针（appendNode 可能扩容切片）。
			node = run.node(nodeID)
			if e := s.executeDelegationNode(ctx, run, cid, nodeID, c.Model, depth+1, childRole, childPrompt, childMsgs, c.Children); e != nil {
				node = run.node(nodeID)
				if node != nil {
					node.Status, node.ErrorCode, node.Error = "failed", "child_failed", e.Error()
					node.FinishedAtMS = s.clock().UnixMilli()
				}
				return e
			}
			node = run.node(nodeID)
			childDone := run.node(cid)
			if childDone != nil && childDone.Output != "" {
				// 父节点按完成顺序收集子节点结果，留待下一兄弟节点通过父级转发。
				forwarded = append(forwarded, delegationMessage{
					Content: childDone.Output, From: cid, To: nodeID,
				})
			}
		}
	}
	node = run.node(nodeID)
	node.Status = "completed"
	node.ErrorCode = ""
	node.Error = ""
	node.FinishedAtMS = s.clock().UnixMilli()
	s.recordDelegationUsage(run, model, nodeID, reply, true, "")
	return nil
}

func (s *delegationService) recordDelegationUsage(run *delegationRun, model, nodeID string, reply delegationModelReply, success bool, errKind string) {
	if s.usage == nil || run == nil {
		return
	}
	src := reply.UsageSource
	if src == "" {
		src = "unknown"
	}
	channel := model
	if i := strings.Index(model, ":"); i > 0 {
		channel = model[:i]
	}
	_, _ = s.usage.record(usageEvent{
		Model: model, Channel: channel, Agent: "delegation:" + run.TaskID, Task: run.TaskID,
		InputTokens: reply.InputTokens, OutputTokens: reply.OutputTokens,
		Success: success, ErrorKind: errKind, UsageSource: src,
	})
	// BATCH10: 派活模型外部调用同步记入统一调用账本（不写 prompt/回复/密钥）。
	nowMS := time.Now().UnixMilli()
	startMS := nowMS
	if node := run.node(nodeID); node != nil && node.StartedAtMS > 0 {
		startMS = node.StartedAtMS
	}
	entry := callLedgerEntry{
		Kind: "model", Provider: channel, Model: model, Agent: "delegation", Task: run.TaskID,
		StartedAtMS: startMS, FinishedAtMS: nowMS, DurationMS: nowMS - startMS,
		Attempts: 1, UpstreamCalled: true, UsageSource: src,
		InputTokens: reply.InputTokens, OutputTokens: reply.OutputTokens,
	}
	if src != "provider" {
		entry.InputTokens, entry.OutputTokens = 0, 0
		if src != "estimated" {
			entry.UsageSource = "unknown"
		}
	}
	if success {
		entry.Status, entry.FinalResult, entry.Success = "success", "success", true
	} else {
		entry.Status, entry.FinalResult = "failed", "failed"
		code := callLedgerErrCode(errKind)
		if code == "" {
			code = "delegation_model_failed"
		}
		entry.ErrorCode = code
	}
	_ = appendCallLedger(filepath.Dir(s.usage.path), entry, 0, 0)
}

func (s *delegationService) status(id string) (delegationRun, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec := s.runs[strings.TrimSpace(id)]; rec != nil {
		return *rec, true
	}
	for i := len(s.order) - 1; i >= 0; i-- {
		if rec := s.runs[s.order[i]]; rec != nil && rec.TaskID == strings.TrimSpace(id) {
			return *rec, true
		}
	}
	return delegationRun{}, false
}

func (s *delegationService) list(limit int) []delegationRun {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []delegationRun{}
	for i := len(s.order) - 1; i >= 0 && len(out) < limit; i-- {
		if rec := s.runs[s.order[i]]; rec != nil {
			out = append(out, *rec)
		}
	}
	return out
}

func (s *delegationService) getConfig() delegationConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *delegationService) setConfig(in delegationConfig) (delegationConfig, error) {
	// 与现有配置合并：未传字段（<=0）沿用当前配置，但 max_depth 允许显式 0 需由 -1 表示未传。
	cur := s.getConfig()
	if in.MaxDepth == -1 {
		in.MaxDepth = cur.MaxDepth
	}
	if in.MaxDepth < 0 || in.MaxDepth > 2 {
		return cur, errWith("invalid_args", "max_depth 必须在 0..2 之间")
	}
	if in.MaxDispatches == 0 {
		in.MaxDispatches = cur.MaxDispatches
	}
	if in.MaxTokens == 0 {
		in.MaxTokens = cur.MaxTokens
	}
	norm, e := in.normalized()
	if e != nil {
		return cur, errWith("invalid_args", e.Error())
	}
	norm.UpdatedAtMS = s.clock().UnixMilli()
	raw, _ := json.Marshal(norm)
	if e := durableAtomicWrite(s.configPath(), raw, 0600); e != nil {
		return cur, errWith("save_failed", "保存派活配置失败")
	}
	s.mu.Lock()
	s.cfg = norm
	s.mu.Unlock()
	return norm, nil
}

// ---------------- ecosystem actions ----------------

func (s *ecosystemService) delegationServiceValue() *delegationService {
	if s.delegation == nil {
		s.delegation = newDelegationService(filepath.Join(filepath.Dir(s.path), "delegation-runs.json"), nil)
	}
	if s.delegation.eco == nil {
		s.delegation.eco = s
	}
	return s.delegation
}

func (s *ecosystemService) actionDelegateTask(raw json.RawMessage) (any, bool, error) {
	var in delegationTaskRequest
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	ds := s.delegationServiceValue()
	run, e := ds.runTask(context.Background(), in)
	if e != nil {
		// 部分节点已成功的失败任务同样保留真实产物，不因后续失败丢弃已完成成果。
		if len(run.Nodes) > 0 {
			_ = s.saveDelegationArtifacts(run)
		}
		return map[string]any{"ok": false, "run": run, "run_id": run.ID, "error": e.Error(), "error_code": run.ErrorCode}, true, e
	}
	_ = s.saveDelegationArtifacts(run)
	return map[string]any{"ok": true, "run": run, "run_id": run.ID, "status": run.Status}, true, nil
}

func (s *ecosystemService) actionDelegationStatus(raw json.RawMessage) (any, bool, error) {
	var in struct {
		RunID  string `json:"run_id"`
		TaskID string `json:"task_id"`
	}
	if e := s.decode(raw, &in); e != nil {
		return nil, true, e
	}
	id := pickID(in.RunID, in.TaskID)
	if id == "" {
		return nil, true, errWith("invalid_args", "run_id 或 task_id 必填")
	}
	run, ok := s.delegationServiceValue().status(id)
	if !ok {
		return nil, true, errWith("run_not_found", "未找到派活任务")
	}
	return map[string]any{"ok": true, "run": run, "run_id": run.ID}, true, nil
}

func (s *ecosystemService) actionListDelegationRuns(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	runs := s.delegationServiceValue().list(in.Limit)
	return map[string]any{"ok": true, "runs": runs, "count": len(runs)}, true, nil
}

func (s *ecosystemService) actionDelegationConfig(raw json.RawMessage) (any, bool, error) {
	var in struct {
		Set           bool  `json:"set"`
		MaxDepth      *int  `json:"max_depth"`
		MaxDispatches int   `json:"max_dispatches"`
		MaxTokens     int64 `json:"max_tokens"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if e := s.decode(raw, &in); e != nil {
			return nil, true, e
		}
	}
	ds := s.delegationServiceValue()
	if in.Set || in.MaxDepth != nil || in.MaxDispatches > 0 || in.MaxTokens > 0 {
		cfg := delegationConfig{MaxDepth: -1, MaxDispatches: in.MaxDispatches, MaxTokens: in.MaxTokens}
		if in.MaxDepth != nil {
			cfg.MaxDepth = *in.MaxDepth
		}
		got, e := ds.setConfig(cfg)
		if e != nil {
			return nil, true, e
		}
		return map[string]any{"ok": true, "config": got}, true, nil
	}
	return map[string]any{"ok": true, "config": ds.getConfig()}, true, nil
}

// sort strings helper used in tests? keep deterministic node ordering helper.
func delegationSortedModels(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
