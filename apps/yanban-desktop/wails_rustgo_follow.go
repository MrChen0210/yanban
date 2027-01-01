package main

// Rust→Go 收尾接线二：follow 推荐生成 + 个性化注入 + 编码指令条件注入。
//
// 背景缺口（此前如实标注未接通）：
//   - follow_recommend_generate 在 UI 桥里写死 available=false，本地模型
//     predict（wails_local_model.go）与 recommendations prompt 组装/清洗
//     （wails_personal_ctx.go）都已存在但没连起来；
//   - personal context 只经 get_personal_context action 可取，从未注入
//     聊天发送主链（send/stream），设置里的人设/称呼/风格/指令/长期记忆
//     对模型不起作用；
//   - builtin packs merged coding directive 只经 /migration/builtin-packs
//     可取，从未注入主对话。
//
// 本文件把三条线接上，语义对齐 Rust task17_ipc::follow_recommend_generate
// 与 task6_ipc::task_system_context、ecosystem::skill_directives：
//
//  1. follow 生成：开关关/轮次不足/模型未下载/引擎未装/超时/清洗不合格/
//     最近被忽略，一律 available=false + 人话 reason，不伪造建议；只有
//     本地模型真 predict 出一句 ≤30 字才 available=true。
//  2. personal 注入：组装走 personalCtxBuild（预算截断记忆优先、人设次之、
//     指令永不截）。共享记忆（sharedMemory）作为 localMemories 并入同一
//     组装，不再单独注一份，避免重复；mem_local=false 时共享记忆不注入。
//     personal 文本含用户数据，必须在脱敏前并入（modelInputMessages），
//     与 ECC 常驻规则（静态文本、脱敏后注入）分工不同。prefs 未接线
//     （nil，单测夹具）或设置读取失败时跳过 personal、保留原共享记忆
//     注入，不让设置文件损坏拖垮聊天（notices 暂无 UI 通道，见报告缺口）。
//  3. coding directive：仅 builtinPacksLooksLikeCodeWork(prompt) 为真时
//     注入 merged directive，不每轮全量（using-superpowers 触发判断
//     也不每轮注入）。与 ECC 常驻规则去重：merged 里的
//     ecc-security-review / ecc-continuous-learning 全文与常驻三条
//     （安全审查/持续学习/研究优先）同源，聊天链一律剔除 ecc-* 全文，
//     ECC 覆盖只走常驻规则及其 ecc_* 开关——用户关掉常驻规则时不许
//     经 directive 后门把全文塞回来。技能政策里被停用的 pack 技能
//     同样剔除；本轮已显式选入的技能（SystemContext 含【技能 id】）
//     不在 directive 里重复。directive 是静态包文本，脱敏后注入
//     （避免脱敏改写包内示例），顺序在 ECC 常驻之后。

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---------- 1. follow_recommend_generate ----------

// followLocalModel 是本地预测模型的最小面（真实现为 localModelManager，
// 经 followManagerAdapter 适配；测试用 fake 注入真跑生成链，不伪造模型）。
type followLocalModel interface {
	syncTier(tier string) error
	warmEngine() error
	predict(prompt string) (string, error)
}

type followManagerAdapter struct{ manager *localModelManager }

func (a followManagerAdapter) syncTier(tier string) error {
	if a.manager == nil {
		return errors.New("本地预测模型未就绪")
	}
	if a.manager.currentTier() == tier {
		return nil
	}
	_, err := a.manager.setTier(tier)
	return err
}

func (a followManagerAdapter) warmEngine() error {
	if a.manager == nil {
		return errors.New("本地预测模型未就绪")
	}
	return a.manager.warmEngine()
}

func (a followManagerAdapter) predict(prompt string) (string, error) {
	if a.manager == nil {
		return "", errors.New("本地预测模型未就绪")
	}
	return a.manager.predict(prompt)
}

// 产品超时对齐 Rust：引擎预热不计入预测预算（30s 上限），预测本身
// 1.5s 预算、2s 外层超时。变量形式仅供测试缩短，生产不改写。
var (
	followWarmTimeout    = 30 * time.Second
	followPredictTimeout = 2 * time.Second
)

type followRecommendInput struct {
	// task_id 在 Wails 链是会话 hex id（window.__yanbanConvId），
	// Rust 链是 u64；两种都收，统一转字符串查会话。
	TaskID         any    `json:"task_id"`
	TaskIDCamel    any    `json:"taskId"`
	ConversationID string `json:"conversation_id"`
	Rounds         []struct {
		Role    string `json:"role"`
		Text    string `json:"text"`
		Content string `json:"content"`
	} `json:"rounds"`
}

func followTaskIDString(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return fmt.Sprintf("%d", int64(t))
	case json.Number:
		return t.String()
	}
	return ""
}

func followReply(enabled, available bool, reason, suggestion string, elapsedMS int64, tier string) map[string]any {
	return map[string]any{
		"ok": true, "enabled": enabled, "available": available,
		"reason": reason, "suggestion": suggestion,
		"elapsed_ms": elapsedMS, "tier": tier,
	}
}

// followRecommendGenerate 对齐 Rust follow_recommend_generate：
// 开关 → 取对话轮次 → 预热 → predict → 清洗 → 忽略抑制。
// 任一步不满足都如实 available=false，不拿模板句冒充预测。
func (s *ecosystemService) followRecommendGenerate(raw json.RawMessage) (any, error) {
	var in followRecommendInput
	if err := s.decode(raw, &in); err != nil {
		return nil, err
	}
	v := settings{}
	if s.prefs != nil {
		s.prefs.mu.Lock()
		read, err := s.prefs.read()
		s.prefs.mu.Unlock()
		if err != nil {
			return followReply(true, false, "设置读取失败，暂不生成推荐", "", 0, "2b"), nil
		}
		v = read
	}
	normalizeSettings(&v)
	tier := v.PersLocalModelTier
	if normalized, err := normalizeLocalModelTier(tier); err == nil {
		tier = normalized
	}
	if v.PersFollowRec != nil && !*v.PersFollowRec {
		return followReply(false, false, "已关闭对话后续推荐", "", 0, tier), nil
	}

	rounds := make([][2]string, 0, len(in.Rounds))
	for _, r := range in.Rounds {
		text := r.Text
		if text == "" {
			text = r.Content
		}
		if (r.Role == "user" || r.Role == "assistant") && strings.TrimSpace(text) != "" {
			rounds = append(rounds, [2]string{r.Role, text})
		}
	}
	if len(rounds) == 0 {
		convID := strings.TrimSpace(in.ConversationID)
		if convID == "" {
			convID = followTaskIDString(in.TaskID)
		}
		if convID == "" {
			convID = followTaskIDString(in.TaskIDCamel)
		}
		if convID == "" {
			return followReply(true, false, "缺少对话标识，无法生成推荐", "", 0, tier), nil
		}
		if s.followChat == nil {
			return followReply(true, false, "对话存储未接通，无法生成推荐", "", 0, tier), nil
		}
		all, err := s.followChat.read()
		if err != nil {
			return followReply(true, false, "对话读取失败，暂不生成推荐", "", 0, tier), nil
		}
		idx := findConversation(all, convID)
		if idx < 0 {
			return followReply(true, false, "对话不存在，无法生成推荐", "", 0, tier), nil
		}
		for _, m := range all[idx].Messages {
			if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Content) != "" {
				rounds = append(rounds, [2]string{m.Role, m.Content})
			}
		}
	}
	if len(rounds) < 2 {
		return followReply(true, false, "对话轮次不足", "", 0, tier), nil
	}
	if s.followModel == nil {
		return followReply(true, false, "本地预测模型未接通，暂不生成推荐", "", 0, tier), nil
	}
	if err := s.followModel.syncTier(tier); err != nil {
		return followReply(true, false, err.Error(), "", 0, tier), nil
	}
	// 预热（引擎首次加载不计入预测预算）；warmEngine 内部已给健康检查
	// 与预热补全设界，这里再加 Rust 的 30s 外层上限。
	warmErr := make(chan error, 1)
	go func() { warmErr <- s.followModel.warmEngine() }()
	select {
	case err := <-warmErr:
		if err != nil {
			// 模型未下载/引擎未装/校验不过都在这里如实报，不伪造。
			return followReply(true, false, err.Error(), "", 0, tier), nil
		}
	case <-time.After(followWarmTimeout):
		return followReply(true, false, "本地推理引擎启动超时", "", 0, tier), nil
	}

	prompt := personalCtxBuildFollowPrompt(rounds)
	started := time.Now()
	type predictResult struct {
		text string
		err  error
	}
	predicted := make(chan predictResult, 1)
	go func() {
		text, err := s.followModel.predict(prompt)
		predicted <- predictResult{text, err}
	}()
	var rawText string
	select {
	case res := <-predicted:
		if res.err != nil {
			return followReply(true, false, res.err.Error(), "",
				time.Since(started).Milliseconds(), tier), nil
		}
		rawText = res.text
	case <-time.After(followPredictTimeout):
		return followReply(true, false, "本地预测超时", "",
			time.Since(started).Milliseconds(), tier), nil
	}
	elapsed := time.Since(started).Milliseconds()

	suggestion, ok := personalCtxSanitizeFollowSuggestion(rawText)
	if !ok {
		return followReply(true, false, "本地预测结果不符合一句≤30字要求，已放弃", "", elapsed, tier), nil
	}
	if store, err := s.personalCtxOpenFollowStore(); err == nil {
		ignored, _ := store.RecentIgnored(5)
		store.Close()
		for _, item := range ignored {
			if item == suggestion {
				return followReply(true, false, "该建议最近已被忽略，暂不重复", "", elapsed, tier), nil
			}
		}
	}
	return followReply(true, true, "", suggestion, elapsed, tier), nil
}

// ---------- 2. personal context 注入聊天主链 ----------

// personalSystemBlock 组装本轮 personal 上下文。handled=true 表示共享
// 记忆已被并入组装（或被 mem_local=false 抑制），调用方不得再单独
// 注入 memoryPromptBlock，避免同一份记忆注两遍。
// prefs 未接线/设置读取失败时 handled=false，调用方走原共享记忆注入。
func (s *chatStore) personalSystemBlock(modelID string) (block string, handled bool) {
	if s == nil || s.prefs == nil {
		return "", false
	}
	s.prefs.mu.Lock()
	v, err := s.prefs.read()
	s.prefs.mu.Unlock()
	if err != nil {
		return "", false
	}
	normalizeSettings(&v)
	localMemories := ""
	if v.MemLocal == nil || *v.MemLocal {
		localMemories = memoryPromptBlock(s.memory)
	}
	// 预算：模型窗口已知时沿用 personal 组装的截断（窗口 - base - 1/4
	// 预留，下限 2000）；窗口未知时 -1 不截断，与 Rust None 一致。
	// contextWindowFor 由装配处注入（模型目录返回的 token 上限），
	// 此处按 1 token≈1 字符的保守上限参与字符预算，不会超过真实窗口。
	budget := -1
	if s.contextWindowFor != nil {
		if window := s.contextWindowFor(modelID); window > 0 {
			budget = personalCtxBudgetForWindow(window)
		}
	}
	// 项目指令：聊天会话当前不带 project_id（chatSelection 无此字段），
	// 项目指令暂不注入（缺口见报告），其余顺序与 Rust 一致。
	ctx := personalCtxBuild(v.PersPersona, v.PersCall, v.PersName, v.PersStyle,
		v.PersInstruction, "", "", v.LongTermMemory, localMemories, budget)
	return strings.TrimSpace(ctx.Text), true
}

// ---------- 3. builtin packs coding directive 条件注入 ----------

const codingDirectiveMarker = "<yanban-coding-workflow>"

// skillPolicyDisabledGlobal 读技能政策全局停用表（directive 自动注入
// 时剔除被停用的 pack 技能；生态未接线/状态读不出时不剔除，
// 与 prepareExecution 读不出状态即报错不同——directive 是增强注入，
// 不因状态文件问题拖垮聊天）。
func (s *ecosystemService) skillPolicyDisabledGlobal(id string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	st, err := s.loadStateLocked()
	s.mu.Unlock()
	if err != nil {
		return false
	}
	return hasString(st.SkillPolicy.Disabled, id) ||
		hasString(st.SkillPolicy.DisabledAgents["global"], id)
}

// codingDirectiveForPrompt 仅代码类请求返回 merged directive；
// 闲聊/科研问答返回空串，不每轮全量注入。
// 去重：ecc-* 全文剔除（ECC 只走常驻规则+开关，见文件头）；
// 已显式选入本轮的技能（existing 含【技能 id】）不重复；
// 技能政策停用的 pack 技能剔除。
func (s *chatStore) codingDirectiveForPrompt(prompt string, existing []chatMessage) string {
	if !builtinPacksLooksLikeCodeWork(prompt) {
		return ""
	}
	for _, m := range existing {
		if strings.Contains(m.Content, codingDirectiveMarker) {
			return "" // 本轮已注入过，不叠加
		}
	}
	enabled := func(id string) bool {
		if strings.HasPrefix(id, "ecc-") {
			return false
		}
		for _, m := range existing {
			if strings.Contains(m.Content, "【技能 "+id+"】") {
				return false
			}
		}
		if s != nil && s.ecosystem != nil && s.ecosystem.skillPolicyDisabledGlobal(id) {
			return false
		}
		return true
	}
	directive := strings.TrimSpace(builtinPacksCodingDirectiveForPrompt(prompt, enabled))
	// 全部 pack 技能被停用时只剩空壳标签，不注入空指令。
	if !strings.Contains(directive, "【") {
		return ""
	}
	return directive
}

// injectCodingDirective 把条件 directive 作为 system 消息插到
// ECC 常驻规则之后、其余消息之前（脱敏后调用，静态文本不脱敏）。
// 非代码请求原样返回，不改动调用方切片。
func (s *chatStore) injectCodingDirective(prompt string, messages []chatMessage) []chatMessage {
	directive := s.codingDirectiveForPrompt(prompt, messages)
	if directive == "" {
		return messages
	}
	at := 0
	if len(messages) > 0 && messages[0].Role == "system" &&
		strings.Contains(messages[0].Content, eccRuleMarker) {
		at = 1
	}
	out := make([]chatMessage, 0, len(messages)+1)
	out = append(out, messages[:at]...)
	out = append(out, chatMessage{Role: "system", Content: directive})
	return append(out, messages[at:]...)
}
