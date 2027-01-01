package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// BATCH15: 小程序任务审批（permission=ask 写入类连接器调用）的 action 后端。

func publicMiniApproval(rec miniApprovalRecord) map[string]any {
	kind := rec.Kind
	if kind == "" {
		kind = "connector_tool"
	}
	return map[string]any{
		"approval_id": rec.ID, "task_id": rec.TaskID, "connector_id": rec.ConnectorID, "tool": rec.Tool,
		"kind": kind, "actor": rec.Actor, "source": rec.Source,
		"permission": rec.Permission, "args_summary": rec.ArgsSummary, "status": rec.Status,
		"created_at_ms": rec.CreatedAtMS, "decided_at_ms": rec.DecidedAtMS, "finished_at_ms": rec.FinishedAtMS,
		"expires_at_ms": rec.ExpiresAtMS, "result_summary": rec.ResultSummary,
		"error_code": rec.ErrorCode, "error_message": rec.ErrorMessage,
	}
}

func (s *ecosystemService) actionMiniTaskApprovalList(raw json.RawMessage) (any, bool, error) {
	var in struct {
		TaskID string `json:"task_id"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	if s.approvals == nil {
		return nil, true, errors.New("approval_store_unavailable: 审批存储不可用")
	}
	rows, err := s.approvals.List(strings.TrimSpace(in.TaskID))
	if err != nil {
		return nil, true, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, publicMiniApproval(r))
	}
	return map[string]any{"ok": true, "approvals": out, "count": len(out)}, true, nil
}

func (s *ecosystemService) ApprovalDecide(ctx context.Context, approvalID, decision string) (miniApprovalRecord, error) {
	if s.approvals == nil {
		return miniApprovalRecord{}, &miniApprovalError{Code: "approval_store_unavailable", Message: "审批存储不可用"}
	}
	rec, err := s.approvals.Decide(ctx, approvalID, decision, func(callCtx context.Context, rec miniApprovalRecord, args json.RawMessage) (map[string]any, error) {
		kind := strings.TrimSpace(rec.Kind)
		if kind == "" {
			kind = "connector_tool"
		}
		if kind == "scheduled_task" {
			var in struct {
				ScheduleID string `json:"schedule_id"`
			}
			if e := json.Unmarshal(args, &in); e != nil {
				return nil, errors.New("invalid scheduled task approval args")
			}
			sid := strings.TrimSpace(in.ScheduleID)
			if sid == "" {
				sid = strings.TrimSpace(rec.TaskID)
			}
			if s.scheduleRunner == nil {
				return nil, errors.New("schedule_runner_unavailable：定时任务自动调度器未装配")
			}
			return s.scheduleRunner.runApprovedSchedule(callCtx, sid, rec.ID)
		}
		if kind == "connector_tool" {
			if s.connectors == nil {
				return nil, errors.New("connectors unavailable")
			}
			return s.connectors.executeTool(callCtx, rec.ConnectorID, rec.Tool, args)
		}
		actor := strings.TrimSpace(rec.Actor)
		if actor == "" {
			actor = "desktop"
		}
		// 已获主人批准：绕过权限门直接执行真实 action（不再次挂起审批）。
		out, handled, err := s.actionWithPermissionEx(callCtx, actor, rec.Tool, args, rec.TaskID, "", true)
		if err != nil {
			return nil, err
		}
		if !handled {
			return nil, errors.New("approved action is no longer available: " + rec.Tool)
		}
		res, ok := out.(map[string]any)
		if !ok {
			res = map[string]any{"ok": true, "result": out}
		}
		// 被批准的动作自身返回 blocked/failed 时视为执行失败，不假报成功。
		if okFlag, has := res["ok"].(bool); has && !okFlag {
			if msg, _ := res["message"].(string); msg != "" {
				return res, errors.New(msg)
			}
			if code, _ := res["error_code"].(string); code != "" {
				return res, errors.New(code)
			}
			return res, errors.New("approved action reported failure")
		}
		return res, nil
	})
	// BATCH18: 定时任务审批被拒绝或已超时：立即把调度任务回写为 cancelled，避免保持 Running 卡死。
	if s.scheduleRunner != nil && rec.Kind == "scheduled_task" {
		switch rec.Status {
		case "denied":
			s.scheduleRunner.handleApprovalClosed(rec.ID, "cancelled", "approval_denied：主人拒绝定时任务执行，未调用模型")
		case "expired":
			s.scheduleRunner.handleApprovalClosed(rec.ID, "cancelled", "approval_timeout：等待主人确认超时（10 分钟），未调用模型")
		}
	}
	if err != nil {
		var ae *miniApprovalError
		if errors.As(err, &ae) && ae.Code == "approval_execution_failed" && rec.Kind == "scheduled_task" {
			cause := ae.Message
			if ae.Record != nil && strings.TrimSpace(ae.Record.ErrorMessage) != "" {
				cause = ae.Record.ErrorMessage
			}
			return rec, &miniApprovalError{
				Code: ae.Code, Message: "审批已通过，但定时任务执行失败：" + limitRunes(cause, 300),
				Next:   "请查看定时任务列表中的 last_error 与模型/权限配置后重试，或等待下一次触发；失败结果已落盘，未假报成功",
				Record: ae.Record,
			}
		}
		return rec, err
	}
	return rec, nil
}

func (s *ecosystemService) actionMiniTaskApprovalDecide(raw json.RawMessage) (any, bool, error) {
	var in struct {
		ApprovalID string `json:"approval_id"`
		ID         string `json:"id"`
		Decision   string `json:"decision"`
	}
	if err := s.decode(raw, &in); err != nil {
		return nil, true, err
	}
	id := pickID(in.ApprovalID, in.ID)
	rec, err := s.ApprovalDecide(context.Background(), id, in.Decision)
	if err != nil {
		var ae *miniApprovalError
		if errors.As(err, &ae) {
			out := map[string]any{"ok": false, "error_code": ae.Code, "message": ae.Message, "next_step": ae.Next}
			if ae.Record != nil {
				out["approval"] = publicMiniApproval(*ae.Record)
			}
			return out, true, nil
		}
		return nil, true, err
	}
	return map[string]any{"ok": true, "approval": publicMiniApproval(rec)}, true, nil
}
