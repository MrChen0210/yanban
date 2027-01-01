package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

// BATCH15: 小程序任务审批桌面 HTTP 入口与云端状态回写。
// POST /migration/wechat/tasks/approval
//   {"action":"list","task_id":"可选"}
//   {"action":"decide","approval_id":"...","decision":"approve|deny"}

func (d *miniQRDesktop) ensureApprovalHook() {
	if d == nil || d.executor == nil || d.executor.eco == nil || d.executor.eco.approvals == nil {
		return
	}
	st := d.executor.eco.approvals
	st.mu.Lock()
	has := st.onChange != nil
	st.mu.Unlock()
	if !has {
		st.setOnChange(func(rec miniApprovalRecord, event string) {
			d.syncApprovalStatus(context.Background(), rec, event)
		})
	}
}

// syncApprovalStatus 把审批状态变化回写云端 mtask_update：
// waiting_approval → 云端状态 waiting_approval（触发确认订阅消息，云端按 task_id+event 幂等）；
// approved/executed → done；denied → cancelled；expired/failed → failed。
// 未登录/云端不可达时如实跳过（无本地假成功；本地审批记录仍保留真实状态）。
func (d *miniQRDesktop) syncApprovalStatus(ctx context.Context, rec miniApprovalRecord, event string) {
	if d == nil {
		return
	}
	// 通用桌面/生态动作审批（非小程序任务连接器审批）只保存在本机，不向云端任务回写。
	if kind := strings.TrimSpace(rec.Kind); kind != "" && kind != "connector_tool" {
		return
	}
	if strings.EqualFold(strings.TrimSpace(rec.Source), "room") {
		return
	}
	if strings.TrimSpace(rec.TaskID) == "" || strings.TrimSpace(rec.TaskID) == "desktop" {
		return
	}
	d.mu.Lock()
	sess, apiErr := d.requireWeChatLoginLocked()
	d.mu.Unlock()
	if apiErr != nil {
		return
	}
	svc, ok := d.svc.(miniTaskService)
	if !ok {
		return
	}
	nowMS := time.Now().UnixMilli()
	var status, detail, stepLabel, stepStatus, evType string
	switch event {
	case "waiting_approval":
		status = "waiting_approval"
		detail = "等待主人确认写入操作：" + rec.Tool + "（连接器 " + rec.ConnectorID + "）"
		stepLabel, stepStatus, evType = "等待主人确认写入操作", "waiting", "waiting_approval"
	case "approved":
		status = "done"
		detail = "主人已批准并执行写入操作：" + rec.Tool
		if rec.ResultSummary != "" {
			detail += "（" + rec.ResultSummary + "）"
		}
		stepLabel, stepStatus, evType = "主人批准并执行写入操作", "done", "completed"
	case "denied":
		status = "cancelled"
		detail = "主人拒绝了写入操作：" + rec.Tool + "，未执行上游调用"
		stepLabel, stepStatus, evType = "主人拒绝写入操作", "failed", "cancelled"
	case "expired":
		status = "failed"
		detail = "等待主人确认超时（10 分钟），写入操作未执行：" + rec.Tool
		stepLabel, stepStatus, evType = "审批超时", "failed", "failed"
	default: // failed / 其他异常
		status = "failed"
		detail = "审批通过但写入操作执行失败：" + rec.Tool
		if rec.ErrorMessage != "" {
			detail += "（" + rec.ErrorMessage + "）"
		}
		stepLabel, stepStatus, evType = "写入操作执行失败", "failed", "failed"
	}
	detail = limitRunes(detail, 500)
	payload := map[string]any{
		"task_id": rec.TaskID, "status": status, "result": detail,
		"steps":  []map[string]any{{"label": stepLabel, "status": stepStatus, "detail": detail}},
		"events": []map[string]any{{"type": evType, "at_ms": nowMS, "detail": detail}},
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, _ = svc.updateTask(cctx, sess.Access, payload)
}

func (d *miniQRDesktop) handleTaskApproval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "POST required", 405)
		return
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" {
		http.Error(w, "expected JSON", 415)
		return
	}
	var cmd struct {
		Action     string `json:"action"`
		TaskID     string `json:"task_id"`
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cmd); err != nil || dec.Decode(new(any)) != io.EOF {
		miniJSONError(w, 400, "invalid_request", "请求格式不正确", nil)
		return
	}
	d.mu.Lock()
	_, apiErr := d.requireWeChatLoginLocked()
	d.mu.Unlock()
	if apiErr != nil {
		miniJSONError(w, apiErr.Status, apiErr.Code, apiErr.Message, apiErr.Extra)
		return
	}
	if d.executor == nil || d.executor.eco == nil || d.executor.eco.approvals == nil {
		miniJSONError(w, 503, "approval_store_unavailable", "审批存储不可用，无法处理写入类操作确认", nil)
		return
	}
	d.ensureApprovalHook()
	eco := d.executor.eco
	switch strings.ToLower(strings.TrimSpace(cmd.Action)) {
	case "list":
		rows, err := eco.approvals.List(strings.TrimSpace(cmd.TaskID))
		if err != nil {
			miniJSONError(w, 500, "approval_list_failed", "读取审批列表失败："+err.Error(), nil)
			return
		}
		out := make([]map[string]any, 0, len(rows))
		for _, rec := range rows {
			out = append(out, publicMiniApproval(rec))
		}
		emitChat(w, map[string]any{"ok": true, "approvals": out, "count": len(out)})
	case "decide":
		rec, err := eco.ApprovalDecide(r.Context(), cmd.ApprovalID, cmd.Decision)
		if err != nil {
			var ae *miniApprovalError
			if errors.As(err, &ae) {
				status := 400
				switch ae.Code {
				case "approval_not_found":
					status = 404
				case "approval_not_pending", "approval_expired", "approval_args_unreadable":
					status = 409
				case "approval_execution_failed":
					status = 502
				}
				extra := map[string]any{"next_step": ae.Next}
				if ae.Record != nil {
					extra["approval"] = publicMiniApproval(*ae.Record)
				}
				miniJSONError(w, status, ae.Code, ae.Message, extra)
				return
			}
			miniJSONError(w, 500, "approval_decide_failed", "审批处理失败："+err.Error(), nil)
			return
		}
		emitChat(w, map[string]any{"ok": true, "approval": publicMiniApproval(rec)})
	default:
		miniJSONError(w, 400, "unknown_action", "action 仅支持 list 或 decide", nil)
	}
}
