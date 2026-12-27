//go:build !windows

package main

import "os"

func sandboxIsReparse(info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}
