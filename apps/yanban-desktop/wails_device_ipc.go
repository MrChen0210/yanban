package main

// Go 重写 apps/yanban-desktop/src/device_ipc.rs（166 行，设备页后端）。
//
// 核心配对/注册表已在 wails_pairing_device.go（夜里三轮）；本文件补
// 设备页服务层：本机信息组装、已配对设备快照、配对开关同步、
// device_pairing_begin/status、device_list、device_disconnect 四命令，
// 经 POST /migration/device 以同名 action 接线。所有子进程经
// hiddenCommand，无黑框。
//
// 与 Rust 版的差异（如实标注）：
//   - 设备变化通知为可注入回调；主程序未接事件时前端靠 device_list 轮询，
//     watch() 仍按 1 秒签名变化触发回调。
//   - remote_plugin_version 用 Rust 常量 1.1.0.98（与设置默认值一致）。

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const deviceRemotePluginVersion = "1.1.0.98"
const deviceMobileNotice = "手机版即将推出：手机端暂未开放，当前扫码还连不上；服务器设备仍可用配对码连接。"

// deviceHostPort 对齐 device_host_port()：YANBAN_DEVICE_PORT 合法
// （>=1024）时用它，否则 3475。
func deviceHostPort() uint16 {
	if raw := os.Getenv("YANBAN_DEVICE_PORT"); raw != "" {
		if port, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16); err == nil && port >= 1024 {
			return uint16(port)
		}
	}
	return 3475
}

// deviceWindowsVersion 对齐 windows_version()：cmd /C ver，无黑框；
// 非 Windows 或失败时如实返回平台名/"Windows"。
func deviceWindowsVersion() string {
	if runtime.GOOS != "windows" {
		return runtime.GOOS
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := hiddenCommand(ctx, "cmd", "/C", "ver").Output()
	if err != nil {
		return "Windows"
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "Windows"
	}
	return text
}

func deviceArchLabel() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	default:
		return runtime.GOARCH
	}
}

type deviceIPCService struct {
	host  *pairingDeviceHost
	prefs *preferences
	local map[string]any
	now   func() uint64
	emit  func() // yanban://device/changed 等价回调，可为 nil
}

func newDeviceIPCService(host *pairingDeviceHost, prefs *preferences) *deviceIPCService {
	hostname := os.Getenv("COMPUTERNAME")
	if hostname == "" {
		if h, err := os.Hostname(); err == nil && h != "" {
			hostname = h
		} else {
			hostname = "本机"
		}
	}
	kindLabel := "本机 Windows"
	if runtime.GOOS != "windows" {
		kindLabel = "本机"
	}
	s := &deviceIPCService{host: host, prefs: prefs, now: pairingNowMs}
	s.local = map[string]any{
		"id":             "local-windows",
		"name":           hostname,
		"kind":           "desktop",
		"kind_label":     kindLabel,
		"platform":       deviceWindowsVersion(),
		"arch":           deviceArchLabel(),
		"version":        currentVersion(),
		"local":          true,
		"connected":      true,
		"paired_at_ms":   nil,
		"last_seen_ms":   s.now(),
		"can_disconnect": false,
	}
	return s
}

func (s *deviceIPCService) settings() (settings, error) {
	if s.prefs == nil {
		var v settings
		normalizeSettings(&v)
		return v, nil
	}
	s.prefs.mu.Lock()
	defer s.prefs.mu.Unlock()
	return s.prefs.read()
}

// syncEnabled 对齐 sync_enabled()：设置里的 device_remote 同步到 Host。
func (s *deviceIPCService) syncEnabled() (bool, error) {
	v, err := s.settings()
	if err != nil {
		return false, err
	}
	enabled := v.DeviceRemote != nil && *v.DeviceRemote
	s.host.SetEnabled(enabled)
	return enabled, nil
}

func deviceKindLabel(kind string) string {
	switch kind {
	case "phone":
		return "手机"
	case "tablet":
		return "平板"
	case "server":
		return "服务器"
	case "desktop":
		return "电脑"
	default:
		return "其他设备"
	}
}

// snapshot 对齐 DeviceService::snapshot()。
func (s *deviceIPCService) snapshot() (map[string]any, error) {
	v, err := s.settings()
	if err != nil {
		return nil, err
	}
	enabled := v.DeviceRemote != nil && *v.DeviceRemote
	remotePlugin := v.RemotePlugin != nil && *v.RemotePlugin
	now := s.now()
	records, err := s.host.List()
	if err != nil {
		return nil, err
	}
	devices := make([]map[string]any, 0, len(records))
	for _, d := range records {
		var seenAgo uint64
		if now > d.LastSeenMs {
			seenAgo = now - d.LastSeenMs
		}
		devices = append(devices, map[string]any{
			"id":             d.ID,
			"name":           d.Name,
			"kind":           d.Kind,
			"kind_label":     deviceKindLabel(d.Kind),
			"platform":       d.Platform,
			"paired_at_ms":   d.PairedAtMs,
			"last_seen_ms":   d.LastSeenMs,
			"connected":      seenAgo <= 90_000,
			"local":          false,
			"can_disconnect": true,
		})
	}
	status := s.host.Status()
	return map[string]any{
		"enabled":                 enabled,
		"local_port":              status["local_port"],
		"pending":                 status["pending"],
		"local":                   s.local,
		"devices":                 devices,
		"remote_plugin":           remotePlugin,
		"remote_plugin_version":   deviceRemotePluginVersion,
		"remote_plugin_component": "研伴 Remote",
		"mobile_available":        false,
		"mobile_notice":           deviceMobileNotice,
	}, nil
}

// signature 对齐 signature()：id:last_seen 串联，供变化检测。
func (s *deviceIPCService) signature() string {
	records, err := s.host.List()
	if err != nil {
		return ""
	}
	parts := make([]string, 0, len(records))
	for _, d := range records {
		parts = append(parts, d.ID+":"+strconv.FormatUint(d.LastSeenMs, 10))
	}
	return strings.Join(parts, ",")
}

func (s *deviceIPCService) emitChanged() {
	if s.emit != nil {
		s.emit()
	}
}

// watch 对齐 main.rs 的 1 秒签名轮询 watcher。
func (s *deviceIPCService) watch(ctx context.Context) {
	last := ""
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if sig := s.signature(); sig != last {
				last = sig
				s.emitChanged()
			}
		}
	}
}

// disconnect 对齐 DeviceService::disconnect()。
func (s *deviceIPCService) disconnect(id string) (map[string]any, error) {
	if id == "local-windows" {
		return nil, errors.New("本机设备不能断开")
	}
	changed, err := s.host.Revoke(id)
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, errors.New("设备不存在或已断开")
	}
	s.emitChanged()
	return s.snapshot()
}

// pairingBegin 对齐 device_pairing_begin。
func (s *deviceIPCService) pairingBegin(relay *string) (map[string]any, error) {
	enabled, err := s.syncEnabled()
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, errors.New("允许移动设备远程连接已关闭，新设备配对被拒绝。请先在 设置 → 设备连接 中开启。")
	}
	return s.host.Invite(relay)
}

// pairingStatus 对齐 device_pairing_status。
func (s *deviceIPCService) pairingStatus() (map[string]any, error) {
	status := s.host.Status()
	enabled, err := s.syncEnabled()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"enabled":     enabled,
		"local_port":  status["local_port"],
		"pending":     status["pending"],
		"local_ready": status["local_ready"],
	}, nil
}

// devicePairingHandler 是设备 Host 的方法分发（对齐 main.rs
// device_handler）：device_status 组装真实快照（任务列表尚未与桌面
// 任务系统接通，如实为空表），device_command 走校验层、执行回调
// 如实报错不假装执行，其余方法拒绝。
func devicePairingHandler(ctx context.Context, method string, args map[string]any, caller *string) (any, error) {
	switch method {
	case "device_status":
		return pairingDeviceStatusEvent(currentVersion(), nil, nil, "idle"), nil
	case "device_command":
		return pairingControlCommand(args, func(action string, taskID uint64, input map[string]any) (string, bool, error) {
			return "", false, errors.New("设备远程命令执行尚未接通桌面任务系统")
		})
	default:
		return nil, errors.New("未知设备操作")
	}
}

// middleware 接线 POST /migration/device，action 名为 device_list/
// device_pairing_begin/device_pairing_status/device_disconnect。
func (s *deviceIPCService) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s == nil || r.URL.Path != "/migration/device" {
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
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var in struct {
			Action string  `json:"action"`
			Relay  *string `json:"relay"`
			ID     string  `json:"id"`
		}
		if len(body) > 0 && json.Unmarshal(body, &in) != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		var out map[string]any
		var actionErr error
		switch strings.TrimSpace(in.Action) {
		case "device_list", "list", "":
			out, actionErr = s.snapshot()
		case "device_pairing_begin", "pairing_begin":
			out, actionErr = s.pairingBegin(in.Relay)
		case "device_pairing_status", "pairing_status":
			out, actionErr = s.pairingStatus()
		case "device_disconnect", "disconnect":
			out, actionErr = s.disconnect(in.ID)
		default:
			http.Error(w, "unknown device action", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if actionErr != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": actionErr.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	})
}
