//go:build !windows

package main

import "errors"

func platformIsElevated() bool { return false }

func platformLaunchSetup(setupPath string, args []string, elevate bool) error {
	return errors.New("在线升级安装仅支持 Windows 正式版")
}
