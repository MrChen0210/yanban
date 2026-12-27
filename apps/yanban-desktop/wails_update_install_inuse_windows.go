//go:build windows

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func updateInstallIsFileInUse(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, errUpdateInstallFileInUse) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return true
	}
	return false
}
