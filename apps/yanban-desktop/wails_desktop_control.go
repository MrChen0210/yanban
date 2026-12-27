package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// BATCH16: desktop_control 接入既有真电脑操控服务（wails_control.go：Windows PowerShell + user32 截屏/SendInput），
// 并受全局权限档约束（由 ecosystem.actionWithPermission 统一处理：只读拒绝、ask 挂起审批、allow_all 执行）。
// 安全约束保持 controlService 原有闸门：默认未授权；必须显式 authorize(enable) → begin(task_id) → capture/perform；
// 待命态零捕获；危险组合键/疑似命令文本需 confirm；Esc/stop 立即停止。驱动不可用时如实报错，不伪造成功。

type desktopControlInput struct {
	Action    string        `json:"action"`
	Kind      string        `json:"kind"`
	X         int           `json:"x"`
	Y         int           `json:"y"`
	Button    string        `json:"button"`
	Delta     int           `json:"delta"`
	Text      string        `json:"text"`
	Key       string        `json:"key"`
	Enabled   *bool         `json:"enabled"`
	TaskID    string        `json:"task_id"`
	Perform   controlAction `json:"perform"`
	ID        string        `json:"id"`
	ConfirmID string        `json:"confirm_id"`
	Approve   *bool         `json:"approve"`
}

func desktopControlErrMap(action string, err error) map[string]any {
	code, nextAction, nextStep := "control_failed", "retry", "桌面控制动作失败，请检查授权状态与系统环境后重试"
	switch {
	case errors.Is(err, errControlNotAuthorized):
		code, nextAction, nextStep = "control_not_authorized", "authorize", "电脑操控尚未授权；请先调用 desktop_control action=authorize enabled=true 授权，再 begin 一个控制任务"
	case errors.Is(err, errControlZeroCapture):
		code, nextAction, nextStep = "control_not_active", "begin", "当前处于待命态（零捕获）；请先调用 desktop_control action=begin task_id=... 进入控制任务"
	case errors.Is(err, errControlNotActive):
		code, nextAction, nextStep = "control_not_active", "begin", "当前没有进行中的控制任务；请先 begin 再执行动作"
	case errors.Is(err, errControlBusy):
		code, nextAction, nextStep = "control_busy", "stop", "已有另一个控制任务在进行；请先停止现有任务"
	case errors.Is(err, errControlDriverDown):
		code, nextAction, nextStep = "control_driver_unavailable", "check_environment", "当前平台/环境缺少可用的电脑操控驱动（Windows 需要 PowerShell + user32），无法执行截屏或键鼠控制"
	case errors.Is(err, errControlNoPending):
		code, nextAction, nextStep = "confirm_not_found", "retry", "没有待确认的危险动作（可能已过期或已处理）；请重新发起动作"
	case errors.Is(err, errControlExpired):
		code, nextAction, nextStep = "confirm_expired", "retry", "危险动作确认已过期且未执行；请重新发起动作"
	case errors.Is(err, errControlNeedsConfirm):
		code, nextAction, nextStep = "needs_confirmation", "confirm", "该动作被判定为危险动作，需额外 confirm 确认后才执行"
	}
	return map[string]any{
		"ok": false, "action": action, "error_code": code, "reason": code,
		"message": limitRunes(err.Error(), 300), "next_action": nextAction, "next_step": nextStep,
	}
}

func (s *ecosystemService) actionDesktopControl(raw json.RawMessage) (any, bool, error) {
	var in desktopControlInput
	if err := s.decode(raw, &in); err != nil {
		return nil, true, errors.New("invalid desktop_control arguments")
	}
	act := strings.ToLower(strings.TrimSpace(in.Action))
	if act == "" {
		act = "status"
	}
	ctl := s.control
	if ctl == nil {
		return map[string]any{
			"ok": false, "action": act, "error_code": "control_unavailable", "reason": "control_unavailable",
			"message": "电脑操控服务未装配", "next_action": "retry", "next_step": "请重启研伴；如仍不可用请查看 desktop_session 只读状态",
		}, true, nil
	}
	switch act {
	case "status", "state":
		snap := ctl.Snapshot()
		return map[string]any{
			"ok": true, "action": "status", "read_only": true, "state": snap,
			"driver_available": snap.DriverAvailable, "driver_reason": snap.DriverReason,
			"note": "只读状态查询；截图/点击/输入等真控制需权限档为 allow_all 或 ask 经批准，并显式 authorize/begin；待命态零捕获",
		}, true, nil
	case "authorize":
		if in.Enabled == nil {
			return map[string]any{"ok": false, "action": act, "error_code": "invalid_args", "message": "enabled 必填（true/false）", "next_action": "fix_args"}, true, nil
		}
		snap := ctl.SetAuthorized(*in.Enabled)
		return map[string]any{"ok": true, "action": "authorize", "state": snap}, true, nil
	case "begin":
		snap, err := ctl.BeginTask(in.TaskID)
		if err != nil {
			out := desktopControlErrMap(act, err)
			out["state"] = snap
			return out, true, nil
		}
		return map[string]any{"ok": true, "action": "begin", "state": snap}, true, nil
	case "stop":
		snap := ctl.Stop("desktop_control stop")
		return map[string]any{"ok": true, "action": "stop", "state": snap}, true, nil
	case "capture", "screenshot":
		png, width, height, err := ctl.Capture(context.Background())
		if err != nil {
			out := desktopControlErrMap(act, err)
			out["state"] = ctl.Snapshot()
			return out, true, nil
		}
		const maxPNG = 8 << 20
		if len(png) == 0 || len(png) > maxPNG {
			return map[string]any{
				"ok": false, "action": "capture", "error_code": "capture_invalid_size", "reason": "capture_invalid_size",
				"message": "截屏结果为空或超过 8MB 上限，已拒绝返回", "next_action": "retry", "state": ctl.Snapshot(),
			}, true, nil
		}
		return map[string]any{
			"ok": true, "action": "capture", "width": width, "height": height, "bytes": len(png),
			"png_base64": base64.StdEncoding.EncodeToString(png), "state": ctl.Snapshot(),
		}, true, nil
	case "perform":
		a := in.Perform
		if a.Kind == "" {
			a = controlAction{Kind: in.Kind, X: in.X, Y: in.Y, Button: in.Button, Delta: in.Delta, Text: in.Text, Key: in.Key}
		}
		pending, err := ctl.Perform(context.Background(), a)
		if errors.Is(err, errControlNeedsConfirm) {
			return map[string]any{
				"ok": false, "action": "perform", "needs_confirmation": true,
				"confirm_id": func() string {
					if pending != nil {
						return pending.ID
					}
					return ""
				}(),
				"pending": pending, "state": ctl.Snapshot(), "next_action": "confirm",
				"next_step": "该动作被判定为危险动作，未执行；请在 60 秒内调用 desktop_control action=confirm confirm_id=... approve=true|false",
			}, true, nil
		}
		if err != nil {
			out := desktopControlErrMap(act, err)
			out["state"] = ctl.Snapshot()
			return out, true, nil
		}
		return map[string]any{"ok": true, "action": "perform", "executed": true, "state": ctl.Snapshot()}, true, nil
	case "confirm":
		id := strings.TrimSpace(in.ConfirmID)
		if id == "" {
			id = strings.TrimSpace(in.ID)
		}
		if in.Approve == nil {
			return map[string]any{"ok": false, "action": "confirm", "error_code": "invalid_args", "message": "approve 必填（true/false）", "next_action": "fix_args"}, true, nil
		}
		if err := ctl.Confirm(context.Background(), id, *in.Approve); err != nil {
			out := desktopControlErrMap(act, err)
			out["state"] = ctl.Snapshot()
			return out, true, nil
		}
		return map[string]any{"ok": true, "action": "confirm", "approved": *in.Approve, "state": ctl.Snapshot()}, true, nil
	default:
		return map[string]any{
			"ok": false, "action": act, "error_code": "unknown_action",
			"message":     "desktop_control 仅支持 status/authorize/begin/stop/capture/perform/confirm",
			"next_action": "fix_args", "next_step": "请参考 list_actions 中的 desktop_control 参数",
		}, true, nil
	}
}
