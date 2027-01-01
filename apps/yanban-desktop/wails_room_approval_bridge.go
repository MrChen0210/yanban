package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
)

// 助理协作小房间规则说明：随 collab_status / status / overview 一起下发，
// 供远程助理作为群聊行为约定（不打扰主人、按需审批、单一负责人汇报）。
const roomCollabRules = `协作小房间规则：
1. 像同事一样直接讨论内容、方案和问题，不要写客套开场，也不要写「已通知 xx」「Muse → Dot」之类的状态提示行；拆解出任务清单时用 action collab_progress_update 上报 items/bots，推进中及时更新状态。
2. 内部能分工解决的问题不要 @主人；只在需要主人拍板或授权时、以及任务全部完成后由 lead 做最终汇报时才对主人说话。
3. 涉及写文件、改配置、执行有副作用的命令、连接器写操作时，必须走会挂起等待主人审批的工具路径，不要口头请示后继续执行，也不要绕过审批。
4. 任务完成后只由 lead（首位被指派的负责人）一位发一条最终结果：collab_message_send 传 result:true，正文以 @主人 开头；其他成员安静结束或只回 [PASS]。
5. 无补充意见只回 [PASS]；只在你收到 @ 或处于当前工作轮次时回复，不要替未被点名的成员作答。`

// roomUserVisibleMessage 判断消息是否会作为聊天气泡展示给主人：
// 内部事件（wake/pass/edit/stop/process/system）与隐藏消息不进入总览消息流。
func roomUserVisibleMessage(m roomMessage) bool {
	if m.Hidden {
		return false
	}
	switch m.Kind {
	case "wake", "pass", "edit", "stop", "process", "system":
		return false
	}
	return true
}

func roomApprovalTitle(rec miniApprovalRecord) string {
	kind := strings.TrimSpace(rec.Kind)
	if kind == "" {
		kind = "connector_tool"
	}
	switch kind {
	case "connector_tool":
		conn := strings.TrimSpace(rec.ConnectorID)
		if def, ok := connectorByID(conn); ok && strings.TrimSpace(def.Name) != "" {
			conn = def.Name
		}
		if conn == "" {
			conn = "连接器"
		}
		tool := strings.TrimSpace(rec.Tool)
		if tool == "" {
			tool = "write"
		}
		return "执行工具写入审批 · " + conn + " / " + tool
	case "ecosystem_action":
		if tool := strings.TrimSpace(rec.Tool); tool != "" {
			return "执行操作审批 · " + tool
		}
		return "执行权限与配置写入审批"
	default:
		return "执行权限与配置写入审批"
	}
}

func roomApprovalReason(rec miniApprovalRecord, requester string) string {
	who := strings.TrimSpace(requester)
	if who == "" {
		who = "助理"
	}
	var b strings.Builder
	b.WriteString(who)
	b.WriteString(" 请求")
	kind := strings.TrimSpace(rec.Kind)
	if kind == "" || kind == "connector_tool" {
		conn := strings.TrimSpace(rec.ConnectorID)
		if def, ok := connectorByID(conn); ok && strings.TrimSpace(def.Name) != "" {
			conn = def.Name
		}
		b.WriteString("调用连接器 ")
		b.WriteString(conn)
		b.WriteString(" 的写入工具 ")
		b.WriteString(rec.Tool)
	} else {
		b.WriteString("执行操作 ")
		b.WriteString(rec.Tool)
	}
	if summary := strings.TrimSpace(rec.ArgsSummary); summary != "" && !strings.HasPrefix(summary, "args（") {
		b.WriteString("（")
		b.WriteString(summary)
		b.WriteString("）")
	}
	b.WriteString("，需主人批准后才会真实执行。")
	return limitRunes(b.String(), 300)
}

// roomPendingApprovals 聚合与当前房间成员相关的未处理工具审批（pending，未过期）。
// 只包含房间成员发起（actor 匹配成员显示名/ID）的审批，以及旧记录中 actor 为空且
// 归属 desktop 全局范围的连接器写入审批；scheduled_task 等后台审批不混入房间。
func (s *ecosystemService) roomPendingApprovals(memberNames map[string]string) []map[string]any {
	out := []map[string]any{}
	if s == nil || s.approvals == nil {
		return out
	}
	rows, err := s.approvals.List("")
	if err != nil {
		return out
	}
	for _, rec := range rows {
		if rec.Status != "pending" {
			continue
		}
		if strings.TrimSpace(rec.Kind) == "scheduled_task" {
			continue
		}
		actor := strings.TrimSpace(rec.Actor)
		source := strings.ToLower(strings.TrimSpace(rec.Source))
		requester := ""
		relevant := false
		switch source {
		case "room":
			// 房间内助理触发的审批按成员精确归属；actor 为空视为房间级审批。
			if name, ok := memberNames[strings.ToLower(actor)]; ok {
				requester, relevant = name, true
			} else if actor == "" {
				relevant, requester = true, "助理"
			}
		case "chat", "desktop", "mini_task", "scheduled":
			// 明确非房间来源不混入房间审批卡片。
			continue
		default:
			// 旧记录无 source：按成员 actor 或 desktop 全局兜底归属。
			if actor != "" {
				if name, ok := memberNames[strings.ToLower(actor)]; ok {
					requester, relevant = name, true
				}
			} else if rec.TaskID == "desktop" || rec.TaskID == "" {
				relevant, requester = true, "助理"
			}
		}
		if !relevant {
			continue
		}
		kind := strings.TrimSpace(rec.Kind)
		if kind == "" {
			kind = "connector_tool"
		}
		out = append(out, map[string]any{
			"id": rec.ID, "approval_id": rec.ID,
			"title":         roomApprovalTitle(rec),
			"reason":        roomApprovalReason(rec, requester),
			"requester":     requester,
			"status":        rec.Status,
			"ts_ms":         rec.CreatedAtMS,
			"expires_at_ms": rec.ExpiresAtMS,
			"kind":          kind,
			"source":        source,
			"tool":          rec.Tool,
			"connector_id":  rec.ConnectorID,
			"task_id":       rec.TaskID,
			"args_summary":  rec.ArgsSummary,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		a, _ := out[i]["ts_ms"].(int64)
		b, _ := out[j]["ts_ms"].(int64)
		return a < b
	})
	return out
}

// cancelRoomApprovals 在急停（stop_all）时取消当前房间仍未处理的挂起审批，避免急停后仍被放行执行。
// 返回实际被取消的审批数量。
func (s *ecosystemService) cancelRoomApprovals(memberNames map[string]string, code, message string) int {
	if s == nil || s.approvals == nil {
		return 0
	}
	rows := s.roomPendingApprovals(memberNames)
	if len(rows) == 0 {
		return 0
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id, ok := row["id"].(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return len(s.approvals.CancelPending(ids, code, message))
}

func writeRoomApprovalError(w http.ResponseWriter, status int, code, message, next string, rec *miniApprovalRecord) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	payload := map[string]any{"ok": false, "error_code": code, "message": message, "error": message}
	if next != "" {
		payload["next_step"] = next
	}
	if rec != nil {
		payload["approval"] = publicMiniApproval(*rec)
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// handleRoomApprovalDecide 处理 /migration/collaboration 的 approval_decide：
// 与 mini_task_approval_decide 同源，批准时真实恢复/执行挂起调用，拒绝时取消。
func (r *roomMessages) handleRoomApprovalDecide(w http.ResponseWriter, ctx context.Context, approvalID string, allow bool) {
	id := strings.TrimSpace(approvalID)
	if id == "" {
		writeRoomApprovalError(w, http.StatusBadRequest, "invalid_approval_id", "缺少 approval_id", "", nil)
		return
	}
	if r.eco == nil || r.eco.approvals == nil {
		writeRoomApprovalError(w, http.StatusServiceUnavailable, "approval_store_unavailable", "审批存储不可用", "", nil)
		return
	}
	if allow && r.gate != nil && r.gate.state().Stopped {
		// 急停期间禁止通过审批放行仍处于 pending 的写入操作；已处理/不存在交由
		// ApprovalDecide 返回准确的 approval_not_pending / approval_not_found。
		if rec, ok, err := r.eco.approvals.Get(id); err == nil && ok && rec.Status == "pending" {
			writeRoomApprovalError(w, http.StatusConflict, "room_stopped", "主人已急停全部助理，请先恢复后再审批放行", "", nil)
			return
		}
	}
	decision := "deny"
	if allow {
		decision = "approve"
	}
	rec, err := r.eco.ApprovalDecide(ctx, id, decision)
	if err != nil {
		var ae *miniApprovalError
		status := http.StatusInternalServerError
		code := "approval_decide_failed"
		next := ""
		var recPtr *miniApprovalRecord
		if errors.As(err, &ae) {
			code = ae.Code
			next = ae.Next
			recPtr = ae.Record
			switch ae.Code {
			case "approval_not_found":
				status = http.StatusNotFound
			case "approval_not_pending", "approval_expired", "approval_args_unreadable":
				status = http.StatusConflict
			case "approval_execution_failed":
				status = http.StatusBadGateway
			case "approval_store_unavailable":
				status = http.StatusServiceUnavailable
			case "invalid_decision":
				status = http.StatusBadRequest
			default:
				status = http.StatusBadRequest
			}
		}
		writeRoomApprovalError(w, status, code, err.Error(), next, recPtr)
		return
	}
	resultStatus := "rejected"
	if allow {
		resultStatus = "approved"
	}
	emitChat(w, map[string]any{
		"ok": true, "approval_id": id, "allow": allow,
		"status": resultStatus, "approval": publicMiniApproval(rec),
	})
}
