//go:build !windows

package main

// 非 Windows：与 Rust cfg(not(windows)) 一致，自启动/防休眠/锁屏为空操作。

import (
	"errors"
	"net/http"
	"net/url"
)

func platformSetAutoStart(enabled bool) error { return nil }

func platformAutoStartEnabled() (bool, error) { return false, nil }

func platformEnsureSleepGuard() {}

func platformSessionLocked() bool { return false }

// platformSystemProxy 非 Windows 走环境变量代理（HTTP_PROXY 等）。
func platformSystemProxy(req *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(req)
}

// platformSetFileAssociation 非 Windows 无注册表面，如实报错不假装写入。
func platformSetFileAssociation(mode string) error {
	if mode == "none" {
		return nil
	}
	return errors.New("文件默认打开方式仅 Windows 版可写入系统")
}

func platformOpenNotificationSettings() error {
	return errors.New("系统通知设置跳转仅 Windows 版可用")
}

func platformForegroundApp() string { return "" }
