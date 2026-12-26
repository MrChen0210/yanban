// 安装日志：1.3.16 真机失败（向导显示代码 -1）时核心错误只打 stderr、
// NSIS 不捕获，用户和我们都看不到原因。1.3.17 起核心全程写日志文件，
// 失败时另写一行人话摘要供向导弹窗展示。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultLogPath 默认日志路径：%TEMP%\yanban-install.log（向导弹窗会明示）。
func DefaultLogPath() string {
	return filepath.Join(os.TempDir(), "yanban-install.log")
}

// ErrorSummaryPath 失败摘要路径：与日志同目录 yanban-install-error.txt，
// 内容为一行人话原因，向导读取后弹窗；安装开始时清除、成功时清除。
func ErrorSummaryPath(logPath string) string {
	dir := filepath.Dir(logPath)
	return filepath.Join(dir, "yanban-install-error.txt")
}

type installLogger struct {
	path string
	f    *os.File
}

func openInstallLog(path string) *installLogger {
	if path == "" {
		path = DefaultLogPath()
	}
	l := &installLogger{path: path}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			l.f = f
		}
	}
	return l
}

func (l *installLogger) logf(format string, args ...any) {
	line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...) + "\n"
	if l != nil && l.f != nil {
		_, _ = l.f.WriteString(line)
		_ = l.f.Sync() // 进程被杀时已写日志不丢（1.3.16 的教训）
	}
}

func (l *installLogger) close() {
	if l != nil && l.f != nil {
		_ = l.f.Close()
	}
}

// fail 记录失败：日志 + 一行人话摘要（向导弹窗读），返回原错误。
func (l *installLogger) fail(err error) error {
	msg := strings.TrimSpace(err.Error())
	l.logf("失败：%s", msg)
	summary := msg
	if i := strings.IndexByte(summary, '\n'); i >= 0 {
		summary = summary[:i]
	}
	if l != nil && l.path != "" {
		_ = os.WriteFile(ErrorSummaryPath(l.path), []byte(summary+"\n"), 0o644)
	}
	return err
}

func (l *installLogger) clearSummary() {
	if l != nil && l.path != "" {
		_ = os.Remove(ErrorSummaryPath(l.path))
	}
}
