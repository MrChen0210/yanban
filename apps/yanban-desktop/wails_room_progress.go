package main

import (
	"errors"
	"fmt"
	"strings"
)

// collabProgressAnchor 记录当前协作任务的锚点（主人最近一次发起/改派的任务）。
// 进度清单（items/bots/status）由该锚点结合 turn 状态、协作任务账本与待审批项实时推导，
// 持久化在 collab-state.json 的 additive 字段中，旧文件缺省为 nil。
type collabProgressAnchor struct {
	ID          string   `json:"id,omitempty"`
	Goal        string   `json:"goal"`
	LeadID      string   `json:"lead_id,omitempty"`
	Members     []string `json:"members,omitempty"`
	OriginSeq   uint64   `json:"origin_seq,omitempty"`
	CreatedAtMS int64    `json:"created_at_ms,omitempty"`
	// Plan 是协调者/lead 通过 action collab_progress_update 显式上报的清单；
	// 缺省时使用 turn/任务账本推导的骨架。
	Plan *collabProgressPlan `json:"plan,omitempty"`
}

type collabProgressItem struct {
	ID     string   `json:"id,omitempty"`
	Title  string   `json:"title"`
	Status string   `json:"status,omitempty"`
	Owners []string `json:"owners,omitempty"`
	Topic  string   `json:"topic,omitempty"`
	Note   string   `json:"note,omitempty"`
}

type collabProgressBotItem struct {
	Text   string `json:"text"`
	Status string `json:"status,omitempty"`
}

type collabProgressBot struct {
	Name  string                  `json:"name"`
	Items []collabProgressBotItem `json:"items,omitempty"`
}

type collabProgressPlan struct {
	Goal        string               `json:"goal,omitempty"`
	Lead        string               `json:"lead,omitempty"`
	Items       []collabProgressItem `json:"items,omitempty"`
	Bots        []collabProgressBot  `json:"bots,omitempty"`
	UpdatedBy   string               `json:"updated_by,omitempty"`
	UpdatedAtMS int64                `json:"updated_at_ms,omitempty"`
}

func normalizeRoomProgressStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "done", "completed", "approved":
		return "done"
	case "active", "running", "working", "review", "in_progress":
		return "active"
	default:
		return "pending"
	}
}

// memberIDByName 把成员显示名/ID/Owner 解析为房间成员 ID；未知返回 ""。
func (r *roomMessages) memberIDByName(name string) string {
	name = roomMentionKey(name)
	if name == "" {
		return ""
	}
	if name == r.owner || strings.EqualFold(name, "Owner") || strings.EqualFold(name, "主人") {
		return r.owner
	}
	if _, ok := r.identity(roomActor{ID: name}); ok {
		return name
	}
	for _, id := range r.roster() {
		if strings.EqualFold(r.nameOf(id), name) {
			return id
		}
	}
	return ""
}

// roomProgressTopStatus 统一计算顶层状态：待审批 > 急停 > 全部停止 > 全部完成 > 进行中。
func roomProgressTopStatus(items []map[string]any, hasStopped bool, approvals []map[string]any, gateStopped bool) string {
	hasActive := false
	allDone := len(items) > 0
	for _, it := range items {
		stt, _ := it["status"].(string)
		if stt == "active" {
			hasActive = true
		}
		if stt != "done" {
			allDone = false
		}
	}
	switch {
	case len(approvals) > 0:
		return "awaiting_approval"
	case gateStopped:
		return "stopped"
	case hasStopped && !hasActive:
		return "stopped"
	case allDone:
		return "done"
	}
	return "running"
}

func roomNormalizeProgressPlan(goal, lead string, items []collabProgressItem, bots []collabProgressBot) (*collabProgressPlan, error) {
	plan := &collabProgressPlan{Goal: limitRunes(strings.TrimSpace(goal), 200), Lead: limitRunes(strings.TrimSpace(lead), 60)}
	for _, it := range items {
		if len(plan.Items) >= 30 {
			break
		}
		title := limitRunes(strings.TrimSpace(it.Title), 300)
		if title == "" {
			continue
		}
		owners := []string{}
		for _, o := range it.Owners {
			o = limitRunes(strings.TrimSpace(o), 60)
			if o == "" || hasString(owners, o) {
				continue
			}
			owners = append(owners, o)
			if len(owners) >= 10 {
				break
			}
		}
		plan.Items = append(plan.Items, collabProgressItem{
			ID: limitRunes(strings.TrimSpace(it.ID), 64), Title: title,
			Status: normalizeRoomProgressStatus(it.Status), Owners: owners,
			Topic: limitRunes(strings.TrimSpace(it.Topic), 200), Note: limitRunes(strings.TrimSpace(it.Note), 200),
		})
	}
	for _, b := range bots {
		if len(plan.Bots) >= 20 {
			break
		}
		name := limitRunes(strings.TrimSpace(b.Name), 60)
		if name == "" {
			continue
		}
		bi := []collabProgressBotItem{}
		for _, x := range b.Items {
			if len(bi) >= 30 {
				break
			}
			text := limitRunes(strings.TrimSpace(x.Text), 160)
			if text == "" {
				continue
			}
			bi = append(bi, collabProgressBotItem{Text: text, Status: normalizeRoomProgressStatus(x.Status)})
		}
		plan.Bots = append(plan.Bots, collabProgressBot{Name: name, Items: bi})
	}
	if plan.Goal == "" && len(plan.Items) == 0 && len(plan.Bots) == 0 {
		return nil, errWith("invalid_args", "progress 需要 goal、items 或 bots 至少一项")
	}
	return plan, nil
}

func cleanRoomProgressGoal(text string) string {
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	fields := strings.Fields(text)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.HasPrefix(f, "@") || strings.HasPrefix(f, "＠") {
			continue
		}
		out = append(out, f)
	}
	goal := strings.TrimSpace(strings.Join(out, " "))
	if goal == "" {
		goal = strings.TrimSpace(text)
	}
	return limitRunes(goal, 120)
}

func roomTaskProgressStatus(state string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "approved":
		return "done", ""
	case "cancelled":
		return "done", "已取消"
	case "editing", "review":
		return "active", ""
	case "changes_requested":
		return "active", "需修改"
	default:
		return "pending", ""
	}
}

// roomLatestMemberTopic 返回某成员在锚点之后最近一条可见对话正文（作为当前讨论议题）。
func roomLatestMemberTopic(all []roomStoredMessage, memberID string, originSeq uint64, maxRunes int) string {
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i].Message
		if m.Seq <= originSeq || m.Sender != memberID || !roomUserVisibleMessage(m) {
			continue
		}
		t := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r", " "), "\n", " "))
		if t == "" {
			continue
		}
		return limitRunes(t, maxRunes)
	}
	return ""
}

func roomLatestDiscussionTopic(all []roomStoredMessage, owner string, originSeq uint64, maxRunes int) string {
	for i := len(all) - 1; i >= 0; i-- {
		m := all[i].Message
		if m.Seq <= originSeq || m.Sender == owner || !roomUserVisibleMessage(m) {
			continue
		}
		t := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r", " "), "\n", " "))
		if t == "" {
			continue
		}
		return limitRunes(t, maxRunes)
	}
	return ""
}

// buildProgressView 依据锚点 + 当前状态推导前端约定的 progress 结构；
// 没有进行中的协作任务（无锚点）时返回未类型化 nil（JSON null）。
func (r *roomMessages) buildProgressView(st collabState, all []roomStoredMessage, tasks []roomTask, approvals []map[string]any, gateStopped bool, extraName func(string) string) any {
	a := st.Progress
	if a == nil || strings.TrimSpace(a.Goal) == "" {
		return nil
	}
	nameFor := func(id string) string {
		id = strings.TrimSpace(id)
		if id == "" {
			return ""
		}
		if id == r.owner {
			return "Owner"
		}
		if name, ok := r.identity(roomActor{ID: id}); ok {
			return name
		}
		if extraName != nil {
			if name := strings.TrimSpace(extraName(id)); name != "" {
				return name
			}
		}
		return id
	}
	order := []string{}
	seen := map[string]bool{}
	addMember := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || id == r.owner || seen[id] {
			return
		}
		seen[id] = true
		order = append(order, id)
	}
	for _, id := range a.Members {
		addMember(id)
	}
	for id, t := range st.Turns {
		if t.OriginSeq >= a.OriginSeq && t.OriginSeq > 0 {
			addMember(id)
		}
	}
	// 只看本次任务锚点之后更新的协作任务，避免历史任务混入。
	relevantTasks := make([]roomTask, 0, len(tasks))
	for _, t := range tasks {
		if !t.Updated.IsZero() && a.CreatedAtMS > 0 && t.Updated.UnixMilli() < a.CreatedAtMS-1500 {
			continue
		}
		relevantTasks = append(relevantTasks, t)
	}
	for _, t := range relevantTasks {
		addMember(t.Worker)
		addMember(t.Reviewer)
	}
	if len(order) == 0 {
		return nil
	}
	clockNow := r.clock()
	boot := r.bootID()

	// 显式计划（协调者/lead 通过 action collab_progress_update 上报）优先：
	// 按计划展示 items/bots，并由后端结合 turn 状态与审批自动推进完成状态。
	if a.Plan != nil && len(a.Plan.Items) > 0 {
		plan := a.Plan
		anyStopped := false
		for _, id := range order {
			if t, ok := st.Turns[id]; ok && t.State == "stopped" {
				anyStopped = true
			}
		}
		items := []map[string]any{}
		for idx, it := range plan.Items {
			stt := normalizeRoomProgressStatus(it.Status)
			ownersDisp := []string{}
			knownIDs := []string{}
			allKnownDone := len(it.Owners) > 0
			for _, o := range it.Owners {
				id := r.memberIDByName(o)
				disp := limitRunes(strings.TrimSpace(o), 60)
				if id != "" {
					disp = nameFor(id)
					knownIDs = append(knownIDs, id)
					t, ok := st.Turns[id]
					if ok && t.State == "done" {
						// done
					} else {
						allKnownDone = false
					}
					if ok && t.State == "stopped" {
						anyStopped = true
					}
				} else {
					allKnownDone = false
				}
				if disp != "" && !hasString(ownersDisp, disp) {
					ownersDisp = append(ownersDisp, disp)
				}
			}
			if stt != "done" && allKnownDone {
				stt = "done"
			}
			topic := ""
			if stt == "active" {
				topic = it.Topic
				if topic == "" && len(knownIDs) > 0 {
					topic = roomLatestMemberTopic(all, knownIDs[0], a.OriginSeq, 80)
				}
				if topic == "" {
					topic = roomLatestDiscussionTopic(all, r.owner, a.OriginSeq, 80)
				}
				if topic == "" {
					topic = "正在处理：" + limitRunes(it.Title, 40)
				}
			}
			id := it.ID
			if id == "" {
				id = fmt.Sprintf("it-%d", idx+1)
			}
			items = append(items, map[string]any{
				"id": id, "title": it.Title, "status": stt, "owners": ownersDisp,
				"topic": topic, "note": it.Note,
			})
		}
		bots := []map[string]any{}
		if len(plan.Bots) > 0 {
			for _, b := range plan.Bots {
				bid := r.memberIDByName(b.Name)
				bdone := false
				if bid != "" {
					if t, ok := st.Turns[bid]; ok {
						if t.State == "done" {
							bdone = true
						}
						if t.State == "stopped" {
							anyStopped = true
						}
					}
				}
				bi := []map[string]any{}
				for _, x := range b.Items {
					stt := normalizeRoomProgressStatus(x.Status)
					if bdone {
						stt = "done"
					}
					bi = append(bi, map[string]any{"text": x.Text, "status": stt})
				}
				bots = append(bots, map[string]any{"name": b.Name, "items": bi})
			}
		} else {
			for _, it := range items {
				if owners, ok := it["owners"].([]string); ok {
					for _, o := range owners {
						var target map[string]any
						for _, b := range bots {
							if b["name"] == o {
								target = b
								break
							}
						}
						if target == nil {
							target = map[string]any{"name": o, "items": []map[string]any{}}
							bots = append(bots, target)
						}
						bi, _ := target["items"].([]map[string]any)
						target["items"] = append(bi, map[string]any{"text": limitRunes(it["title"].(string), 80), "status": it["status"]})
					}
				}
			}
		}
		status := roomProgressTopStatus(items, anyStopped, approvals, gateStopped)
		lead := plan.Lead
		if lead == "" {
			lead = nameFor(a.LeadID)
		}
		if lead == "" {
			lead = nameFor(order[0])
		}
		goal := plan.Goal
		if goal == "" {
			goal = a.Goal
		}
		appr := approvals
		if appr == nil {
			appr = []map[string]any{}
		}
		return map[string]any{
			"id": a.ID, "goal": goal, "lead": lead, "status": status,
			"items": items, "bots": bots, "approvals": appr,
		}
	}
	memberCovered := map[string]bool{}
	for _, t := range relevantTasks {
		memberCovered[t.Worker] = true
		memberCovered[t.Reviewer] = true
	}

	items := []map[string]any{}
	for _, t := range relevantTasks {
		stt, note := roomTaskProgressStatus(t.State)
		owners := []string{}
		if n := nameFor(t.Worker); n != "" {
			owners = append(owners, n)
		}
		if n := nameFor(t.Reviewer); n != "" && (len(owners) == 0 || owners[0] != n) {
			owners = append(owners, n)
		}
		topic := ""
		if stt == "active" {
			topic = roomLatestDiscussionTopic(all, r.owner, a.OriginSeq, 80)
			if topic == "" {
				topic = "正在处理：" + limitRunes(strings.TrimSpace(t.Title), 40)
			}
		}
		items = append(items, map[string]any{
			"id": "task-" + t.ID, "title": limitRunes(strings.TrimSpace(t.Title), 160),
			"status": stt, "owners": owners, "topic": topic, "note": note,
		})
	}
	memberInfo := map[string]struct {
		status string
		note   string
		text   string
		topic  string
	}{}
	for _, id := range order {
		name := nameFor(id)
		raw, has := st.Turns[id]
		status, note := "pending", ""
		if has {
			switch {
			case raw.State == "working" && raw.Boot == boot:
				status = "active"
				if clockNow.Sub(raw.LastActivity) > stuckAfter {
					note = "可能卡住，等待响应"
				}
			case raw.State == "working" && raw.Boot != boot:
				status, note = "pending", "已中断"
			case raw.State == "done":
				status = "done"
			case raw.State == "stopped":
				status, note = "pending", "已停止"
			}
		}
		topic := ""
		if status == "active" {
			topic = roomLatestMemberTopic(all, id, a.OriginSeq, 80)
			if topic == "" {
				topic = "正在处理：" + limitRunes(a.Goal, 40)
			}
		}
		text := a.Goal
		switch status {
		case "active":
			text = "正在处理：" + limitRunes(a.Goal, 40)
		case "done":
			text = "已完成本轮任务：" + limitRunes(a.Goal, 40)
		case "pending":
			if note == "已停止" || note == "已中断" {
				text = note + "：" + limitRunes(a.Goal, 40)
			} else {
				text = "待处理：" + limitRunes(a.Goal, 40)
			}
		}
		memberInfo[id] = struct {
			status string
			note   string
			text   string
			topic  string
		}{status, note, text, topic}
		if !memberCovered[id] {
			items = append(items, map[string]any{
				"id": "member-" + id, "title": limitRunes(a.Goal, 120),
				"status": status, "owners": []string{name}, "topic": topic, "note": note,
			})
		}
	}
	bots := []map[string]any{}
	for _, id := range order {
		name := nameFor(id)
		bi := []map[string]any{}
		for _, t := range relevantTasks {
			if t.Worker == id {
				stt, _ := roomTaskProgressStatus(t.State)
				bi = append(bi, map[string]any{"text": "处理：" + limitRunes(strings.TrimSpace(t.Title), 80), "status": stt})
			} else if t.Reviewer == id {
				stt, _ := roomTaskProgressStatus(t.State)
				if t.State == "queued" || t.State == "editing" || t.State == "changes_requested" || t.State == "cancelled" {
					stt = "pending"
				}
				bi = append(bi, map[string]any{"text": "验收：" + limitRunes(strings.TrimSpace(t.Title), 80), "status": stt})
			}
		}
		if len(bi) == 0 {
			info := memberInfo[id]
			bi = append(bi, map[string]any{"text": info.text, "status": info.status})
		}
		bots = append(bots, map[string]any{"name": name, "items": bi})
	}
	hasStopped := false
	for _, id := range order {
		if info, ok := memberInfo[id]; ok && info.note == "已停止" {
			hasStopped = true
		}
	}
	status := roomProgressTopStatus(items, hasStopped, approvals, gateStopped)
	lead := nameFor(a.LeadID)
	if lead == "" {
		lead = nameFor(order[0])
	}
	appr := approvals
	if appr == nil {
		appr = []map[string]any{}
	}
	return map[string]any{
		"id": a.ID, "goal": a.Goal, "lead": lead, "status": status,
		"items": items, "bots": bots, "approvals": appr,
	}
}

// updateRoomProgress 接收协调者/lead 上报的显式任务清单（action collab_progress_update），
// 保存到当前进度锚点；后续顶层状态与完成勾选仍由后端结合审批/急停/轮次状态自动推进。
func (r *roomMessages) updateRoomProgress(actor roomActor, goal, lead string, items []collabProgressItem, bots []collabProgressBot) (map[string]any, error) {
	if _, ok := r.identity(actor); !ok {
		return nil, errors.New("approved actor required")
	}
	plan, err := roomNormalizeProgressPlan(goal, lead, items, bots)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st, e := r.loadState()
	if e != nil {
		return nil, e
	}
	all, e := r.load()
	if e != nil {
		return nil, e
	}
	nowMS := r.clock().UnixMilli()
	if st.Progress == nil {
		st.Progress = &collabProgressAnchor{
			ID: fmt.Sprintf("pt-plan-%d", len(all)+1), OriginSeq: uint64(len(all)), CreatedAtMS: nowMS,
		}
	}
	a := st.Progress
	if plan.Goal != "" {
		a.Goal = plan.Goal
	} else if a.Goal == "" && len(plan.Items) > 0 {
		a.Goal = limitRunes(plan.Items[0].Title, 200)
	}
	if a.Goal == "" {
		a.Goal = "协作任务"
	}
	if a.CreatedAtMS == 0 {
		a.CreatedAtMS = nowMS
	}
	if a.OriginSeq == 0 {
		a.OriginSeq = uint64(len(all))
	}
	a.Plan = plan
	leadName := strings.TrimSpace(plan.Lead)
	if leadName != "" {
		if id := r.memberIDByName(leadName); id != "" && id != r.owner {
			if a.LeadID == "" || a.LeadID == r.owner {
				a.LeadID = id
			}
		}
	}
	if a.LeadID == "" {
		a.LeadID = actor.ID
	}
	addMember := func(id string) {
		if id == "" || id == r.owner || hasString(a.Members, id) {
			return
		}
		a.Members = append(a.Members, id)
	}
	addMember(actor.ID)
	addMember(a.LeadID)
	for _, it := range plan.Items {
		for _, o := range it.Owners {
			if id := r.memberIDByName(o); id != "" {
				addMember(id)
			}
		}
	}
	for _, b := range plan.Bots {
		if id := r.memberIDByName(b.Name); id != "" {
			addMember(id)
		}
	}
	plan.UpdatedBy = actor.ID
	plan.UpdatedAtMS = nowMS
	if e = r.saveState(st); e != nil {
		return nil, e
	}
	return map[string]any{
		"ok": true, "updated": true, "goal": limitRunes(a.Goal, 200), "lead": plan.Lead,
		"items": len(plan.Items), "bots": len(plan.Bots),
	}, nil
}
