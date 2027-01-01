package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

// openProjectFolderFunc 是测试接缝：生产默认拉起系统文件管理器，单测替换为记录器。
var openProjectFolderFunc = openProjectFolderPlatform

// canonicalProjectFolderPath 校验并规范化项目目录打开请求的路径：
// 非空、绝对路径、长度不超过 1024 字符、无控制字符且真实存在为目录。
func canonicalProjectFolderPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("缺少文件夹路径")
	}
	if len([]rune(raw)) > 1024 || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", errors.New("文件夹路径不合法")
	}
	if !filepath.IsAbs(raw) {
		return "", errors.New("文件夹路径必须是绝对路径")
	}
	clean := filepath.Clean(raw)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		clean = resolved
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return "", errors.New("文件夹不存在或不是目录")
	}
	return clean, nil
}

// openProjectFolderPlatform 用系统文件管理器打开目录；Windows 只隐藏控制台，
// 不设 HideWindow（否则资源管理器窗口也会被一起隐藏）。
func openProjectFolderPlatform(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer.exe", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	noConsoleWindow(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
