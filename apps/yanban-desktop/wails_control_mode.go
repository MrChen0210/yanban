package main

// 电脑操控模式与接管暂停：
//   plan       只规划：可截屏看，不执行键鼠
//   explain    只讲解：不截屏、不执行键鼠
//   background 后台：可截屏+键鼠（与 foreground 的区别只在界面提示，
//              驱动层同为真键鼠，不冒充无痕后台注入）
//   foreground 真鼠标键盘：可截屏+键鼠
// 暂停（pause）期间截屏与键鼠一律拒绝，resume 恢复；stop 回待命并清暂停。

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"
)

var controlModes = map[string]bool{
	"plan": true, "background": true, "foreground": true, "explain": true,
}

func (s *controlService) SetMode(mode string) (controlSnapshot, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	// 界面中文档位别名。
	switch mode {
	case "只规划":
		mode = "plan"
	case "后台":
		mode = "background"
	case "真鼠标键盘":
		mode = "foreground"
	case "只讲解":
		mode = "explain"
	}
	if !controlModes[mode] {
		return s.Snapshot(), errors.New("操控模式不合法：只支持 只规划/后台/真鼠标键盘/只讲解")
	}
	s.mu.Lock()
	s.mode = mode
	s.logLocked("set_mode", mode)
	snap := s.snapshotLocked()
	s.mu.Unlock()
	return snap, nil
}

func (s *controlService) SetPaused(paused bool) controlSnapshot {
	s.mu.Lock()
	s.paused = paused
	if paused {
		s.logLocked("pause", "takeover paused")
	} else {
		s.logLocked("resume", "takeover resumed")
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	return snap
}

type controlWindow struct {
	Title   string `json:"title"`
	Process string `json:"process"`
	PID     int    `json:"pid"`
}

// ListWindows 列出有可见窗口标题的进程（Windows 真查；其它平台如实报错）。
func (s *controlService) ListWindows(ctx context.Context) ([]controlWindow, error) {
	if runtime.GOOS != "windows" {
		return nil, errors.New("从运行窗口选择只支持 Windows；当前系统请手动填写应用名称")
	}
	driver, ok := s.driver.(*windowsControlDriver)
	if !ok {
		return nil, errors.New("电脑操控驱动不可用，无法列出运行窗口")
	}
	if available, reason := driver.Available(); !available {
		return nil, errors.New("电脑操控驱动不可用：" + reason)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	script := "Get-Process | Where-Object { $_.MainWindowTitle } | " +
		"ForEach-Object { \"$($_.Id)`t$($_.ProcessName)`t$($_.MainWindowTitle)\" }"
	cmd := driver.newCommand(ctx, script)
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New("列出运行窗口失败，请重试")
	}
	windows := []controlWindow{}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		if len(parts) != 3 {
			continue
		}
		pid := 0
		for _, ch := range parts[0] {
			if ch >= '0' && ch <= '9' {
				pid = pid*10 + int(ch-'0')
			}
		}
		title := strings.TrimSpace(parts[2])
		if title == "" {
			continue
		}
		windows = append(windows, controlWindow{Title: title, Process: strings.TrimSpace(parts[1]), PID: pid})
		if len(windows) >= 100 {
			break
		}
	}
	return windows, nil
}
