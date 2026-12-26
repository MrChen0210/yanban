package main

// ECC 内置规则常驻生效（主人定版：直接改成内置自动生效，不用召唤）。
//
// 来源：MrChen0210/ECC fork（上游 affaan-m/ECC，MIT，fork HEAD
// c5e112a54968f9e3dab7f31034306585a39cf1db，2026-12-26 核查）。
// 取三条、按研伴场景改写为中文常驻规则，不整包搬运技能文件：
//   - 安全审查：rules/common/security.md + skills/security-review
//     + skills/security-scan（AgentShield 配置扫描思路）
//   - 持续学习：skills/continuous-learning-v2（instinct 本能记忆；
//     v1 已被上游标注 deprecated，不取）
//   - 研究优先：skills/search-first（先查现成方案再动手）
//
// 生效方式：每次智能体模型请求（主对话 send/stream、助理 API 直聊、
// 专家/专家团任务组装）在发送前由后端注入 system 规则，不依赖用户
// 召唤技能、不依赖前端拼提示词。默认全部开启；设置 → 智能体里可逐条
// 关闭（preferences.json 的 ecc_* 字段，缺字段 = 开启，兼容旧存档）。
// 规则文本不含任何用户数据，注入在脱敏之后、模型调用之前，
// 不落盘到会话历史（历史只存用户与助理原文）。

import "strings"

// eccRuleMarker 注入去重标记：同一请求链重复注入时只保留一份。
const eccRuleMarker = "【研伴内置规则 · ECC】"

const eccSecurityRule = `1. 安全审查（常驻）：涉及认证授权、用户输入、文件上传、API 接口、密钥凭据、支付或敏感数据时，先按安全清单自查再交付：密钥绝不硬编码、不进日志与错误信息（走环境变量/密钥库，疑似泄露立即轮换）；所有外部输入在系统边界校验（白名单、限长、限类型，文件按内容而非扩展名判定）；查询一律参数化，防注入；用户内容输出转义防 XSS；状态变更接口防 CSRF 并校验授权；接口限流；错误信息不泄内部细节。发现严重安全问题先停下修复并扫同类问题，再继续原任务。改智能体/插件/MCP 配置时同样审查：过宽权限、硬编码密钥、自动执行与提示注入面。`

const eccLearningRule = `2. 持续学习（常驻）：从每次任务里提炼可复用的小经验（本能 instinct）——一个触发条件、一个动作、附证据与把握程度；用户纠正、报错解决、绕行办法、调试手法、项目约定都值得记，一次性笔误与临时故障不记。经验按作用域分开：项目专属约定只在该项目用，通用做法（先校验输入、先查后改等）才全局适用，避免跨项目串味；同一经验在多处重复验证后才提高把握、晋升为通用规则，被用户纠正就下调或废弃。只沉淀模式本身，不把对话原文、密钥或隐私写进经验。能落到研伴记忆/项目文档时写到对应位置并标注来源，不静默覆盖已有事实，冲突时标待确认。`

const eccResearchRule = `3. 研究优先（常驻）：动手写新功能、新工具或加依赖前，先查现成方案再决定自研：先查本仓库已有实现与测试，再查包注册表、MCP/技能目录、GitHub 上维护中的开源实现与官方文档；查之前先确认各搜索渠道可用，渠道不可用就如实说明跳过了哪条，不许把「没查到」说成「不存在」。按功能契合、维护状态、社区、文档、许可、依赖体积评估候选：完全契合且许可合适就直接采用，部分契合就薄封装扩展，多弱候选可组合，确实没有合适的才自研且要说明查过什么。避免重复造轮子，也避免为小功能引入重型依赖或过度封装。`

// eccEnabled 读三条规则的开关。prefs 为 nil（未接线）或存档缺字段时
// 全部默认开启——内置自动生效是默认态，关闭必须是用户显式选择。
// 存档损坏时同样默认开启（规则注入不因设置文件坏掉而静默失效；
// 设置页本身会如实报存储不可用）。
func eccEnabled(prefs *preferences) (security, learning, research bool) {
	security, learning, research = true, true, true
	if prefs == nil {
		return
	}
	prefs.mu.Lock()
	v, e := prefs.read()
	prefs.mu.Unlock()
	if e != nil {
		return
	}
	if v.ECCSecurity != nil {
		security = *v.ECCSecurity
	}
	if v.ECCLearning != nil {
		learning = *v.ECCLearning
	}
	if v.ECCResearch != nil {
		research = *v.ECCResearch
	}
	return
}

// eccRuleText 组装当前开启的规则文本；全关时返回空串。
func eccRuleText(prefs *preferences) string {
	security, learning, research := eccEnabled(prefs)
	var parts []string
	if security {
		parts = append(parts, eccSecurityRule)
	}
	if learning {
		parts = append(parts, eccLearningRule)
	}
	if research {
		parts = append(parts, eccResearchRule)
	}
	if len(parts) == 0 {
		return ""
	}
	return eccRuleMarker + "以下规则常驻生效，无需用户召唤；与用户当次明确指令冲突时以用户指令为准，但安全审查的底线（密钥、注入、授权）不让步。\n" +
		strings.Join(parts, "\n")
}

// injectECCRules 把常驻规则作为 system 消息前置到发给模型的消息列表。
// 已注入过（首条 system 含标记）或三条全关时原样返回，不重复注入、
// 不改动调用方的切片。
func injectECCRules(prefs *preferences, messages []chatMessage) []chatMessage {
	text := eccRuleText(prefs)
	if text == "" {
		return messages
	}
	if len(messages) > 0 && messages[0].Role == "system" &&
		strings.Contains(messages[0].Content, eccRuleMarker) {
		return messages
	}
	out := make([]chatMessage, 0, len(messages)+1)
	out = append(out, chatMessage{"system", text})
	return append(out, messages...)
}

// eccPromptPrefix 给专家/专家团任务提示词加常驻规则前缀（任务文本
// 交给总控/智能体执行，规则随任务走）。全关时返回空串。
func eccPromptPrefix(prefs *preferences) string {
	text := eccRuleText(prefs)
	if text == "" {
		return ""
	}
	return text + "\n\n"
}
