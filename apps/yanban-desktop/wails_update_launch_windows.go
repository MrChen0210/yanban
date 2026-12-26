package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// platformIsElevated 当前进程是否已以管理员权限运行。
func platformIsElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

var shellExecuteW = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")

// platformLaunchSetup 分离启动已校验的 setup 静默覆盖安装。
// elevate 时经 ShellExecute "runas" 弹一次系统管理员确认；用户取消
// 返回错误，旧版继续运行。普通启动用 CREATE_NEW_PROCESS_GROUP +
// DETACHED_PROCESS，旧版被 setup 关闭时 setup 不受牵连，且无黑框。
func platformLaunchSetup(setupPath string, args []string, elevate bool) error {
	if !elevate {
		cmd := exec.Command(setupPath, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x00000200 | 0x00000008, // CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS
		}
		return cmd.Start()
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(setupPath)
	params, _ := syscall.UTF16PtrFromString(joinWindowsArgs(args))
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(setupPath))
	// SW_HIDE=0：setup 静默模式无窗口；UAC 确认框由系统弹出。
	r, _, _ := shellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)), 0)
	if r <= 32 {
		return errors.New("管理员确认未通过或启动失败")
	}
	return nil
}

// joinWindowsArgs 按 Windows 命令行规则引用参数（路径含空格时必需）。
func joinWindowsArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = syscall.EscapeArg(a)
	}
	return strings.Join(quoted, " ")
}
