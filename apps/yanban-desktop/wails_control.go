package main

// 电脑操控（定版规格）：
//   - 授权开关默认关；开关只代表授权，待命态零捕获（不截屏、无视频流、不注入键鼠）。
//   - 只有任务明确调用 begin 才进入操控态；Esc 或 stop 立即回待命。
//   - 危险动作先经确认门，确认前驱动层零调用。
//
// 驱动层：Windows 上用 PowerShell + user32 P/Invoke 真截屏/真注入（见
// windowsControlDriver）。这是跨平台可编译的过渡驱动；原生 syscall 驱动需要
// 独立的 _windows.go 文件替换 controlDriver 实现，状态机与接口不变，
// 差异与后续路径见 CONTROL-VOICE-NOTES.md。非 Windows 平台驱动如实报不可用，
// 不产生任何假状态。

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// ---- 状态机 ----

type controlPhase string

const (
	controlOff     controlPhase = "off"     // 未授权
	controlStandby controlPhase = "standby" // 已授权待命，零捕获
	controlActive  controlPhase = "active"  // 任务操控中
)

var (
	errControlNotAuthorized = errors.New("computer control is not authorized")
	errControlZeroCapture   = errors.New("standby: zero capture, no screenshot taken")
	errControlNotActive     = errors.New("computer control is not in an active task")
	errControlBusy          = errors.New("another computer control task is already active")
	errControlNeedsConfirm  = errors.New("dangerous action needs user confirmation")
	errControlNoPending     = errors.New("no such pending confirmation")
	errControlExpired       = errors.New("confirmation expired")
	errControlDriverDown    = errors.New("computer control driver unavailable on this platform")
)

// controlAction 是任务层提交的一次操控动作。
// Kind: move | click | double_click | scroll | type | key
// key 时 Key 为按键名或组合键（如 "enter"、"ctrl+s"、"alt+f4"）。
type controlAction struct {
	Kind   string `json:"kind"`
	X      int    `json:"x,omitempty"`
	Y      int    `json:"y,omitempty"`
	Button string `json:"button,omitempty"` // left | right | middle
	Delta  int    `json:"delta,omitempty"`  // scroll 档位，正上负下
	Text   string `json:"text,omitempty"`   // type 用
	Key    string `json:"key,omitempty"`    // key 用
}

// controlDriver 是平台驱动接口。状态机保证：待命/未授权/待确认时绝不调用它。
type controlDriver interface {
	Available() (bool, string)
	Capture(ctx context.Context) (png []byte, width, height int, err error)
	Do(ctx context.Context, a controlAction) error
	// WatchEsc 在用户按下 Esc 时调用 onEsc 一次；返回的 stop 必须可重复调用。
	WatchEsc(onEsc func()) (stop func(), err error)
}

type controlPending struct {
	ID        string        `json:"id"`
	Action    controlAction `json:"-"`
	Summary   string        `json:"summary"`
	ExpiresAt int64         `json:"expires_at_ms"`
}

type controlAuditEvent struct {
	At     int64  `json:"at_ms"`
	Event  string `json:"event"`
	Detail string `json:"detail,omitempty"`
}

type controlSnapshot struct {
	Authorized      bool                `json:"authorized"`
	Phase           controlPhase        `json:"phase"`
	TaskID          string              `json:"task_id,omitempty"`
	DriverAvailable bool                `json:"driver_available"`
	DriverReason    string              `json:"driver_reason,omitempty"`
	Capturing       bool                `json:"capturing"` // 恒为 false：本实现无持续捕获/视频流，截屏是单次动作
	Mode            string              `json:"mode"`      // plan|background|foreground|explain
	Paused          bool                `json:"paused"`
	Pending         *controlPending     `json:"pending,omitempty"`
	Audit           []controlAuditEvent `json:"audit,omitempty"`
}

type controlService struct {
	mu         sync.Mutex
	driver     controlDriver
	authorized bool   // 默认关
	mode       string // plan|background|foreground|explain，默认 foreground
	paused     bool   // 接管暂停：暂停期间截屏/键鼠一律拒绝
	phase      controlPhase
	taskID     string
	pending    *controlPending
	stopEsc    func()
	audit      []controlAuditEvent
	now        func() time.Time
	confirmTTL time.Duration
	// BATCH16: 全局权限偏好与审批存储（HTTP 控制入口同样受权限档约束）。
	prefs     *preferences
	approvals *miniApprovalStore
}

func newControlService(driver controlDriver) *controlService {
	if driver == nil {
		driver = newPlatformControlDriver()
	}
	return &controlService{
		driver: driver, phase: controlOff,
		now: time.Now, confirmTTL: 60 * time.Second,
	}
}

func (s *controlService) logLocked(event, detail string) {
	s.audit = append(s.audit, controlAuditEvent{At: s.now().UnixMilli(), Event: event, Detail: detail})
	if len(s.audit) > 128 {
		s.audit = append([]controlAuditEvent(nil), s.audit[len(s.audit)-128:]...)
	}
}

// SetAuthorized 是授权开关。打开只进待命（零捕获）；关闭时若在操控中立即停。
func (s *controlService) SetAuthorized(on bool) controlSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on && !s.authorized {
		s.authorized = true
		s.phase = controlStandby
		s.logLocked("authorize", "standby, zero capture")
	}
	if !on && s.authorized {
		s.stopLocked("authorization revoked")
		s.authorized = false
		s.phase = controlOff
		s.logLocked("revoke", "")
	}
	return s.snapshotLocked()
}

// BeginTask 只有任务明确调用才进操控态，并启动 Esc 监听。
func (s *controlService) BeginTask(taskID string) (controlSnapshot, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" || len(taskID) > 128 {
		return controlSnapshot{}, errors.New("task_id required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.authorized {
		return s.snapshotLocked(), errControlNotAuthorized
	}
	if s.phase == controlActive {
		return s.snapshotLocked(), errControlBusy
	}
	if ok, reason := s.driver.Available(); !ok {
		s.logLocked("begin_failed", reason)
		return s.snapshotLocked(), fmt.Errorf("%w: %s", errControlDriverDown, reason)
	}
	stop, err := s.driver.WatchEsc(func() { s.Stop("esc") })
	if err != nil {
		s.logLocked("begin_failed", "esc watcher: "+err.Error())
		return s.snapshotLocked(), fmt.Errorf("esc watcher unavailable, refusing to start control: %w", err)
	}
	s.stopEsc = stop
	s.phase = controlActive
	s.taskID = taskID
	s.logLocked("begin", taskID)
	return s.snapshotLocked(), nil
}

func (s *controlService) stopLocked(reason string) {
	if s.stopEsc != nil {
		s.stopEsc()
		s.stopEsc = nil
	}
	s.pending = nil
	s.paused = false
	if s.phase == controlActive {
		s.logLocked("stop", reason)
	}
	s.taskID = ""
	if s.authorized {
		s.phase = controlStandby
	} else {
		s.phase = controlOff
	}
}

// Stop 立即回待命（Esc、用户点停、任务结束都走这里）。可重复调用。
func (s *controlService) Stop(reason string) controlSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked(reason)
	return s.snapshotLocked()
}

// Capture 单次截屏。待命态直接拒绝且不调用驱动——这是零捕获的硬保证。
func (s *controlService) Capture(ctx context.Context) ([]byte, int, int, error) {
	if platformLockBlocksControl(s.prefs) {
		return nil, 0, 0, errors.New("会话已锁屏且「允许锁屏运行」为关闭，电脑操控已暂停")
	}
	if hit := platformBlockedAppHit(s.prefs); hit != "" {
		return nil, 0, 0, errors.New("前台应用「" + hit + "」在禁止列表中，研伴不会截屏或操作它")
	}
	s.mu.Lock()
	phase, authorized, mode, paused := s.phase, s.authorized, s.mode, s.paused
	s.mu.Unlock()
	if paused {
		return nil, 0, 0, errors.New("电脑操控已暂停接管；恢复后再截屏")
	}
	if mode == "explain" {
		return nil, 0, 0, errors.New("当前为「只讲解」模式，不截屏；切到只规划/后台/真鼠标键盘模式后再截屏")
	}
	if !authorized {
		return nil, 0, 0, errControlNotAuthorized
	}
	if phase != controlActive {
		return nil, 0, 0, errControlZeroCapture
	}
	png, w, h, err := s.driver.Capture(ctx)
	s.mu.Lock()
	if err != nil {
		s.logLocked("capture_failed", err.Error())
	} else {
		s.logLocked("capture", fmt.Sprintf("%dx%d %d bytes", w, h, len(png)))
	}
	s.mu.Unlock()
	return png, w, h, err
}

// classifyDangerous 判断动作是否必须先确认。宁可多问，不可漏放：
// 关窗/关机类组合键、疑似 shell 命令文本、右键菜单后的未知动作不在此列
// （右键本身不危险，危险在后续选择，由任务层逐动作提交时再判）。
func classifyDangerous(a controlAction) (bool, string) {
	switch a.Kind {
	case "key":
		k := strings.ToLower(strings.ReplaceAll(a.Key, " ", ""))
		for _, bad := range []string{"alt+f4", "ctrl+alt+delete", "ctrl+alt+del", "win+r", "win+x", "win+l", "alt+tab"} {
			if k == bad {
				return true, "组合键 " + a.Key
			}
		}
	case "type":
		t := strings.ToLower(a.Text)
		for _, pat := range []string{
			"rm -rf", "del /f", "del /s", "format ", "shutdown", "restart-computer",
			"stop-computer", "reg delete", "reg add", "powershell -enc", "powershell -e ",
			"curl ", "wget ", "invoke-expression", "iex(", "net user", "diskpart",
			"mkfs", "dd if=", ":(){", "chmod -r 777 /",
		} {
			if strings.Contains(t, pat) {
				return true, "疑似命令文本（" + pat + "）"
			}
		}
	}
	return false, ""
}

func validateControlAction(a controlAction) error {
	switch a.Kind {
	case "move", "click", "double_click":
		if a.X < 0 || a.Y < 0 || a.X > 16384 || a.Y > 16384 {
			return errors.New("coordinates out of range")
		}
		if a.Button != "" && a.Button != "left" && a.Button != "right" && a.Button != "middle" {
			return errors.New("invalid button")
		}
	case "scroll":
		if a.Delta == 0 || a.Delta > 100 || a.Delta < -100 {
			return errors.New("invalid scroll delta")
		}
	case "type":
		if a.Text == "" || len(a.Text) > 4096 {
			return errors.New("invalid text")
		}
	case "key":
		if a.Key == "" || len(a.Key) > 64 {
			return errors.New("invalid key")
		}
	default:
		return errors.New("unknown action kind")
	}
	return nil
}

func actionSummary(a controlAction) string {
	switch a.Kind {
	case "type":
		// 审计与确认框不回显全文，只报长度，避免把用户文本写进日志。
		return fmt.Sprintf("输入 %d 个字符", len([]rune(a.Text)))
	case "key":
		return "按键 " + a.Key
	case "click", "double_click":
		b := a.Button
		if b == "" {
			b = "left"
		}
		return fmt.Sprintf("%s %s (%d,%d)", a.Kind, b, a.X, a.Y)
	case "move":
		return fmt.Sprintf("移动鼠标 (%d,%d)", a.X, a.Y)
	case "scroll":
		return fmt.Sprintf("滚动 %d 档", a.Delta)
	}
	return a.Kind
}

// Perform 执行一个动作。危险动作不执行，生成待确认项并返回
// errControlNeedsConfirm + pending；驱动层在确认前零调用。
func (s *controlService) Perform(ctx context.Context, a controlAction) (*controlPending, error) {
	if platformLockBlocksControl(s.prefs) {
		return nil, errors.New("会话已锁屏且「允许锁屏运行」为关闭，电脑操控已暂停")
	}
	if hit := platformBlockedAppHit(s.prefs); hit != "" {
		return nil, errors.New("前台应用「" + hit + "」在禁止列表中，研伴不会操作它")
	}
	if err := validateControlAction(a); err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.paused {
		s.mu.Unlock()
		return nil, errors.New("电脑操控已暂停接管；恢复后再执行动作")
	}
	if s.mode == "plan" || s.mode == "explain" {
		mode := s.mode
		s.mu.Unlock()
		label := "只规划"
		if mode == "explain" {
			label = "只讲解"
		}
		return nil, errors.New("当前为「" + label + "」模式，不执行键鼠动作；切到后台/真鼠标键盘模式后再执行")
	}
	if !s.authorized {
		s.mu.Unlock()
		return nil, errControlNotAuthorized
	}
	if s.phase != controlActive {
		s.mu.Unlock()
		return nil, errControlNotActive
	}
	if dangerous, why := classifyDangerous(a); dangerous {
		id := make([]byte, 8)
		_, _ = rand.Read(id)
		p := &controlPending{
			ID: hex.EncodeToString(id), Action: a,
			Summary:   actionSummary(a) + "（" + why + "）",
			ExpiresAt: s.now().Add(s.confirmTTL).UnixMilli(),
		}
		s.pending = p
		s.logLocked("confirm_required", p.Summary)
		s.mu.Unlock()
		return p, errControlNeedsConfirm
	}
	s.mu.Unlock()
	return nil, s.doLocked(ctx, a)
}

func (s *controlService) doLocked(ctx context.Context, a controlAction) error {
	err := s.driver.Do(ctx, a)
	s.mu.Lock()
	if err != nil {
		s.logLocked("action_failed", actionSummary(a)+": "+err.Error())
	} else {
		s.logLocked("action", actionSummary(a))
	}
	s.mu.Unlock()
	return err
}

// Confirm 处理危险动作确认。approve=false 直接丢弃，驱动零调用；
// 过期或已停止（Esc 后 pending 已清）一律拒绝执行。
func (s *controlService) Confirm(ctx context.Context, id string, approve bool) error {
	s.mu.Lock()
	p := s.pending
	if p == nil || p.ID != id {
		s.mu.Unlock()
		return errControlNoPending
	}
	s.pending = nil
	if s.phase != controlActive {
		s.mu.Unlock()
		return errControlNotActive
	}
	if s.now().UnixMilli() > p.ExpiresAt {
		s.logLocked("confirm_expired", p.Summary)
		s.mu.Unlock()
		return errControlExpired
	}
	if !approve {
		s.logLocked("confirm_rejected", p.Summary)
		s.mu.Unlock()
		return nil
	}
	s.logLocked("confirm_approved", p.Summary)
	s.mu.Unlock()
	return s.doLocked(ctx, p.Action)
}

func (s *controlService) snapshotLocked() controlSnapshot {
	ok, reason := s.driver.Available()
	mode := s.mode
	if mode == "" {
		mode = "foreground"
	}
	snap := controlSnapshot{
		Authorized: s.authorized, Phase: s.phase, TaskID: s.taskID,
		Mode: mode, Paused: s.paused,
		DriverAvailable: ok, DriverReason: reason, Capturing: false,
		Audit: append([]controlAuditEvent(nil), s.audit...),
	}
	if s.pending != nil {
		p := *s.pending
		snap.Pending = &p
	}
	return snap
}

func (s *controlService) Snapshot() controlSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

// ---- HTTP 接口（与现有 /migration/* 风格一致）----

type controlRequest struct {
	Action  string        `json:"action"` // state|authorize|begin|stop|capture|perform|confirm
	Enabled *bool         `json:"enabled,omitempty"`
	TaskID  string        `json:"task_id,omitempty"`
	Perform controlAction `json:"perform,omitempty"`
	ID      string        `json:"id,omitempty"`
	Approve *bool         `json:"approve,omitempty"`
	Mode    string        `json:"mode,omitempty"`
	Paused  *bool         `json:"paused,omitempty"`
}

func (s *controlService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/migration/computer-control" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if media != "application/json" {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return
		}
		var q controlRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
		d.DisallowUnknownFields()
		if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		emit := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(err error) {
			emit(map[string]any{"ok": false, "error": err.Error(), "state": s.Snapshot()})
		}
		// BATCH16: 除只读 state、停止 stop、撤销授权、拒绝确认外，其余控制动作受权限档约束：
		// readonly 直接拒绝（驱动零调用）；ask 挂起审批，批准后才执行。
		act := strings.ToLower(strings.TrimSpace(q.Action))
		safeAlways := act == "state" || act == "stop" || act == "pause" || act == "stream_status" || act == "windows" || (act == "authorize" && q.Enabled != nil && !*q.Enabled) || (act == "confirm" && q.Approve != nil && !*q.Approve)
		if !safeAlways {
			mode, source := permAllowAll, "default"
			if s.prefs != nil {
				m, err := s.prefs.permissionMode()
				if err != nil {
					mode, source = permReadonly, "global_fail_closed"
				} else if n, ok := normalizePermission(m); ok {
					mode, source = n, "global"
				}
			}
			if mode == permReadonly {
				blocked := permissionBlocked("desktop_control:"+act, mode, source, "")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(blocked)
				return
			}
			if mode == permAsk {
				if s.approvals == nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_store_unavailable",
						"reason": "approval_store_unavailable", "permission": mode, "permission_source": source,
						"next_action": "retry", "next_step": "审批存储不可用，桌面控制动作未挂起也未执行；请重启研伴后重试",
					})
					return
				}
				rawArgs, _ := json.Marshal(q)
				rec, aerr := s.approvals.CreateForWithSource("desktop", "ecosystem_action", "desktop", "desktop", "", "desktop_control", rawArgs, mode)
				if aerr != nil {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"ok": false, "status": "blocked_by_policy", "executed": false, "error_code": "approval_create_failed",
						"reason": "approval_create_failed", "permission": mode, "permission_source": source,
						"next_action": "retry", "next_step": "审批挂起失败，桌面控制动作未执行：" + limitRunes(aerr.Error(), 160),
					})
					return
				}
				emit(map[string]any{
					"ok": true, "status": "waiting_approval", "executed": false, "approval_id": rec.ID,
					"expires_at_ms": rec.ExpiresAtMS, "args_summary": rec.ArgsSummary,
					"permission": mode, "permission_source": source, "next_action": "approve_or_deny",
					"next_step": "桌面控制动作已挂起等待主人确认；请在 10 分钟内调用 mini_task_approval_decide（approve/deny）；超时自动取消且不执行",
				})
				return
			}
		}
		switch q.Action {
		case "state":
			emit(map[string]any{"ok": true, "state": s.Snapshot()})
		case "authorize":
			if q.Enabled == nil {
				http.Error(w, "enabled required", http.StatusBadRequest)
				return
			}
			emit(map[string]any{"ok": true, "state": s.SetAuthorized(*q.Enabled)})
		case "begin":
			snap, err := s.BeginTask(q.TaskID)
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "state": snap})
		case "stop":
			emit(map[string]any{"ok": true, "state": s.Stop("user stop")})
		case "capture":
			png, width, height, err := s.Capture(r.Context())
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "width": width, "height": height,
				"png_base64": base64.StdEncoding.EncodeToString(png)})
		case "perform":
			pending, err := s.Perform(r.Context(), q.Perform)
			if errors.Is(err, errControlNeedsConfirm) {
				emit(map[string]any{"ok": false, "needs_confirmation": true,
					"pending": pending, "state": s.Snapshot()})
				return
			}
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "state": s.Snapshot()})
		case "confirm":
			if q.Approve == nil {
				http.Error(w, "approve required", http.StatusBadRequest)
				return
			}
			if err := s.Confirm(r.Context(), q.ID, *q.Approve); err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "state": s.Snapshot()})
		case "set_mode":
			snap, err := s.SetMode(q.Mode)
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "state": snap})
		case "pause":
			emit(map[string]any{"ok": true, "state": s.SetPaused(true)})
		case "resume":
			emit(map[string]any{"ok": true, "state": s.SetPaused(false)})
		case "stream_status":
			snap := s.Snapshot()
			emit(map[string]any{"ok": true, "streaming": false, "capturing": false,
				"phase": snap.Phase, "mode": snap.Mode, "paused": snap.Paused,
				"note": "无持续捕获/视频流；截屏是任务操控中的单次动作"})
		case "windows":
			windows, err := s.ListWindows(r.Context())
			if err != nil {
				fail(err)
				return
			}
			emit(map[string]any{"ok": true, "windows": windows})
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})
}

// ---- 平台驱动 ----

func newPlatformControlDriver() controlDriver {
	if runtime.GOOS == "windows" {
		return &windowsControlDriver{}
	}
	return unavailableControlDriver{reason: "computer control driver only implemented on Windows (current: " + runtime.GOOS + ")"}
}

type unavailableControlDriver struct{ reason string }

func (d unavailableControlDriver) Available() (bool, string) { return false, d.reason }
func (d unavailableControlDriver) Capture(context.Context) ([]byte, int, int, error) {
	return nil, 0, 0, errControlDriverDown
}
func (d unavailableControlDriver) Do(context.Context, controlAction) error {
	return errControlDriverDown
}
func (d unavailableControlDriver) WatchEsc(func()) (func(), error) {
	return nil, errControlDriverDown
}

// windowsControlDriver：PowerShell + user32 P/Invoke 真实现。
// 每次动作起一个短命 powershell 进程（EncodedCommand 避免引号注入；
// 文本经环境变量传递，不进命令行）。截屏写临时 PNG 后立即读回并删除。
type windowsControlDriver struct {
	powershell string // 可注入，默认 powershell.exe
}

func (d *windowsControlDriver) exe() string {
	if d.powershell != "" {
		return d.powershell
	}
	return "powershell.exe"
}

func (d *windowsControlDriver) Available() (bool, string) {
	if runtime.GOOS != "windows" {
		return false, "not windows"
	}
	if _, err := exec.LookPath(d.exe()); err != nil {
		return false, "powershell.exe not found"
	}
	return true, ""
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[i*2] = byte(c)
		b[i*2+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func (d *windowsControlDriver) newCommand(ctx context.Context, script string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, d.exe(), "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	hideConsole(cmd)
	return cmd
}

func (d *windowsControlDriver) run(ctx context.Context, script string, env ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := d.newCommand(ctx, script)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell driver: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

const controlCaptureScript = `
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$b=[System.Windows.Forms.SystemInformation]::VirtualScreen
$bmp=New-Object System.Drawing.Bitmap($b.Width,$b.Height)
$g=[System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen($b.X,$b.Y,0,0,$bmp.Size)
$bmp.Save($env:YANBAN_CTL_TMP,[System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose();$bmp.Dispose()
Write-Output "$($b.Width)x$($b.Height)"
`

func (d *windowsControlDriver) Capture(ctx context.Context) ([]byte, int, int, error) {
	f, err := os.CreateTemp("", "yanban-ctl-*.png")
	if err != nil {
		return nil, 0, 0, err
	}
	path := f.Name()
	_ = f.Close()
	defer os.Remove(path)
	// 用 run 的变体拿 stdout 解析尺寸
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := d.newCommand(ctx2, controlCaptureScript)
	cmd.Env = append(os.Environ(), "YANBAN_CTL_TMP="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, 0, 0, fmt.Errorf("capture: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var w, h int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%dx%d", &w, &h); err != nil || w <= 0 || h <= 0 {
		return nil, 0, 0, fmt.Errorf("capture: bad size %q", strings.TrimSpace(string(out)))
	}
	png, err := os.ReadFile(path)
	if err != nil || len(png) == 0 {
		return nil, 0, 0, fmt.Errorf("capture: empty image")
	}
	return png, w, h, nil
}

// user32 P/Invoke 前导（C#）。SendInput 做 Unicode 文本注入（中文可用），
// mouse_event/keybd_event 做鼠标与功能键。
const controlNativePreamble = `
$ErrorActionPreference='Stop'
$ProgressPreference='SilentlyContinue'
Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public static class YanbanCtl {
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x,int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint f,int dx,int dy,int data,IntPtr extra);
  [DllImport("user32.dll")] public static extern void keybd_event(byte vk,byte scan,uint flags,IntPtr extra);
  [DllImport("user32.dll")] public static extern short GetAsyncKeyState(int vk);
  [StructLayout(LayoutKind.Sequential)] public struct INPUT { public uint type; public KEYBDINPUT ki; }
  [StructLayout(LayoutKind.Sequential)] public struct KEYBDINPUT { public ushort wVk; public ushort wScan; public uint dwFlags; public uint time; public IntPtr dwExtraInfo; }
  [DllImport("user32.dll")] public static extern uint SendInput(uint n, INPUT[] inputs, int size);
  public static void TypeUnicode(string s){
    foreach(char c in s){
      var down=new INPUT{type=1,ki=new KEYBDINPUT{wVk=0,wScan=(ushort)c,dwFlags=0x0004}};
      var up=new INPUT{type=1,ki=new KEYBDINPUT{wVk=0,wScan=(ushort)c,dwFlags=0x0004|0x0002}};
      SendInput(1,new[]{down},Marshal.SizeOf(typeof(INPUT)));
      SendInput(1,new[]{up},Marshal.SizeOf(typeof(INPUT)));
    }
  }
}
"@
`

var controlVK = map[string]byte{
	"enter": 0x0D, "esc": 0x1B, "escape": 0x1B, "tab": 0x09, "space": 0x20,
	"backspace": 0x08, "delete": 0x2E, "insert": 0x2D, "home": 0x24, "end": 0x23,
	"pageup": 0x21, "pagedown": 0x22, "up": 0x26, "down": 0x28, "left": 0x25, "right": 0x27,
	"ctrl": 0x11, "control": 0x11, "alt": 0x12, "shift": 0x10, "win": 0x5B,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73, "f5": 0x74, "f6": 0x75,
	"f7": 0x76, "f8": 0x77, "f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
}

func vkFor(part string) (byte, bool) {
	part = strings.ToLower(strings.TrimSpace(part))
	if vk, ok := controlVK[part]; ok {
		return vk, true
	}
	if len(part) == 1 {
		c := part[0]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			return byte(strings.ToUpper(part)[0]), true
		}
	}
	return 0, false
}

func (d *windowsControlDriver) Do(ctx context.Context, a controlAction) error {
	var body string
	var env []string
	switch a.Kind {
	case "move":
		body = fmt.Sprintf("[YanbanCtl]::SetCursorPos(%d,%d)|Out-Null", a.X, a.Y)
	case "click", "double_click":
		down, up := uint32(0x0002), uint32(0x0004) // left
		switch a.Button {
		case "right":
			down, up = 0x0008, 0x0010
		case "middle":
			down, up = 0x0020, 0x0040
		}
		n := 1
		if a.Kind == "double_click" {
			n = 2
		}
		body = fmt.Sprintf("[YanbanCtl]::SetCursorPos(%d,%d)|Out-Null;Start-Sleep -Milliseconds 30;"+
			"for($i=0;$i -lt %d;$i++){[YanbanCtl]::mouse_event(%d,0,0,0,[IntPtr]::Zero);"+
			"Start-Sleep -Milliseconds 40;[YanbanCtl]::mouse_event(%d,0,0,0,[IntPtr]::Zero);"+
			"Start-Sleep -Milliseconds 60}", a.X, a.Y, n, down, up)
	case "scroll":
		body = fmt.Sprintf("[YanbanCtl]::mouse_event(0x0800,0,0,%d,[IntPtr]::Zero)", a.Delta*120)
	case "type":
		env = append(env, "YANBAN_CTL_TEXT="+a.Text)
		body = "[YanbanCtl]::TypeUnicode($env:YANBAN_CTL_TEXT)"
	case "key":
		parts := strings.Split(a.Key, "+")
		var vks []byte
		for _, p := range parts {
			vk, ok := vkFor(p)
			if !ok {
				return fmt.Errorf("unsupported key %q", p)
			}
			vks = append(vks, vk)
		}
		var sb strings.Builder
		for _, vk := range vks {
			fmt.Fprintf(&sb, "[YanbanCtl]::keybd_event(%d,0,0,[IntPtr]::Zero);", vk)
		}
		sb.WriteString("Start-Sleep -Milliseconds 40;")
		for i := len(vks) - 1; i >= 0; i-- {
			fmt.Fprintf(&sb, "[YanbanCtl]::keybd_event(%d,0,2,[IntPtr]::Zero);", vks[i])
		}
		body = sb.String()
	default:
		return errors.New("unknown action kind")
	}
	return d.run(ctx, controlNativePreamble+body, env...)
}

// WatchEsc 起一个轮询 GetAsyncKeyState(VK_ESCAPE) 的短命进程，
// 按下即输出一行 ESC 并退出；stop 直接杀进程。
func (d *windowsControlDriver) WatchEsc(onEsc func()) (func(), error) {
	script := controlNativePreamble + `
while($true){
  if(([YanbanCtl]::GetAsyncKeyState(0x1B) -band 0x8000) -ne 0){ Write-Output 'ESC'; break }
  Start-Sleep -Milliseconds 50
}`
	cmd := exec.Command(d.exe(), "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	hideConsole(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill() // Wait 由下方 goroutine 统一回收
			}
		})
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == "ESC" {
				onEsc()
				return
			}
		}
	}()
	// 进程若立即退出（如 Add-Type 失败），视为监听不可用，拒绝进入操控态。
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return nil, fmt.Errorf("esc watcher exited immediately: %v", err)
	case <-time.After(600 * time.Millisecond):
	}
	// 正常存活后，把 Wait 的回收交给 stop；done 通道无人读也无妨（缓冲 1）。
	return stop, nil
}
