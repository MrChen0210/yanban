package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
)

// detachConsole GUI 启动时脱离控制台：普通 go build 的 console 子系统
// exe 双击会先弹黑框终端，FreeConsole 立即关掉它（发布构建另应带
// -ldflags "-H windowsgui"，双保险）。CLI 子命令不调用，保留终端输出。
func detachConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	_, _, _ = kernel32.NewProc("FreeConsole").Call()
}

// hideConsole 安装/登录/探测命令后台运行，不闪黑框、不弹终端窗口。
func hideConsole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// noConsoleWindow 给 GUI 程序（如 explorer.exe 在文件夹中定位）只加
// CREATE_NO_WINDOW 防控制台黑框，不设 HideWindow——HideWindow 会把
// 本应弹出的 GUI 窗口一起隐藏。后台命令仍用 hideConsole。
func noConsoleWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// hiddenCommand builds a command that never opens a console window. .cmd/.bat
// launchers (npm-installed CLIs) are run through cmd.exe with NO_WINDOW; each
// argument stays a separate token so paths with spaces work.
func hiddenCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	lower := strings.ToLower(exe)
	if strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		all := append([]string{"/d", "/c", exe}, args...)
		cmd = exec.CommandContext(ctx, "cmd.exe", all...)
	} else {
		cmd = exec.CommandContext(ctx, exe, args...)
	}
	hideConsole(cmd)
	return cmd
}

// launchLoginBrowser 用系统默认浏览器打开登录/授权链接。
// rundll32 本身就是 GUI 子系统程序，不产生控制台黑框；这里不设 HideWindow，
// 避免隐藏标志经 ShellExecute 传给被拉起的浏览器窗口导致页面看不见。
func launchLoginBrowser(rawURL string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	// 不设 HideWindow / CREATE_NO_WINDOW：rundll32 自身不建控制台窗口，
	// 设隐藏标志反而可能经 STARTUPINFO 影响被拉起的浏览器窗口显示。
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("打开系统浏览器失败：%w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// killTree terminates a background child and any grandchildren it spawned.
func killTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	kill := exec.Command("taskkill", "/PID", itoa(cmd.Process.Pid), "/T", "/F")
	hideConsole(kill)
	_ = kill.Run()
}
