package main

import (
	"sort"
	"strings"
)

// BATCH13: 房间「全部停止」真实停止实现。
//
// 停止范围：
//   1. assistantWindows 登记的助理窗口在跑任务（含测试 run 钩子与真实 chat.performSend）；
//   2. chatStore.active 中所有在跑聊天请求（流式 /migration/chat action=stream 与非流式 performSend）；
//   3. assistantWindows.teamCancels 中所有在跑专家团任务（写回 canceled 状态）。
// 返回逐个房间成员的停止结果（status=stopped|idle，stopped_tasks 为真实取消的任务列表）。
// 同时置全局应急停止门（阻止新工具调用），直到 resume。

func (a *assistantWindows) stopAllActiveRuns() (map[string][]map[string]any, []string) {
	if a == nil {
		return map[string][]map[string]any{}, []string{}
	}
	a.activeMu.Lock()
	runs := make([]assistantActiveRun, 0, len(a.activeRuns))
	for _, r := range a.activeRuns {
		runs = append(runs, r)
	}
	a.activeMu.Unlock()
	sort.Slice(runs, func(i, j int) bool { return runs[i].convID < runs[j].convID })
	byActor := map[string][]map[string]any{}
	allConv := []string{}
	for _, r := range runs {
		if r.cancel != nil {
			r.cancel()
		}
		allConv = append(allConv, r.convID)
		task := map[string]any{"conversation_id": r.convID, "task_id": r.taskID, "status": "stopped"}
		if r.taskID == 0 {
			delete(task, "task_id")
		}
		byActor[r.actor] = append(byActor[r.actor], task)
	}
	return byActor, allConv
}

func (a *assistantWindows) stopAllTeams() []map[string]any {
	if a == nil {
		return []map[string]any{}
	}
	a.teamMu.Lock()
	ids := make([]string, 0, len(a.teamCancels))
	for id := range a.teamCancels {
		ids = append(ids, id)
	}
	a.teamMu.Unlock()
	sort.Strings(ids)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		v, e := a.cancelTeam(id)
		if e != nil {
			out = append(out, map[string]any{"run_id": id, "status": "error", "error": e.Error()})
			continue
		}
		row := map[string]any{"run_id": id, "status": "stopped", "result": v}
		out = append(out, row)
	}
	return out
}

func (c *roomPairController) stopAll() map[string]any {
	out := map[string]any{"ok": true, "stopped": true}
	if c.gate != nil {
		stopped := true
		if _, e := c.gate.set(&stopped, "", nil); e != nil {
			out["gate_error"] = e.Error()
		}
	}
	// 急停即取消当前房间所有挂起审批：不允许急停后旧审批继续放行写入。
	if c.ecosystem != nil {
		lookup := map[string]string{}
		for _, id := range c.reg.ids() {
			if name, ok := c.reg.member(id); ok {
				lookup[strings.ToLower(id)] = name
				lookup[strings.ToLower(name)] = name
			}
		}
		out["canceled_approvals"] = c.ecosystem.cancelRoomApprovals(lookup, "room_stopped", "主人已急停全部助理，待审批操作已取消且未执行")
	}
	runResults := map[string][]map[string]any{}
	canceledConv := []string{}
	if c.windows != nil {
		var windowConvs []string
		runResults, windowConvs = c.windows.stopAllActiveRuns()
		canceledConv = append(canceledConv, windowConvs...)
		if c.windows.chat != nil {
			canceledConv = append(canceledConv, c.windows.chat.cancelAllFlights()...)
		}
	}
	// 去重排序 canceled_chat_ids，便于前端核对。
	seenConv := map[string]bool{}
	uniqueConv := make([]string, 0, len(canceledConv))
	for _, id := range canceledConv {
		if id == "" || seenConv[id] {
			continue
		}
		seenConv[id] = true
		uniqueConv = append(uniqueConv, id)
	}
	sort.Strings(uniqueConv)
	out["canceled_chat_ids"] = uniqueConv

	teams := []map[string]any{}
	if c.windows != nil {
		teams = c.windows.stopAllTeams()
	}
	out["team_runs"] = teams

	// 逐个房间成员返回停止结果；只把该成员名下真实取消的任务记入 stopped。
	results := []map[string]any{}
	stoppedCount := 0
	for _, id := range c.reg.ids() {
		name, ok := c.reg.member(id)
		if !ok {
			continue
		}
		p := autoRoomProfile(id, name)
		if b, ok := c.routes[id]; ok && b.Name == name {
			p = b.profile("bound", false)
		}
		tasks := append([]map[string]any{}, runResults[id]...)
		// 控制器 poll 路径以助理名称调用 assistantWindows.invokeFor（actor=name），
		// 直接调用/测试可能用成员 ID；两种 actor 键都要归属到同一房间成员，避免「已取消但结果报 idle」。
		if name != id {
			tasks = append(tasks, runResults[name]...)
		}
		if tasks == nil {
			tasks = []map[string]any{}
		}
		status := "idle"
		if len(tasks) > 0 {
			status = "stopped"
			stoppedCount++
		}
		results = append(results, map[string]any{
			"id": id, "name": name, "status": status, "stopped_tasks": tasks,
			"avatar": p.Avatar, "avatar_text": p.AvatarText, "avatar_color": p.AvatarColor, "icon_key": p.IconKey,
		})
	}
	sort.Slice(results, func(i, j int) bool { return results[i]["name"].(string) < results[j]["name"].(string) })
	out["results"] = results
	out["stopped_count"] = stoppedCount
	return out
}
