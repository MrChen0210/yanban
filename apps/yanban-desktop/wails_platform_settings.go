package main

// 平台设置副作用（Rust crates/yanban-core/src/platform_settings.rs 的
// Go 重写）：HKCU Run 开机自启、引用计数的防休眠、Windows 会话锁屏检测。
// 偏好保存后经本文件同步到 OS；代理/锁屏门控/通知/文件关联在
// wails_platform_switches.go。Windows 实现在
// wails_platform_settings_windows.go，非 Windows 为空操作（与 Rust cfg 一致）。
// HTTP 面：POST /migration/platform-settings {action: status|apply}；
// 另拦截 PUT /migration/preferences，保存成功后把新值同步到 OS。

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
)

var platformPreventSleepEnabled atomic.Bool
var platformActiveTasks atomic.Int64

// platformSetPreventSleep 设置防休眠偏好；OS 请求只在至少一个任务真在
// 运行时持有（platformTaskStarted/Finished 引用计数）。
func platformSetPreventSleep(enabled bool) {
	platformPreventSleepEnabled.Store(enabled)
	platformEnsureSleepGuard()
}

func platformTaskStarted() {
	platformActiveTasks.Add(1)
	platformEnsureSleepGuard()
}

func platformTaskFinished() {
	for {
		n := platformActiveTasks.Load()
		if n <= 0 {
			return
		}
		if platformActiveTasks.CompareAndSwap(n, n-1) {
			return
		}
	}
}

func platformActiveTaskCount() int64 { return platformActiveTasks.Load() }

func platformPreventSleepOn() bool { return platformPreventSleepEnabled.Load() }

// platformToolsShouldPause 「锁屏运行」关时，锁屏期间新工具工作等待。
func platformToolsShouldPause(lockRun string) bool {
	return lockRun == "off" && platformSessionLocked()
}

func platformBoolValue(v *bool, fallback bool) bool {
	if v == nil {
		return fallback
	}
	return *v
}

// platformApplySettings 把偏好同步到 OS（启动时与保存设置后调用）：
// 防休眠、开机自启、网络代理、文件默认打开方式。任一项失败不阻断
// 其余项，返回第一个错误供启动日志/界面如实提示。
func platformApplySettings(v settings) error {
	platformSetPreventSleep(platformBoolValue(v.PreventSleep, true))
	var firstErr error
	if err := platformSetAutoStart(platformBoolValue(v.AutoStart, false)); err != nil {
		firstErr = err
	}
	if err := platformApplyProxy(v); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := platformApplyFileAssociation(v); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

func platformApplyFromPrefs(prefs *preferences) error {
	if prefs == nil {
		return nil
	}
	prefs.mu.Lock()
	v, err := prefs.read()
	prefs.mu.Unlock()
	if err != nil {
		return err
	}
	return platformApplySettings(v)
}

func platformStatusJSON() map[string]any {
	autoStart, autoStartErr := platformAutoStartEnabled()
	status := map[string]any{
		"ok":            true,
		"locked":        platformSessionLocked(),
		"active_tasks":  platformActiveTaskCount(),
		"sleep_guard":   platformPreventSleepOn(),
		"auto_start":    autoStart,
		"prevent_sleep": platformPreventSleepOn(),
	}
	if autoStartErr != nil {
		status["auto_start_error"] = autoStartErr.Error()
	}
	return status
}

// platformSettingsMiddleware 处理 /migration/platform-settings，并拦截
// PUT /migration/preferences：内层保存成功（2xx）后把 auto_start/
// prevent_sleep 同步到 OS，不改 wails_store.go。
func platformSettingsMiddleware(prefs *preferences) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/migration/preferences" && r.Method == http.MethodPut {
				rec := &platformResponseRecorder{header: http.Header{}, status: http.StatusOK}
				next.ServeHTTP(rec, r)
				for k, values := range rec.header {
					w.Header()[k] = append([]string{}, values...)
				}
				w.WriteHeader(rec.status)
				_, _ = w.Write(rec.body)
				if rec.status >= 200 && rec.status < 300 {
					_ = platformApplyFromPrefs(prefs)
				}
				return
			}
			if r.URL.Path != "/migration/platform-settings" {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if r.Method == http.MethodGet {
				emitChat(w, platformStatusJSON())
				return
			}
			if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "POST JSON required", http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				Action       string `json:"action"`
				AutoStart    *bool  `json:"auto_start"`
				PreventSleep *bool  `json:"prevent_sleep"`
				LockRun      string `json:"lock_run"`
				Path         string `json:"path"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
			if dec.Decode(&req) != nil {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			switch req.Action {
			case "status", "":
				status := platformStatusJSON()
				if req.LockRun != "" {
					status["tools_should_pause"] = platformToolsShouldPause(req.LockRun)
				}
				emitChat(w, status)
			case "apply":
				if req.PreventSleep != nil {
					platformSetPreventSleep(*req.PreventSleep)
				}
				if req.AutoStart != nil {
					if err := platformSetAutoStart(*req.AutoStart); err != nil {
						w.WriteHeader(http.StatusBadRequest)
						emitChat(w, map[string]any{"ok": false, "error": err.Error()})
						return
					}
				}
				emitChat(w, platformStatusJSON())
			case "open_notification_settings":
				if err := platformOpenNotificationSettings(); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					emitChat(w, map[string]any{"ok": false, "error": err.Error()})
					return
				}
				emitChat(w, map[string]any{"ok": true})
			case "startup_files":
				emitChat(w, map[string]any{"ok": true, "paths": platformTakeStartupFiles()})
			case "file_open_chat":
				att, err := readFileAttachment(req.Path)
				if err != nil {
					w.WriteHeader(http.StatusBadRequest)
					emitChat(w, map[string]any{"ok": false, "error": err.Error()})
					return
				}
				att["ok"] = true
				emitChat(w, att)
			default:
				http.Error(w, "unknown action", http.StatusBadRequest)
			}
		})
	}
}

type platformResponseRecorder struct {
	header http.Header
	status int
	body   []byte
}

func (rec *platformResponseRecorder) Header() http.Header { return rec.header }

func (rec *platformResponseRecorder) WriteHeader(status int) { rec.status = status }

func (rec *platformResponseRecorder) Write(p []byte) (int, error) {
	rec.body = append(rec.body, p...)
	return len(p), nil
}
