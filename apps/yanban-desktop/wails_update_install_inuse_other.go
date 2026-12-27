//go:build !windows

package main

import (
	"errors"
	"os"
)

func updateInstallIsFileInUse(err error) bool {
	return err != nil && (errors.Is(err, os.ErrPermission) || errors.Is(err, errUpdateInstallFileInUse))
}
