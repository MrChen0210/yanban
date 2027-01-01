package main

// BATCH14: 小程序任务桌面执行端。
// 复用既有云函数领取入口 mtask_poll（claimTasks）、回写 mtask_update、下载 mtask_file_download，
// 复用桌面既有 chatStore.performSendWithModel（强制脱敏/用量/落盘）、ecosystemService 专家/技能/连接器、
// scheduleStore cron 校验/落盘、voiceService.Transcribe ASR 契约。不新建独立模型/定时/脱敏实现。

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	miniTaskWorkspaceMaxBytes   = 4 * 1024 * 1024 // 与服务端 mtask_file_download 上限一致
	miniTaskMaxAttachments      = 20
	miniTaskMaxContextRunes     = 12000
	miniTaskMaxScheduleRunes    = 12000
	miniTaskMaxResultChars      = 15000
	miniTaskDefaultExecTimeout  = 5 * time.Minute
	miniTaskConnectorScopeLimit = 100
	// BATCH15: 大附件临时直链下载通道（云存储清单 size 上限 500MB；禁止回退任意 URL）。
	miniTaskLinkMaxBytes     = 500 * 1024 * 1024
	miniTaskLinkMaxRedirects = 3
)

type miniTaskExecutor struct {
	workspaceRoot  string
	chat           *chatStore
	eco            *ecosystemService
	schedule       *scheduleStore
	voice          *voiceService
	now            func() time.Time
	execTimeout    time.Duration
	linkHTTPClient *http.Client
}

func (e *miniTaskExecutor) clock() time.Time {
	if e != nil && e.now != nil {
		return e.now()
	}
	return time.Now()
}

func (e *miniTaskExecutor) timeout() time.Duration {
	if e != nil && e.execTimeout > 0 {
		return e.execTimeout
	}
	return miniTaskDefaultExecTimeout
}

type miniTaskEffectiveInputs struct {
	Prompt       string
	Experts      []string
	Skills       []string
	Connectors   []string
	Attachments  []miniTaskAttachment
	Record       *miniTaskRecord
	Schedule     *miniTaskSchedule
	UsedFallback []string
}

func miniTaskTrimList(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

var miniTaskTagRe = regexp.MustCompile(`【(专家|技能|连接器|附件|录音|定时)】`)
var miniTaskListSepRe = regexp.MustCompile(`[、,，;；|]+`)
var miniTaskDigitRe = regexp.MustCompile(`\d+`)

// parseMiniTaskFirstLineTags 只解析 content 首行以【专家】等标记开头的兜底标签。
// 新字段非空时以新字段为准（不重复采用）；标签行会从文本指令中剥离，避免模型把选择标签当正文。
func parseMiniTaskFirstLineTags(content string) (tags map[string][]string, recordSeconds *int64, scheduleCron string, remaining string, found bool) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	line := normalized
	rest := ""
	if idx := strings.IndexByte(normalized, '\n'); idx >= 0 {
		line = normalized[:idx]
		rest = normalized[idx+1:]
	}
	trimmedLine := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmedLine, "【") {
		return nil, nil, "", content, false
	}
	matches := miniTaskTagRe.FindAllStringSubmatchIndex(trimmedLine, -1)
	if len(matches) == 0 {
		return nil, nil, "", content, false
	}
	tags = map[string][]string{}
	found = true
	for i, m := range matches {
		kind := trimmedLine[m[2]:m[3]]
		start := m[1]
		end := len(trimmedLine)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		value := strings.TrimSpace(trimmedLine[start:end])
		value = strings.Trim(value, " \t、,，;；|:")
		if value == "" {
			continue
		}
		switch kind {
		case "专家", "技能", "连接器", "附件":
			for _, part := range miniTaskListSepRe.Split(value, -1) {
				part = strings.TrimSpace(part)
				if part != "" {
					tags[kind] = append(tags[kind], part)
				}
			}
		case "录音":
			if num := miniTaskDigitRe.FindString(value); num != "" {
				if n, err := strconv.ParseInt(num, 10, 64); err == nil && n >= 0 && n <= 86400 {
					recordSeconds = &n
				}
			}
		case "定时":
			scheduleCron = strings.TrimSpace(value)
		}
	}
	remaining = strings.TrimSpace(rest)
	return tags, recordSeconds, scheduleCron, remaining, true
}

func effectiveMiniTaskInputs(task miniTaskSummary) miniTaskEffectiveInputs {
	tags, recordSeconds, scheduleCron, remaining, found := parseMiniTaskFirstLineTags(task.Content)
	eff := miniTaskEffectiveInputs{
		Prompt:      task.Content,
		Experts:     miniTaskTrimList(task.Experts),
		Skills:      miniTaskTrimList(task.Skills),
		Connectors:  miniTaskTrimList(task.Connectors),
		Attachments: append([]miniTaskAttachment{}, task.Attachments...),
		Record:      task.Record,
		Schedule:    task.Schedule,
	}
	if found {
		eff.Prompt = remaining
	}
	if len(eff.Experts) == 0 && len(tags["专家"]) > 0 {
		eff.Experts = miniTaskTrimList(tags["专家"])
		eff.UsedFallback = append(eff.UsedFallback, "experts")
	}
	if len(eff.Skills) == 0 && len(tags["技能"]) > 0 {
		eff.Skills = miniTaskTrimList(tags["技能"])
		eff.UsedFallback = append(eff.UsedFallback, "skills")
	}
	if len(eff.Connectors) == 0 && len(tags["连接器"]) > 0 {
		eff.Connectors = miniTaskTrimList(tags["连接器"])
		eff.UsedFallback = append(eff.UsedFallback, "connectors")
	}
	if len(eff.Attachments) == 0 && len(tags["附件"]) > 0 {
		for _, name := range tags["附件"] {
			eff.Attachments = append(eff.Attachments, miniTaskAttachment{Name: strings.TrimSpace(name), Kind: "file"})
		}
		eff.UsedFallback = append(eff.UsedFallback, "attachments")
	}
	if eff.Record == nil && recordSeconds != nil {
		eff.Record = &miniTaskRecord{Seconds: *recordSeconds}
		eff.UsedFallback = append(eff.UsedFallback, "record")
	}
	if eff.Schedule == nil && strings.TrimSpace(scheduleCron) != "" {
		eff.Schedule = &miniTaskSchedule{Cron: strings.TrimSpace(scheduleCron), Enabled: true}
		eff.UsedFallback = append(eff.UsedFallback, "schedule")
	}
	if strings.TrimSpace(eff.Prompt) == "" {
		eff.Prompt = task.Title
	}
	return eff
}

func miniTaskAddStep(steps *[]map[string]any, label, status, detail string) {
	if len(*steps) >= 50 {
		return
	}
	label = limitRunes(strings.TrimSpace(label), 120)
	if label == "" {
		return
	}
	detail = limitRunes(strings.TrimSpace(detail), 500)
	*steps = append(*steps, map[string]any{"label": label, "status": status, "detail": detail})
}

func (e *miniTaskExecutor) updateCloud(ctx context.Context, token string, cloud miniTaskService, payload map[string]any) (miniTaskSummary, error) {
	if cloud == nil {
		return miniTaskSummary{}, errors.New("mobile task service unavailable")
	}
	return cloud.updateTask(ctx, token, payload)
}

func (e *miniTaskExecutor) failTask(ctx context.Context, token string, cloud miniTaskService, taskID, reason string, steps []map[string]any, adopted map[string]any) (miniTaskSummary, error) {
	nowMS := e.clock().UnixMilli()
	if adopted == nil {
		adopted = map[string]any{}
	}
	adopted["applied_at_ms"] = nowMS
	adopted["failed_at_ms"] = nowMS
	errs, _ := adopted["errors"].([]string)
	if strings.TrimSpace(reason) != "" {
		errs = append(errs, limitRunes(reason, 300))
	}
	adopted["errors"] = errs
	miniTaskAddStep(&steps, "任务失败", "failed", reason)
	payload := map[string]any{
		"task_id": taskID, "status": "failed", "result": limitRunes("任务执行失败："+reason, miniTaskMaxResultChars),
		"steps": steps, "adopted": adopted,
		"events": []map[string]any{{"type": "failed", "at_ms": nowMS, "detail": limitRunes(reason, 500)}},
	}
	updated, err := e.updateCloud(ctx, token, cloud, payload)
	if err != nil {
		return miniTaskSummary{ID: taskID, Status: "failed", Result: "任务执行失败：" + reason}, err
	}
	return updated, nil
}

func (e *miniTaskExecutor) claimAndExecute(ctx context.Context, token string, cloud miniTaskService, device string) (map[string]any, error) {
	if cloud == nil {
		return nil, errors.New("mobile task service unavailable")
	}
	claimed, err := cloud.claimTasks(ctx, token, device)
	if err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(claimed.Items))
	for _, task := range claimed.Items {
		taskCtx, cancel := context.WithTimeout(ctx, e.timeout())
		updated, execErr := e.executeTask(taskCtx, token, cloud, task)
		cancel()
		row := map[string]any{
			"task_id": task.ID, "status": updated.Status, "result": updated.Result,
		}
		if execErr != nil {
			row["error"] = execErr.Error()
			if row["status"] == "" {
				row["status"] = "failed"
			}
		}
		results = append(results, row)
	}
	return map[string]any{"claimed": len(claimed.Items), "tasks": results}, nil
}

func (e *miniTaskExecutor) executeTask(ctx context.Context, token string, cloud miniTaskService, task miniTaskSummary) (miniTaskSummary, error) {
	nowMS := e.clock().UnixMilli()
	taskID := strings.TrimSpace(task.ID)
	adopted := map[string]any{
		"task_id":              taskID,
		"model_requested":      strings.TrimSpace(task.Model),
		"model":                "",
		"thinking_requested":   strings.ToLower(strings.TrimSpace(task.Thinking)),
		"thinking_applied":     "",
		"permission_requested": strings.TrimSpace(task.Permission),
		"permission":           "",
		"permission_applied":   "",
		"privacy_redaction":    "forced_on",
		"experts":              []map[string]any{},
		"skills":               []map[string]any{},
		"connectors":           []map[string]any{},
		"attachments":          []map[string]any{},
		"record":               nil,
		"schedule":             nil,
		"errors":               []string{},
		"notes":                []string{},
		"tag_fallback_used":    []string{},
		"applied_at_ms":        nowMS,
	}
	steps := []map[string]any{}
	errorsList := []string{}
	addError := func(msg string) {
		msg = limitRunes(strings.TrimSpace(msg), 500)
		if msg != "" {
			errorsList = append(errorsList, msg)
		}
	}
	words := []string{}
	addNote := func(msg string) {
		msg = limitRunes(strings.TrimSpace(msg), 500)
		if msg != "" {
			words = append(words, msg)
		}
	}
	flushMeta := func() {
		adopted["experts"] = adopted["experts"]
		adopted["errors"] = append([]string{}, errorsList...)
		adopted["notes"] = append([]string{}, words...)
	}
	if taskID == "" || len(taskID) > 64 || strings.ContainsAny(taskID, `/\`) || strings.Contains(taskID, "..") || strings.IndexFunc(taskID, unicode.IsControl) >= 0 {
		// 无合法 task_id 无法安全落盘/回写，直接返回错误（不调用模型）。
		return miniTaskSummary{ID: taskID, Status: "failed", Result: "任务编号不合法"}, errors.New("invalid task id")
	}
	if e == nil || e.chat == nil {
		return miniTaskSummary{ID: taskID, Status: "failed", Result: "桌面聊天执行器不可用"}, errors.New("chat unavailable")
	}
	if e.eco == nil {
		return miniTaskSummary{ID: taskID, Status: "failed", Result: "生态选择执行器不可用"}, errors.New("ecosystem unavailable")
	}
	eff := effectiveMiniTaskInputs(task)
	adopted["tag_fallback_used"] = append([]string{}, eff.UsedFallback...)
	if len(eff.UsedFallback) > 0 {
		addNote("使用 content 首行旧客户端标签兜底：" + strings.Join(eff.UsedFallback, "、"))
	}

	// 1) 权限：任务级优先于全局设置；三档 allow_all/ask/readonly（兼容旧值 auto/session/full_access/supervised 等）。
	//    只读/ask/allow_all 均不关闭强制隐私脱敏。未设置时取全局权限（默认 allow_all）。
	requestedPerm := strings.TrimSpace(task.Permission)
	perm := permAllowAll
	permSource := "global_default"
	if requestedPerm == "" {
		perm, permSource = e.eco.globalPermission()
	} else if n, ok := normalizePermission(requestedPerm); ok {
		perm, permSource = n, "task"
	} else {
		perm = permReadonly // 非法值 fail-closed，后续直接失败
		permSource = "task_invalid"
		addError("permission 不合法：" + task.Permission + "（仅支持 allow_all / ask / readonly）")
	}
	permApplied := requestedPerm
	if permApplied == "" {
		permApplied = perm
	}
	adopted["permission"] = perm
	adopted["permission_mode"] = perm
	adopted["permission_source"] = permSource
	adopted["permission_applied"] = permApplied
	adopted["privacy_redaction"] = "forced_on"

	// 2) 模型 + 思考等级：模型必须真实可解析；thinking 只对兼容接口按任务克隆并真正写入 reasoning_effort。
	modelID, baseModel, modelErr := e.resolveMiniTaskModel(ctx, task.Model)
	if modelErr != nil {
		addError("模型选择失败：" + modelErr.Error())
	} else {
		adopted["model"] = modelID
	}
	execModel := baseModel
	thinkingApplied := ""
	thinkingRequested := strings.TrimSpace(task.Thinking)
	if modelErr == nil && thinkingRequested != "" {
		// BATCH16: 按模型真实能力/厂商协议映射思考等级并真传参；不支持或非法明确失败，不假装生效。
		if _, ok := normalizeEffortRequest(thinkingRequested); !ok {
			addError("thinking 不合法：" + thinkingRequested + "（仅支持 auto / none / minimal / low / medium / high / xhigh / max）")
		} else if appliedModel, info, effErr := applyEffortToModel(modelID, baseModel, thinkingRequested); effErr != nil {
			addError("thinking 无法应用：" + effErr.Error())
		} else if info.Ignored || !info.Supported || info.Applied == "" {
			adopted["thinking_supported"] = false
			adopted["thinking_source"] = info.Source
			adopted["thinking_note"] = info.Note
			addError("thinking 无法应用于模型通道 " + modelID + "：" + info.Note)
		} else {
			execModel = appliedModel
			thinkingApplied = info.Applied
			adopted["thinking_applied"] = info.Applied
			adopted["thinking_supported"] = true
			adopted["thinking_source"] = info.Source
			if info.Note != "" {
				adopted["thinking_note"] = info.Note
			}
			if info.MappedFrom != "" {
				adopted["thinking_mapped_from"] = info.MappedFrom
			}
		}
	}
	if thinkingRequested != "" && thinkingApplied == "" && modelErr == nil {
		adopted["thinking_applied"] = ""
	}
	if modelErr == nil {
		if st := normalizeServiceTierRequest(task.ServiceTier); st != "" {
			tiered := applyServiceTierToModel(execModel, st)
			adopted["service_tier"] = st
			adopted["service_tier_supported"] = tiered != execModel
			execModel = tiered
		}
	}

	// 3) 专家/专家团解析（内置/自定义/缓存，按名称或 ID，重名/未知明确失败）。
	expertEntries, extraExpertContext, expertErr := e.resolveMiniTaskExperts(eff.Experts)
	adopted["experts"] = expertEntries
	if expertErr != nil {
		addError("专家选择失败：" + expertErr.Error())
	}

	// 4) 技能解析（已安装/文件系统技能名称或 ID）。
	skillEntries, skillIDs, skillErr := e.resolveMiniTaskSkills(eff.Skills)
	adopted["skills"] = skillEntries
	if skillErr != nil {
		addError("技能选择失败：" + skillErr.Error())
	}

	// 5) 连接器解析（名称或 ID）；选中项记录授权状态；待授权不假成功但保留任务级白名单。
	connEntries, connIDs, connViews, connErr := e.resolveMiniTaskConnectors(eff.Connectors)
	adopted["connectors"] = connEntries
	if connErr != nil {
		addError("连接器选择失败：" + connErr.Error())
	}
	for _, ce := range connEntries {
		if ce["applied"] != true && ce["status"] == "pending_authorization" {
			if next, _ := ce["next_step"].(string); next != "" {
				addError("连接器 " + ce["name"].(string) + " 待授权：" + next)
			}
		}
	}

	// 6) 定时预校验：cron 非法立即明确失败，不下载文件不调用模型。
	scheduleRequested := eff.Schedule != nil && eff.Schedule.Enabled
	if scheduleRequested {
		if strings.TrimSpace(eff.Schedule.Cron) == "" {
			addError("定时任务 cron 不能为空")
		} else if err := scheduleValidate(scheduledTask{Name: task.Title, Prompt: eff.Prompt, Kind: "cron", CronExpr: strings.TrimSpace(eff.Schedule.Cron), Enabled: true}); err != nil {
			addError("定时任务 cron 不合法：" + err.Error())
			adopted["schedule"] = map[string]any{"cron": eff.Schedule.Cron, "enabled": true, "status": "invalid", "error": err.Error()}
		}
	}

	// 7) 生态上下文（技能正文 + 专家/团设定 + 连接器工具提示 + 权限说明）+ 任务作用域连接器白名单。
	var systemParts []string
	if len(errorsList) == 0 {
		sel := ecosystemSelection{ExpertID: "general", SkillIDs: skillIDs, ConnectorIDs: connIDs, LibraryItemIDs: []string{}}
		// 显式空切片：避免继承桌面全局默认选择污染任务。
		if sel.SkillIDs == nil {
			sel.SkillIDs = []string{}
		}
		if sel.ConnectorIDs == nil {
			sel.ConnectorIDs = []string{}
		}
		prep, prepErr := e.eco.prepareExecutionScoped(sel, eff.Prompt, "")
		if prepErr != nil {
			addError("生态选择准备失败：" + prepErr.Error())
			// 标记具体技能采用失败原因
			for _, se := range skillEntries {
				if se["applied"] == true {
					se["applied"] = false
					se["reason"] = prepErr.Error()
				}
			}
			adopted["skills"] = skillEntries
		} else {
			appliedSkillSet := map[string]bool{}
			for _, id := range stringSliceFromAny(prep.Applied["skills"]) {
				appliedSkillSet[id] = true
			}
			for _, se := range skillEntries {
				id, _ := se["skill_id"].(string)
				if !appliedSkillSet[id] {
					se["applied"] = false
					if _, ok := se["reason"]; !ok {
						se["reason"] = "技能未被本次任务实际启用"
					}
				}
			}
			adopted["skills"] = skillEntries
			if prep.SystemContext != "" {
				systemParts = append(systemParts, prep.SystemContext)
			}
		}
		if err := e.eco.setMiniTaskConnectorScope(taskID, connIDs, perm); err != nil {
			addError("连接器任务作用域保存失败：" + err.Error())
		}
		if extraExpertContext != "" {
			systemParts = append(systemParts, extraExpertContext)
		}
		if len(connViews) > 0 {
			var b strings.Builder
			b.WriteString("【本次任务可用连接器】仅以下选中的连接器工具在任务作用域内开放；未选中的连接器工具不可调用。")
			for _, cv := range connViews {
				toolNames := make([]string, 0, len(cv.Tools))
				for _, t := range cv.Tools {
					toolNames = append(toolNames, t.Name)
				}
				b.WriteString("\n- " + cv.Name + "（id=" + cv.ID + "，授权状态=" + cv.AuthorizationStatus + "）：" + strings.Join(toolNames, "、"))
			}
			systemParts = append(systemParts, b.String())
		}
	} else {
		adopted["errors"] = append([]string{}, errorsList...)
		adopted["notes"] = append([]string{}, words...)
		// 未知选择时仍记录任务级空授权作用域，保证任何误调用都被拒绝，不借旧全局策略绕过。
		if err := e.eco.setMiniTaskConnectorScope(taskID, connIDs, perm); err != nil {
			addError("连接器任务作用域保存失败：" + err.Error())
		}
		flushMeta()
		return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
	}

	// 8) 附件/录音下载到任务工作区 + 可选 ASR。
	wsDir, wsErr := e.taskWorkspace(taskID)
	if wsErr != nil {
		addError("任务工作区不可用：" + wsErr.Error())
	}
	attachmentContext, notes, fileErrs := e.processMiniTaskFiles(ctx, token, cloud, taskID, wsDir, eff, adopted)
	for _, n := range notes {
		addNote(n)
	}
	for _, fe := range fileErrs {
		addError(fe)
	}

	// 9) 定时任务：enabled=true 建桌面定时任务而非立即执行；enabled=false 或无 schedule 立即执行。
	if eff.Schedule != nil && eff.Schedule.Enabled {
		flushMeta()
		adopted["notes"] = append([]string{}, words...)
		adopted["errors"] = append([]string{}, errorsList...)
		if len(errorsList) > 0 {
			return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
		}
		if e.schedule == nil {
			addError("桌面定时任务存储不可用")
			adopted["schedule"] = map[string]any{"cron": eff.Schedule.Cron, "enabled": true, "status": "failed", "error": "桌面定时任务存储不可用"}
			flushMeta()
			return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
		}
		schedPromptParts := []string{}
		if extraExpertContext != "" {
			schedPromptParts = append(schedPromptParts, extraExpertContext)
		}
		if attachmentContext != "" {
			schedPromptParts = append(schedPromptParts, attachmentContext)
		}
		if len(systemParts) > 0 {
			schedPromptParts = append(schedPromptParts, strings.Join(systemParts, "\n\n"))
		}
		if len(words) > 0 {
			schedPromptParts = append(schedPromptParts, "【执行说明】\n- "+strings.Join(words, "\n- "))
		}
		schedPromptParts = append(schedPromptParts, "【任务正文】\n"+eff.Prompt)
		schedPrompt := limitRunes(strings.Join(schedPromptParts, "\n\n"), miniTaskMaxScheduleRunes)
		created, serr := e.schedule.createCronTask(task.Title, schedPrompt, eff.Schedule.Cron, true)
		if serr != nil {
			addError("创建桌面定时任务失败：" + serr.Error())
			adopted["schedule"] = map[string]any{"cron": eff.Schedule.Cron, "enabled": true, "status": "failed", "error": serr.Error()}
			flushMeta()
			return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
		}
		adopted["schedule"] = map[string]any{
			"cron": eff.Schedule.Cron, "enabled": true, "status": "scheduled",
			"schedule_id": created.ID, "next_run_at_ms": created.NextRun, "next_run_iso": created.NextRunISO, "timezone": created.Timezone,
		}
		miniTaskAddStep(&steps, "创建桌面定时任务", "done", fmt.Sprintf("cron=%s，下次运行 %s（%s）；未立即执行模型", eff.Schedule.Cron, created.NextRunISO, created.Timezone))
		miniTaskAddStep(&steps, "采用专家/技能/连接器", "done", summarizeAdoptedSelections(expertEntries, skillEntries, connEntries))
		flushMeta()
		adopted["applied_at_ms"] = nowMS
		result := fmt.Sprintf("已创建桌面定时任务，未立即执行：cron=%s，下次运行 %s（id=%s）", eff.Schedule.Cron, created.NextRunISO, created.ID)
		if len(words) > 0 {
			result += "\n说明：" + strings.Join(words, "；")
		}
		payload := map[string]any{
			"task_id": taskID, "status": "scheduled", "result": limitRunes(result, miniTaskMaxResultChars),
			"steps": steps, "adopted": adopted,
			"events": []map[string]any{{"type": "scheduled", "at_ms": nowMS, "detail": "已创建桌面定时任务"}},
		}
		updated, uerr := e.updateCloud(ctx, token, cloud, payload)
		if uerr != nil {
			return miniTaskSummary{ID: taskID, Status: "scheduled", Result: result, Adopted: adopted}, uerr
		}
		return updated, nil
	}
	if eff.Schedule != nil && !eff.Schedule.Enabled {
		adopted["schedule"] = map[string]any{"cron": eff.Schedule.Cron, "enabled": false, "status": "disabled", "note": "定时未启用，按立即执行处理"}
		addNote("定时未启用（enabled=false），已按立即执行处理")
	} else {
		adopted["schedule"] = nil
	}
	if len(errorsList) > 0 {
		flushMeta()
		return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
	}

	// 10) 组装系统上下文。隐私脱敏在 chatStore.performSendWithModel 中强制开启，任何 permission 都不能关闭。
	permText := map[string]string{
		"readonly":  "readonly（只读）：仅允许只读连接器工具，禁止写入类连接器调用、文件写入与命令执行",
		"ask":       "ask（操作前确认）：读类工具直接放行，写入类连接器/文件/命令工具需主人确认（挂起 waiting_approval，批准后才执行，拒绝或超时不执行）",
		"allow_all": "allow_all（全部允许）：读类与写类工具直接执行（仍受隐私脱敏强制约束）",
	}[perm]
	if permText == "" {
		permText = "readonly（只读，权限值非法按只读处理）"
	}
	systemParts = append(systemParts, "【任务权限】"+permText)
	systemParts = append(systemParts, "【隐私保护】外发模型/连接器前强制脱敏开启，不可通过 permission 或任务参数关闭。")
	if attachmentContext != "" {
		systemParts = append(systemParts, attachmentContext)
	}
	if len(words) > 0 {
		systemParts = append(systemParts, "【执行说明】\n- "+strings.Join(words, "\n- "))
	}
	systemContext := limitRunes(strings.Join(systemParts, "\n\n"), miniTaskMaxContextRunes)

	miniTaskAddStep(&steps, "采用模型/思考/权限", "done", fmt.Sprintf("模型=%s；思考=%s；权限=%s；隐私脱敏=强制开启", modelID, thinkingOrNone(thinkingApplied, thinkingRequested), perm))
	miniTaskAddStep(&steps, "采用专家/技能/连接器", "done", summarizeAdoptedSelections(expertEntries, skillEntries, connEntries))
	attachStepDetail := summarizeAttachments(adopted)
	miniTaskAddStep(&steps, "处理附件/录音", "done", attachStepDetail)
	flushMeta()
	adopted["applied_at_ms"] = e.clock().UnixMilli()

	// 11) 执行前先回写 running + 实际采用选择 + steps，手机详情页执行中即可回显。
	miniTaskAddStep(&steps, "执行模型", "running", "模型 "+modelID)
	payloadRunning := map[string]any{
		"task_id": taskID, "status": "running", "result": "", "steps": steps, "adopted": adopted,
		"events": []map[string]any{{"type": "adopted", "at_ms": adopted["applied_at_ms"], "detail": "已采用任务选择"}},
	}
	writebackErr := error(nil)
	if _, uerr := e.updateCloud(ctx, token, cloud, payloadRunning); uerr != nil {
		writebackErr = uerr
	}

	// 12) 真实模型执行（经 chatStore：强制脱敏、用量账本、会话落盘、取消传播全部复用）。
	conv, cerr := e.chat.createConversation()
	if cerr != nil {
		addError("创建会话失败：" + cerr.Error())
		flushMeta()
		return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
	}
	q := chatRequest{
		Action: "send", ID: conv.ID, Model: modelID, Text: eff.Prompt,
		SystemContext: systemContext, Task: "mini:" + limitRunes(taskID, 80),
	}
	_, sendErr := e.chat.performSendWithModel(ctx, q, execModel)
	if sendErr != nil {
		addError("模型执行失败：" + sendErr.Error())
		flushMeta()
		// 更新最后一步为 failed
		if len(steps) > 0 {
			steps[len(steps)-1]["status"] = "failed"
			steps[len(steps)-1]["detail"] = "模型执行失败：" + sendErr.Error()
		}
		return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
	}
	// 读取刚写入的会话回复。
	allConv, rdErr := e.chat.read()
	reply := ""
	if rdErr == nil {
		for _, c := range allConv {
			if c.ID == conv.ID && len(c.Messages) > 0 {
				reply = c.Messages[len(c.Messages)-1].Content
			}
		}
	}
	if strings.TrimSpace(reply) == "" {
		addError("模型未返回有效回复")
		flushMeta()
		return e.failTask(ctx, token, cloud, taskID, strings.Join(errorsList, "；"), steps, adopted)
	}
	if len(steps) > 0 {
		steps[len(steps)-1]["status"] = "done"
		steps[len(steps)-1]["detail"] = "模型 " + modelID + " 执行完成"
	}
	result := reply
	if len(words) > 0 {
		result += "\n\n【执行说明】\n- " + strings.Join(words, "\n- ")
	}
	result = limitRunes(result, miniTaskMaxResultChars)
	miniTaskAddStep(&steps, "回写结果", "done", "已回写手机任务详情")
	flushMeta()
	adopted["finished_at_ms"] = e.clock().UnixMilli()
	adopted["reply_chars"] = len([]rune(reply))
	payloadDone := map[string]any{
		"task_id": taskID, "status": "done", "result": result, "steps": steps, "adopted": adopted,
		"events": []map[string]any{{"type": "completed", "at_ms": adopted["finished_at_ms"], "detail": "任务完成"}},
	}
	updated, uerr := e.updateCloud(ctx, token, cloud, payloadDone)
	if uerr != nil {
		if writebackErr == nil {
			writebackErr = uerr
		}
		return miniTaskSummary{ID: taskID, Status: "done", Result: result, Adopted: adopted}, writebackErr
	}
	if writebackErr != nil {
		return updated, nil
	}
	return updated, nil
}

func thinkingOrNone(applied, requested string) string {
	if applied != "" {
		if requested == "max" {
			return "max→" + applied
		}
		return applied
	}
	if requested == "" {
		return "未指定"
	}
	return "未生效(" + requested + ")"
}

func summarizeAdoptedSelections(experts, skills, connectors []map[string]any) string {
	parts := []string{}
	names := func(rows []map[string]any) string {
		out := []string{}
		for _, r := range rows {
			n, _ := r["name"].(string)
			if n == "" {
				n, _ = r["id"].(string)
			}
			if r["applied"] == true {
				out = append(out, n)
			} else {
				out = append(out, n+"(未采用)")
			}
		}
		return strings.Join(out, "、")
	}
	parts = append(parts, "专家="+emptyAsNone(names(experts)), "技能="+emptyAsNone(names(skills)), "连接器="+emptyAsNone(names(connectors)))
	return strings.Join(parts, "；")
}

func emptyAsNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "无"
	}
	return s
}

func summarizeAttachments(adopted map[string]any) string {
	parts := []string{}
	if rows, ok := adopted["attachments"].([]map[string]any); ok {
		for _, r := range rows {
			name, _ := r["name"].(string)
			status, _ := r["status"].(string)
			parts = append(parts, name+"="+status)
		}
	}
	if rec, ok := adopted["record"].(map[string]any); ok && rec != nil {
		status, _ := rec["status"].(string)
		parts = append(parts, "录音="+status)
	}
	if len(parts) == 0 {
		return "无附件/录音"
	}
	return strings.Join(parts, "；")
}

func stringSliceFromAny(v any) []string {
	switch t := v.(type) {
	case []string:
		return append([]string{}, t...)
	case []any:
		out := []string{}
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return []string{}
	}
}

func (e *miniTaskExecutor) resolveMiniTaskModel(ctx context.Context, raw string) (string, chatModel, error) {
	if e.chat == nil {
		return "", nil, errors.New("chat unavailable")
	}
	want := strings.TrimSpace(raw)
	if want == "" {
		if e.chat.selectModel(ctx, "compatible") != nil {
			return "compatible", e.chat.selectModel(ctx, "compatible"), nil
		}
		if e.chat.hub != nil {
			if ids := e.chat.hub.modelIDs(ctx); len(ids) > 0 {
				if m := e.chat.selectModel(ctx, ids[0]); m != nil {
					return ids[0], m, nil
				}
			}
		}
		return "", nil, errors.New("未配置可用模型")
	}
	if len(want) > 128 || strings.ContainsAny(want, "\r\n") {
		return "", nil, errors.New("模型名称不合法")
	}
	if m := e.chat.selectModel(ctx, want); m != nil {
		return want, m, nil
	}
	if e.chat.provider != nil {
		if cfg, err := e.chat.provider.read(); err == nil && cfg.Model == want {
			if m := e.chat.selectModel(ctx, "compatible"); m != nil {
				return "compatible", m, nil
			}
		}
	}
	return "", nil, errors.New("unknown model: " + want)
}

func miniTaskNameUsable(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 || !utf8.ValidString(name) {
		return errors.New("名称不合法")
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("名称包含非法字符或路径穿越片段")
	}
	return nil
}

func (e *miniTaskExecutor) resolveMiniTaskExperts(names []string) ([]map[string]any, string, error) {
	entries := []map[string]any{}
	if len(names) == 0 {
		return entries, "", nil
	}
	if e.eco.experts == nil {
		return entries, "", errors.New("专家目录不可用")
	}
	_, views, teams, err := e.eco.expertState()
	if err != nil {
		return entries, "", err
	}
	viewByID := map[string]expertView{}
	for _, v := range views {
		viewByID[v.ID] = v
	}
	var sections []string
	var firstErr error
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if err := miniTaskNameUsable(name); err != nil {
			entries = append(entries, map[string]any{"name": raw, "applied": false, "reason": err.Error()})
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%v", limitRunes(raw, 40), err)
			}
			continue
		}
		matchedViews := []expertView{}
		for _, v := range views {
			if strings.EqualFold(strings.TrimSpace(v.Name), name) || strings.EqualFold(v.ID, name) {
				matchedViews = append(matchedViews, v)
			}
		}
		matchedTeams := []expertTeam{}
		for _, t := range teams {
			if strings.EqualFold(strings.TrimSpace(t.Name), name) || strings.EqualFold(t.ID, name) {
				matchedTeams = append(matchedTeams, t)
			}
		}
		if len(matchedViews)+len(matchedTeams) == 0 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "未找到该专家或专家团"})
			if firstErr == nil {
				firstErr = fmt.Errorf("未找到专家/专家团：%s", name)
			}
			continue
		}
		if len(matchedViews)+len(matchedTeams) > 1 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "名称匹配到多个专家/专家团，不明确"})
			if firstErr == nil {
				firstErr = fmt.Errorf("专家/专家团名称不明确：%s", name)
			}
			continue
		}
		if len(matchedTeams) == 1 {
			team := matchedTeams[0]
			memberNames := []string{}
			var sb strings.Builder
			sb.WriteString("【专家团】" + team.Name)
			if strings.TrimSpace(team.Description) != "" {
				sb.WriteString("：" + team.Description)
			}
			for _, m := range team.Members {
				def, ok := viewByID[m.ExpertID]
				if !ok {
					continue
				}
				memberNames = append(memberNames, def.Name)
				sb.WriteString("\n- 成员 " + def.Name)
				if strings.TrimSpace(m.Role) != "" {
					sb.WriteString("（" + m.Role + "）")
				}
				sb.WriteString("：" + def.Persona)
				if len(def.Deliverables) > 0 {
					sb.WriteString("；期望交付：" + strings.Join(def.Deliverables, "；"))
				}
			}
			sections = append(sections, sb.String())
			entries = append(entries, map[string]any{"name": team.Name, "id": team.ID, "kind": "team", "members": memberNames, "applied": true})
			continue
		}
		v := matchedViews[0]
		var sb strings.Builder
		sb.WriteString("【专家设定】" + v.Name + "（" + v.Department + "）\n" + v.Persona)
		if len(v.Deliverables) > 0 {
			sb.WriteString("\n期望交付：" + strings.Join(v.Deliverables, "；"))
		}
		sections = append(sections, sb.String())
		entries = append(entries, map[string]any{"name": v.Name, "id": v.ID, "kind": "expert", "applied": true})
	}
	return entries, limitRunes(strings.Join(sections, "\n\n"), miniTaskMaxContextRunes), firstErr
}

func (s *ecosystemService) miniTaskSkillRows() ([]map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, e
	}
	return s.installedSkillRows(st)
}

func (e *miniTaskExecutor) resolveMiniTaskSkills(names []string) ([]map[string]any, []string, error) {
	entries := []map[string]any{}
	ids := []string{}
	if len(names) == 0 {
		return entries, ids, nil
	}
	rows, err := e.eco.miniTaskSkillRows()
	if err != nil {
		return entries, ids, err
	}
	var firstErr error
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if err := miniTaskNameUsable(name); err != nil {
			entries = append(entries, map[string]any{"name": raw, "applied": false, "reason": err.Error()})
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%v", limitRunes(raw, 40), err)
			}
			continue
		}
		idSet := map[string]bool{}
		matchedID := ""
		matchedName := ""
		for _, row := range rows {
			id, _ := row["id"].(string)
			rowName, _ := row["name"].(string)
			if id == "" {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(rowName), name) || strings.EqualFold(id, name) {
				idSet[id] = true
				matchedID = id
				matchedName = rowName
			}
		}
		if len(idSet) == 0 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "未找到该技能"})
			if firstErr == nil {
				firstErr = fmt.Errorf("未找到技能：%s", name)
			}
			continue
		}
		if len(idSet) > 1 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "名称匹配到多个技能，不明确"})
			if firstErr == nil {
				firstErr = fmt.Errorf("技能名称不明确：%s", name)
			}
			continue
		}
		if strings.TrimSpace(matchedName) == "" {
			matchedName = matchedID
		}
		if !hasString(ids, matchedID) {
			ids = append(ids, matchedID)
		}
		entries = append(entries, map[string]any{"name": matchedName, "skill_id": matchedID, "applied": true})
	}
	return entries, ids, firstErr
}

func (s *ecosystemService) miniTaskConnectorViews() ([]connectorView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, e := s.loadStateLocked()
	if e != nil {
		return nil, e
	}
	return s.connectorViews(st)
}

func (e *miniTaskExecutor) resolveMiniTaskConnectors(names []string) ([]map[string]any, []string, []connectorView, error) {
	entries := []map[string]any{}
	ids := []string{}
	views := []connectorView{}
	if len(names) == 0 {
		return entries, ids, views, nil
	}
	all, err := e.eco.miniTaskConnectorViews()
	if err != nil {
		return entries, ids, views, err
	}
	var firstErr error
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if err := miniTaskNameUsable(name); err != nil {
			entries = append(entries, map[string]any{"name": raw, "applied": false, "reason": err.Error()})
			if firstErr == nil {
				firstErr = fmt.Errorf("%s：%v", limitRunes(raw, 40), err)
			}
			continue
		}
		matches := []connectorView{}
		for _, v := range all {
			if strings.EqualFold(strings.TrimSpace(v.Name), name) || strings.EqualFold(v.ID, name) {
				matches = append(matches, v)
			}
		}
		if len(matches) == 0 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "未找到该连接器"})
			if firstErr == nil {
				firstErr = fmt.Errorf("未找到连接器：%s", name)
			}
			continue
		}
		if len(matches) > 1 {
			entries = append(entries, map[string]any{"name": name, "applied": false, "reason": "名称匹配到多个连接器，不明确"})
			if firstErr == nil {
				firstErr = fmt.Errorf("连接器名称不明确：%s", name)
			}
			continue
		}
		v := matches[0]
		if !hasString(ids, v.ID) {
			ids = append(ids, v.ID)
			views = append(views, v)
		}
		entry := map[string]any{"name": v.Name, "connector_id": v.ID, "authorized": v.Authorized, "enabled": v.Enabled}
		if v.Authorized {
			entry["applied"] = true
			entry["status"] = "authorized"
			if !v.Enabled {
				entry["applied"] = false
				entry["status"] = "disabled"
				entry["reason"] = "连接器已配置但已停用"
			}
		} else {
			entry["applied"] = false
			entry["status"] = "pending_authorization"
			reason := strings.TrimSpace(v.NextStep)
			if reason == "" {
				reason = "连接器未授权，需先完成外部授权/保存凭据"
			}
			entry["next_step"] = reason
			entry["reason"] = reason
		}
		entries = append(entries, entry)
	}
	return entries, ids, views, firstErr
}

func (s *ecosystemService) setMiniTaskConnectorScope(taskID string, connectorIDs []string, permission string) error {
	return s.setTaskScope(taskID, connectorIDs, permission, "")
}

// setTaskScope 写入任务级执行作用域（连接器白名单 + 权限档 + 可选工作目录）。
func (s *ecosystemService) setTaskScope(taskID string, connectorIDs []string, permission, workdir string) error {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || len(taskID) > 64 {
		return errors.New("invalid task id")
	}
	ids := []string{}
	for _, id := range connectorIDs {
		if strings.TrimSpace(id) != "" && !hasString(ids, id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loadStateLocked()
	if err != nil {
		return err
	}
	if st.TaskScopes == nil {
		st.TaskScopes = map[string]taskExecutionScope{}
	}
	mode := strings.TrimSpace(permission)
	if n, ok := normalizePermission(mode); ok {
		mode = n
	} else if mode == "" {
		mode = permAllowAll
	} else {
		mode = permReadonly
	}
	nowMS := s.clock().UnixMilli()
	wDir := strings.TrimSpace(workdir)
	if len([]rune(wDir)) > 500 {
		wDir = string([]rune(wDir)[:500])
	}
	st.TaskScopes[taskID] = taskExecutionScope{TaskID: taskID, ConnectorIDs: ids, Permission: mode, Workdir: wDir, UpdatedAtMS: nowMS}
	if len(st.TaskScopes) > miniTaskConnectorScopeLimit {
		type pair struct {
			key string
			ts  int64
		}
		rows := make([]pair, 0, len(st.TaskScopes))
		for k, v := range st.TaskScopes {
			rows = append(rows, pair{k, v.UpdatedAtMS})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i].ts < rows[j].ts })
		for len(st.TaskScopes) > miniTaskConnectorScopeLimit && len(rows) > 0 {
			k := rows[0].key
			rows = rows[1:]
			if k == taskID {
				continue
			}
			delete(st.TaskScopes, k)
		}
	}
	return s.saveStateLocked(st)
}

func connectorToolIsReadOnly(tool string, args json.RawMessage) bool {
	tool = strings.ToLower(strings.TrimSpace(tool))
	switch tool {
	case "get_user", "list_repos", "get_repo", "list_issues", "check_connection", "describe_env", "list_docs", "get_doc_content", "get_file_metadata", "export_progress":
		return true
	case "http_request":
		method := "GET"
		var m map[string]any
		if len(args) > 0 && json.Unmarshal(args, &m) == nil {
			if raw, ok := m["method"].(string); ok && strings.TrimSpace(raw) != "" {
				method = strings.ToUpper(strings.TrimSpace(raw))
			}
		}
		return method == "GET" || method == "HEAD" || method == "OPTIONS"
	}
	for _, prefix := range []string{"list_", "get_", "describe_", "check_", "search_", "read_", "query_"} {
		if strings.HasPrefix(tool, prefix) {
			return true
		}
	}
	return false
}

// ---------------- 任务工作区与附件/录音下载 ----------------

func miniTaskSafeWorkspaceID(taskID string) string {
	ok := taskID != ""
	if len(taskID) > 64 {
		ok = false
	}
	for _, r := range taskID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			ok = false
			break
		}
	}
	if ok {
		return taskID
	}
	sum := sha256.Sum256([]byte(taskID))
	return "task-" + hex.EncodeToString(sum[:8])
}

func (e *miniTaskExecutor) taskWorkspace(taskID string) (string, error) {
	root := strings.TrimSpace(e.workspaceRoot)
	if root == "" {
		return "", errors.New("未配置任务工作区")
	}
	root = filepath.Clean(root)
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(root); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || sandboxIsReparse(info) {
		return "", errors.New("任务工作区根目录不安全（链接或非目录）")
	}
	dir := filepath.Join(root, miniTaskSafeWorkspaceID(taskID))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || sandboxIsReparse(info) {
		return "", errors.New("任务工作目录不安全（链接或非目录）")
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
		return "", errors.New("任务工作目录越界")
	}
	return dir, nil
}

func miniTaskSafeFilename(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || name == "." || name == ".." || len(name) > 120 || !utf8.ValidString(name) {
		return "", errors.New("unsafe_name")
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "", errors.New("unsafe_name")
	}
	if strings.ContainsAny(name, `<>:"/\|?*`) || strings.Contains(name, "..") || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return "", errors.New("unsafe_name")
	}
	base := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return "", errors.New("unsafe_name")
	}
	if filepath.Base(name) != name {
		return "", errors.New("unsafe_name")
	}
	return name, nil
}

func miniTaskWriteUniqueFile(dir, name string, data []byte) (string, string, error) {
	safe, err := miniTaskSafeFilename(name)
	if err != nil {
		return "", "", err
	}
	ext := filepath.Ext(safe)
	base := strings.TrimSuffix(safe, ext)
	for i := 0; i < 1000; i++ {
		candName := safe
		if i > 0 {
			candName = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		dest := filepath.Join(dir, candName)
		rel, rerr := filepath.Rel(dir, dest)
		if rerr != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
			return "", "", errors.New("path_escape")
		}
		f, oe := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(oe, os.ErrExist) {
			continue
		}
		if oe != nil {
			return "", "", oe
		}
		_, werr := f.Write(data)
		if werr == nil {
			werr = f.Sync()
		}
		if ce := f.Close(); werr == nil {
			werr = ce
		}
		if werr != nil {
			_ = os.Remove(dest)
			return "", "", werr
		}
		return candName, dest, nil
	}
	return "", "", errors.New("too many duplicate attachment names")
}

func miniTaskValidFileID(raw string) error {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > 512 || !strings.HasPrefix(id, "cloud://") || strings.Contains(id, "..") {
		return errors.New("invalid_file_id")
	}
	if strings.IndexFunc(id, func(r rune) bool { return r <= 0x20 || r == 0x7f || unicode.IsSpace(r) }) >= 0 {
		return errors.New("invalid_file_id")
	}
	return nil
}

func miniTaskErrCode(err error) string {
	if err == nil {
		return ""
	}
	var ce *miniCloudError
	if errors.As(err, &ce) && ce.Code != "" {
		return ce.Code
	}
	var ve *voiceStateError
	if errors.As(err, &ve) && ve.Code != "" {
		return ve.Code
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "MTASK_") {
		if i := strings.IndexByte(msg, ':'); i > 0 {
			return strings.TrimSpace(msg[:i])
		}
	}
	for _, prefix := range []string{"unsafe_name", "file_too_large", "invalid_download", "invalid_file_id", "workspace_write_failed", "workspace_unavailable", "download_channel_unavailable", "unsafe_link", "size_mismatch", "link_unavailable", "too_many_redirects", "link_http_failed"} {
		if strings.HasPrefix(msg, prefix) || strings.Contains(msg, prefix+":") {
			return prefix
		}
	}
	return "download_failed"
}

func miniTaskErrText(err error) string {
	if err == nil {
		return ""
	}
	var ce *miniCloudError
	if errors.As(err, &ce) {
		if ce.Message != "" {
			return limitRunes(ce.Message, 300)
		}
		return limitRunes(ce.Code, 300)
	}
	return limitRunes(err.Error(), 300)
}

type miniDownloadedFile struct {
	FileName string // 去重后的工作区文件名
	FullPath string
	Data     []byte
	SHA256   string
	Size     int64
	Channel  string // base64（云函数 ≤4MiB）| link（云存储临时直链 >4MiB）
}

func (e *miniTaskExecutor) downloadMiniTaskFile(ctx context.Context, token string, cloud miniTaskService, taskID, fileID, fallbackName, wsDir string) (miniDownloadedFile, error) {
	if wsDir == "" {
		return miniDownloadedFile{}, errors.New("workspace_unavailable")
	}
	if err := miniTaskValidFileID(fileID); err != nil {
		return miniDownloadedFile{}, err
	}
	if cloud == nil {
		return miniDownloadedFile{}, errors.New("download_channel_unavailable")
	}
	dl, err := cloud.downloadTaskFile(ctx, token, taskID, fileID)
	if err != nil {
		return miniDownloadedFile{}, err
	}
	name := strings.TrimSpace(dl.Name)
	if name == "" {
		name = fallbackName
	}
	if _, err := miniTaskSafeFilename(name); err != nil {
		return miniDownloadedFile{}, fmt.Errorf("unsafe_name: %s", limitRunes(name, 80))
	}
	if dl.SizeBytes > miniTaskWorkspaceMaxBytes {
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 4MiB limit")
	}
	b64 := strings.TrimSpace(dl.DataBase64)
	if b64 == "" && dl.SizeBytes > 0 {
		return miniDownloadedFile{}, errors.New("invalid_download: empty payload")
	}
	if len(b64) > base64.StdEncoding.EncodedLen(miniTaskWorkspaceMaxBytes)+16 {
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 4MiB limit")
	}
	data, derr := base64.StdEncoding.DecodeString(b64)
	if derr != nil {
		return miniDownloadedFile{}, errors.New("invalid_download: bad base64")
	}
	if len(data) > miniTaskWorkspaceMaxBytes {
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 4MiB limit")
	}
	if dl.SizeBytes > 0 && int64(len(data)) != dl.SizeBytes {
		return miniDownloadedFile{}, errors.New("invalid_download: size mismatch")
	}
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])
	if strings.TrimSpace(dl.SHA256) != "" && !strings.EqualFold(strings.TrimSpace(dl.SHA256), sumHex) {
		return miniDownloadedFile{}, errors.New("invalid_download: sha256 mismatch")
	}
	fileName, fullPath, werr := miniTaskWriteUniqueFile(wsDir, name, data)
	if werr != nil {
		return miniDownloadedFile{}, fmt.Errorf("workspace_write_failed: %v", werr)
	}
	return miniDownloadedFile{FileName: fileName, FullPath: fullPath, Data: data, SHA256: sumHex, Size: int64(len(data)), Channel: "base64"}, nil
}

func miniTaskBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1]&0xc0 == 64 { // CGNAT 100.64.0.0/10
		return true
	}
	return false
}

// miniTaskValidateLinkURL 对大附件临时直链做 SSRF 防护：仅 http/https、禁 userinfo、禁内网/回环/link-local/CGNAT/元数据地址。
// 本机回环仅在显式 YANBAN_TASK_ALLOW_LOCAL_LINK=1（测试 mock 用）时允许；云元数据地址永拒。
func miniTaskValidateLinkURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 4096 {
		return nil, errors.New("unsafe_link: empty or too long url")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("unsafe_link: scheme/userinfo rejected")
	}
	localAllowed := os.Getenv("YANBAN_TASK_ALLOW_LOCAL_LINK") == "1"
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		if localAllowed {
			return u, nil
		}
		return nil, errors.New("unsafe_link: loopback host rejected")
	}
	if ip := net.ParseIP(host); ip != nil {
		if miniTaskBlockedIP(ip) {
			if ip.IsLoopback() && localAllowed {
				return u, nil
			}
			return nil, errors.New("unsafe_link: blocked ip address")
		}
		return u, nil
	}
	rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	addrs, lerr := net.DefaultResolver.LookupIPAddr(rctx, host)
	if lerr != nil || len(addrs) == 0 {
		return nil, errors.New("unsafe_link: host cannot be resolved")
	}
	for _, a := range addrs {
		if a.IP.IsLoopback() && localAllowed {
			continue
		}
		if miniTaskBlockedIP(a.IP) {
			return nil, errors.New("unsafe_link: resolves to blocked address")
		}
	}
	return u, nil
}

func miniTaskCreateUniqueFile(dir, safeName string) (*os.File, string, string, error) {
	ext := filepath.Ext(safeName)
	base := strings.TrimSuffix(safeName, ext)
	for i := 0; i < 1000; i++ {
		candName := safeName
		if i > 0 {
			candName = fmt.Sprintf("%s (%d)%s", base, i, ext)
		}
		dest := filepath.Join(dir, candName)
		rel, rerr := filepath.Rel(dir, dest)
		if rerr != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsAny(rel, `/\`) {
			return nil, "", "", errors.New("path_escape")
		}
		f, oe := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(oe, os.ErrExist) {
			continue
		}
		if oe != nil {
			return nil, "", "", oe
		}
		return f, candName, dest, nil
	}
	return nil, "", "", errors.New("too many duplicate attachment names")
}

// downloadMiniTaskLargeFile 处理 >4MiB 附件：经云函数校验归属后取云存储临时直链，桌面直连下载流式落盘，
// 逐跳 URL 安全校验、总大小上限 500MB、校验声明大小并计算 sha256；失败明确报错并清理半成品。
func (e *miniTaskExecutor) downloadMiniTaskLargeFile(ctx context.Context, token string, cloud miniTaskService, taskID, fileID, fallbackName string, declaredSize int64, wsDir string) (miniDownloadedFile, error) {
	if wsDir == "" {
		return miniDownloadedFile{}, errors.New("workspace_unavailable")
	}
	if err := miniTaskValidFileID(fileID); err != nil {
		return miniDownloadedFile{}, err
	}
	if declaredSize > miniTaskLinkMaxBytes {
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 500MiB limit")
	}
	linkSvc, ok := cloud.(miniTaskLinkService)
	if !ok {
		return miniDownloadedFile{}, errors.New("MTASK_FILE_TOO_LARGE: 附件超过 4MiB base64 下载上限，且当前云端不支持临时直链通道")
	}
	link, err := linkSvc.fileLink(ctx, token, taskID, fileID)
	if err != nil {
		return miniDownloadedFile{}, err
	}
	rawURL := strings.TrimSpace(link.URL)
	if _, verr := miniTaskValidateLinkURL(rawURL); verr != nil {
		return miniDownloadedFile{}, verr
	}
	name := strings.TrimSpace(link.Name)
	if name == "" {
		name = fallbackName
	}
	safeName, nerr := miniTaskSafeFilename(name)
	if nerr != nil {
		return miniDownloadedFile{}, fmt.Errorf("unsafe_name: %s", limitRunes(name, 80))
	}
	baseClient := e.linkHTTPClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: 60 * time.Second}
	}
	client := *baseClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= miniTaskLinkMaxRedirects {
			return errors.New("too_many_redirects: exceeds 3 redirects")
		}
		if _, verr := miniTaskValidateLinkURL(req.URL.String()); verr != nil {
			return verr
		}
		return nil
	}
	req, rerr := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if rerr != nil {
		return miniDownloadedFile{}, errors.New("unsafe_link: invalid request url")
	}
	resp, derr := client.Do(req)
	if derr != nil {
		msg := derr.Error()
		if strings.Contains(msg, "unsafe_link:") || strings.Contains(msg, "too_many_redirects:") {
			return miniDownloadedFile{}, errors.New(msg)
		}
		if ctx.Err() != nil {
			return miniDownloadedFile{}, ctx.Err()
		}
		return miniDownloadedFile{}, fmt.Errorf("link_http_failed: %s", limitRunes(msg, 200))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return miniDownloadedFile{}, fmt.Errorf("link_http_failed: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > miniTaskLinkMaxBytes {
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 500MiB limit")
	}
	f, fileName, dest, cerr := miniTaskCreateUniqueFile(wsDir, safeName)
	if cerr != nil {
		return miniDownloadedFile{}, fmt.Errorf("workspace_write_failed: %v", cerr)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(dest)
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, miniTaskLinkMaxBytes+1))
	if copyErr != nil {
		cleanup()
		if ctx.Err() != nil {
			return miniDownloadedFile{}, ctx.Err()
		}
		return miniDownloadedFile{}, fmt.Errorf("link_http_failed: %s", limitRunes(copyErr.Error(), 200))
	}
	if n > miniTaskLinkMaxBytes {
		cleanup()
		return miniDownloadedFile{}, errors.New("file_too_large: exceeds 500MiB limit")
	}
	if declaredSize > 0 && n != declaredSize {
		cleanup()
		return miniDownloadedFile{}, fmt.Errorf("size_mismatch: expected %d bytes got %d", declaredSize, n)
	}
	if serr := f.Sync(); serr != nil {
		cleanup()
		return miniDownloadedFile{}, fmt.Errorf("workspace_write_failed: %v", serr)
	}
	if cerr := f.Close(); cerr != nil {
		_ = os.Remove(dest)
		return miniDownloadedFile{}, fmt.Errorf("workspace_write_failed: %v", cerr)
	}
	return miniDownloadedFile{FileName: fileName, FullPath: dest, SHA256: hex.EncodeToString(hasher.Sum(nil)), Size: n, Channel: "link"}, nil
}

func (e *miniTaskExecutor) downloadMiniTaskAnySize(ctx context.Context, token string, cloud miniTaskService, taskID, fileID, fallbackName string, declaredSize int64, wsDir string) (miniDownloadedFile, error) {
	if declaredSize > miniTaskWorkspaceMaxBytes {
		return e.downloadMiniTaskLargeFile(ctx, token, cloud, taskID, fileID, fallbackName, declaredSize, wsDir)
	}
	dl, err := e.downloadMiniTaskFile(ctx, token, cloud, taskID, fileID, fallbackName, wsDir)
	if err == nil {
		return dl, nil
	}
	if miniTaskErrCode(err) == "MTASK_FILE_TOO_LARGE" {
		// 清单未写大小或声明不可信：4MiB base64 通道超限时改走临时直链，仍受 500MB 与安全校验约束。
		return e.downloadMiniTaskLargeFile(ctx, token, cloud, taskID, fileID, fallbackName, declaredSize, wsDir)
	}
	return dl, err
}

func (e *miniTaskExecutor) processMiniTaskFiles(ctx context.Context, token string, cloud miniTaskService, taskID, wsDir string, eff miniTaskEffectiveInputs, adopted map[string]any) (string, []string, []string) {
	notes := []string{}
	errs := []string{}
	var contextParts []string
	entries := []map[string]any{}
	attachments := eff.Attachments
	if len(attachments) > miniTaskMaxAttachments {
		attachments = attachments[:miniTaskMaxAttachments]
		notes = append(notes, "附件数量超过 20 项上限，超出部分未处理")
	}
	for _, att := range attachments {
		name := strings.TrimSpace(att.Name)
		entry := map[string]any{"name": name, "kind": att.Kind, "size": att.Size, "file_id": att.FileID, "status": ""}
		if strings.TrimSpace(att.FileID) == "" {
			entry["status"] = "not_arrived"
			entry["reason"] = "附件本体未到（手机仅同步清单，未带 file_id）"
			notes = append(notes, "附件本体未到："+name)
			entries = append(entries, entry)
			continue
		}
		if err := miniTaskValidFileID(att.FileID); err != nil {
			entry["status"] = "failed"
			entry["error_code"] = "invalid_file_id"
			entry["reason"] = "file_id 不合法或非云存储 ID，拒绝下载"
			errs = append(errs, "附件 "+name+" 下载失败：file_id 不合法")
			entries = append(entries, entry)
			continue
		}
		dl, err := e.downloadMiniTaskAnySize(ctx, token, cloud, taskID, att.FileID, name, att.Size, wsDir)
		if err != nil {
			code := miniTaskErrCode(err)
			reason := miniTaskErrText(err)
			entry["status"] = "failed"
			entry["error_code"] = code
			entry["reason"] = reason
			notes = append(notes, "附件 "+name+" 下载失败："+reason)
			errs = append(errs, "附件 "+name+" 下载失败："+reason)
			entries = append(entries, entry)
			continue
		}
		entry["status"] = "downloaded"
		entry["workspace_path"] = dl.FileName
		entry["bytes"] = dl.Size
		entry["sha256"] = dl.SHA256
		entry["channel"] = dl.Channel
		entries = append(entries, entry)
		// 文本类附件最多注入 6000 字节原文，其余仅保留工作区文件路径。
		ext := strings.ToLower(filepath.Ext(dl.FileName))
		switch ext {
		case ".txt", ".md", ".csv", ".json", ".log":
			if len(dl.Data) <= 6000 && utf8.Valid(dl.Data) && strings.TrimSpace(string(dl.Data)) != "" {
				contextParts = append(contextParts, "【附件 "+dl.FileName+"】\n"+string(dl.Data))
			} else {
				notes = append(notes, "附件 "+name+" 已下载到工作区（未内联全文：超过 6000 字节或二进制）")
			}
		default:
			notes = append(notes, "附件 "+name+" 已下载到工作区 "+dl.FileName+"（非文本，仅保留文件）")
		}
	}
	adopted["attachments"] = entries

	if eff.Record == nil {
		adopted["record"] = nil
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	rec := map[string]any{"seconds": eff.Record.Seconds, "file_id": eff.Record.FileID, "status": ""}
	if strings.TrimSpace(eff.Record.FileID) == "" {
		rec["status"] = "not_arrived"
		rec["reason"] = "录音本体未到（手机仅同步录音时长，未带 file_id）"
		notes = append(notes, "录音本体未到，未转写")
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	if err := miniTaskValidFileID(eff.Record.FileID); err != nil {
		rec["status"] = "failed"
		rec["error_code"] = "invalid_file_id"
		rec["reason"] = "录音 file_id 不合法或非云存储 ID，拒绝下载"
		errs = append(errs, "录音下载失败：file_id 不合法")
		notes = append(notes, "录音下载失败：file_id 不合法，未转写")
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	fallbackName := fmt.Sprintf("录音-%ds.bin", eff.Record.Seconds)
	dl, err := e.downloadMiniTaskAnySize(ctx, token, cloud, taskID, eff.Record.FileID, fallbackName, 0, wsDir)
	if err != nil {
		code := miniTaskErrCode(err)
		reason := miniTaskErrText(err)
		rec["status"] = "failed"
		rec["error_code"] = code
		rec["reason"] = reason
		errs = append(errs, "录音下载失败："+reason)
		notes = append(notes, "录音下载失败："+reason+"，未转写")
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	rec["workspace_path"] = dl.FileName
	rec["bytes"] = dl.Size
	rec["sha256"] = dl.SHA256
	rec["channel"] = dl.Channel
	if e.voice == nil {
		rec["status"] = "asr_unavailable"
		rec["reason"] = "未配置 ASR 通道，未转写；录音文件已保留"
		notes = append(notes, "录音未转写（未配置 ASR 通道），文件已保留："+dl.FileName)
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	transcriptPath := filepath.Join(wsDir, "recording-transcript-"+miniTaskSafeWorkspaceID(taskID)+".txt")
	if err := e.voice.Transcribe(ctx, dl.FullPath, transcriptPath); err != nil {
		code := miniTaskErrCode(err)
		reason := miniTaskErrText(err)
		rec["status"] = "untranscribed"
		rec["error_code"] = code
		rec["reason"] = reason
		rec["reason_next_step"] = "录音文件已保留；未生成转写文本，不伪造转写"
		notes = append(notes, "录音未转写（"+code+"），文件已保留："+dl.FileName)
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	textRaw, rerr := os.ReadFile(transcriptPath)
	if rerr != nil || len(strings.TrimSpace(string(textRaw))) == 0 || !utf8.Valid(textRaw) {
		rec["status"] = "untranscribed"
		rec["error_code"] = "asr_output_invalid"
		rec["reason"] = "ASR 输出为空或无效，文件已保留"
		notes = append(notes, "录音转写输出无效，文件已保留："+dl.FileName)
		adopted["record"] = rec
		return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
	}
	transcript := limitRunes(strings.TrimSpace(string(textRaw)), 4000)
	rec["status"] = "transcribed"
	rec["transcript"] = transcript
	rec["transcript_path"] = filepath.Base(transcriptPath)
	adopted["record"] = rec
	contextParts = append(contextParts, "【录音转写】\n"+transcript)
	notes = append(notes, "录音已转写并保留原文件："+dl.FileName)
	return limitRunes(strings.Join(contextParts, "\n\n"), miniTaskMaxContextRunes), notes, errs
}
