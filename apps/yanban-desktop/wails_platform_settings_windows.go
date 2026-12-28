//go:build windows

package main

// Windows 平台副作用：HKCU Run 自启动、SetThreadExecutionState 防休眠、
// OpenInputDesktop 锁屏检测。与 Rust 版同注册表项名 Yanban、同标志位。

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const platformRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
const platformRunValueName = "Yanban"

func platformSetAutoStart(enabled bool) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, platformRunKeyPath, registry.SET_VALUE)
	if err != nil {
		return errors.New("无法打开开机启动注册表项")
	}
	defer key.Close()
	if enabled {
		exe, err := os.Executable()
		if err != nil {
			return errors.New("无法定位研伴可执行文件")
		}
		if err := key.SetStringValue(platformRunValueName, `"`+exe+`"`); err != nil {
			return errors.New("写入开机启动注册表失败")
		}
		return nil
	}
	if err := key.DeleteValue(platformRunValueName); err != nil &&
		!errors.Is(err, registry.ErrNotExist) {
		return errors.New("移除开机启动注册表失败")
	}
	return nil
}

func platformAutoStartEnabled() (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, platformRunKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false, errors.New("无法打开开机启动注册表项")
	}
	defer key.Close()
	value, _, err := key.GetStringValue(platformRunValueName)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("读取开机启动注册表失败")
	}
	return value != "", nil
}

var (
	platformKernel32                = windows.NewLazySystemDLL("kernel32.dll")
	platformSetThreadExecutionState = platformKernel32.NewProc("SetThreadExecutionState")
	platformUser32                  = windows.NewLazySystemDLL("user32.dll")
	platformOpenInputDesktop        = platformUser32.NewProc("OpenInputDesktop")
	platformCloseDesktop            = platformUser32.NewProc("CloseDesktop")
	platformSleepGuardOnce          sync.Once
)

const (
	platformESContinuous     = 0x80000000
	platformESSystemRequired = 0x00000001
)

// platformApplySleepState 只在守卫 goroutine（锁定 OS 线程）里调用：
// SetThreadExecutionState 是 per-thread 的，请求须归属一个稳定线程。
func platformApplySleepState() {
	wanted := platformPreventSleepEnabled.Load() && platformActiveTasks.Load() > 0
	if wanted {
		_, _, _ = platformSetThreadExecutionState.Call(
			uintptr(platformESContinuous | platformESSystemRequired))
	} else {
		_, _, _ = platformSetThreadExecutionState.Call(uintptr(platformESContinuous))
	}
}

func platformEnsureSleepGuard() {
	platformSleepGuardOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for {
				platformApplySleepState()
				time.Sleep(time.Second)
			}
		}()
	})
}

// platformSessionLocked 交互会话锁定时为真（安全输入桌面占用时
// OpenInputDesktop 返回 NULL）。
func platformSessionLocked() bool {
	// DESKTOP_SWITCHDESKTOP = 0x0100
	handle, _, _ := platformOpenInputDesktop.Call(0, 0, 0x0100)
	if handle == 0 {
		return true
	}
	_, _, _ = platformCloseDesktop.Call(handle)
	return false
}

// ---------- 设置开关 Windows 面（代理/文件关联/通知设置/前台应用） ----------

// platformSystemProxy 读 HKCU Internet Settings 的系统代理。
// ProxyServer 可能是 "host:port" 或 "http=host:port;https=host:port"。
func platformSystemProxy(req *http.Request) (*url.URL, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer key.Close()
	enabled, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil, nil
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(server) == "" {
		return nil, nil
	}
	server = strings.TrimSpace(server)
	if strings.Contains(server, "=") {
		picked := ""
		for _, part := range strings.Split(server, ";") {
			kv := strings.SplitN(part, "=", 2)
			if len(kv) == 2 && strings.EqualFold(strings.TrimSpace(kv[0]), req.URL.Scheme) {
				picked = strings.TrimSpace(kv[1])
			}
		}
		if picked == "" {
			return nil, nil
		}
		server = picked
	}
	if !strings.Contains(server, "://") {
		server = "http://" + server
	}
	u, err := url.Parse(server)
	if err != nil || u.Host == "" {
		return nil, nil
	}
	return u, nil
}

const platformProgID = "Yanban.Document"

// platformSetFileAssociation 写 HKCU\Software\Classes 关联：
// ProgID 的 open 命令指向本机 exe "%1"，扩展名默认指向 ProgID；
// none 只移除指向研伴的扩展名关联（不动别人已改的关联）。
func platformSetFileAssociation(mode string) error {
	exe, err := os.Executable()
	if err != nil {
		return errors.New("无法定位研伴可执行文件")
	}
	classes, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes`, registry.SET_VALUE|registry.CREATE_SUB_KEY)
	if err != nil {
		return errors.New("无法打开文件关联注册表项")
	}
	defer classes.Close()
	if mode != "none" {
		progKey, _, err := registry.CreateKey(classes, platformProgID+`\shell\open\command`, registry.SET_VALUE)
		if err != nil {
			return errors.New("写入文件关联失败")
		}
		err = progKey.SetStringValue("", `"`+exe+`" "%1"`)
		progKey.Close()
		if err != nil {
			return errors.New("写入文件关联失败")
		}
	}
	wanted := map[string]bool{}
	for _, ext := range fileAssocExtensions[mode] {
		wanted[ext] = true
	}
	for _, ext := range fileAssocExtensions["all"] {
		extKey, _, err := registry.CreateKey(classes, ext, registry.SET_VALUE|registry.QUERY_VALUE)
		if err != nil {
			return errors.New("写入文件关联失败")
		}
		current, _, _ := extKey.GetStringValue("")
		if wanted[ext] {
			err = extKey.SetStringValue("", platformProgID)
		} else if current == platformProgID {
			err = extKey.DeleteValue("")
			if errors.Is(err, registry.ErrNotExist) {
				err = nil
			}
		}
		extKey.Close()
		if err != nil {
			return errors.New("写入文件关联失败")
		}
	}
	return nil
}

// platformOpenNotificationSettings 打开 Windows 设置 · 通知页（隐藏窗口启动，不弹黑框）。
func platformOpenNotificationSettings() error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", "ms-settings:notifications")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return errors.New("无法打开 Windows 通知设置")
	}
	return nil
}

var (
	platformGetForegroundWindow      = platformUser32.NewProc("GetForegroundWindow")
	platformGetWindowThreadProcessId = platformUser32.NewProc("GetWindowThreadProcessId")
	platformOpenProcess              = platformKernel32.NewProc("OpenProcess")
	platformQueryFullProcessImage    = platformKernel32.NewProc("QueryFullProcessImageNameW")
	platformCloseHandle              = platformKernel32.NewProc("CloseHandle")
)

// platformForegroundApp 返回前台窗口进程的 exe 文件名，取不到回空。
func platformForegroundApp() string {
	hwnd, _, _ := platformGetForegroundWindow.Call()
	if hwnd == 0 {
		return ""
	}
	var pid uint32
	platformGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return ""
	}
	const processQueryLimitedInformation = 0x1000
	handle, _, _ := platformOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if handle == 0 {
		return ""
	}
	defer platformCloseHandle.Call(handle)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r, _, _ := platformQueryFullProcessImage.Call(handle, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}
