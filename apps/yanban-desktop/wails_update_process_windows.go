package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Read-only check of the known child process. This does not treat a file on
// disk, a PID alone, or an app-provided version string as proof of activation.
func verifiedWindowsUpdateImage(pid uint32, expectedPath string, expected updateBlob, launched time.Time) error {
	if pid == 0 || !filepath.IsAbs(expectedPath) || launched.IsZero() {
		return errors.New("invalid child process identity")
	}
	process, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
	if e != nil {
		return errors.New("candidate process unavailable")
	}
	defer windows.CloseHandle(process)
	stillRunning := func() bool {
		v, e := windows.WaitForSingleObject(process, 0)
		return e == nil && v == uint32(windows.WAIT_TIMEOUT)
	}
	if !stillRunning() {
		return errors.New("candidate process exited")
	}
	var created, exited, kernel, user windows.Filetime
	if e = windows.GetProcessTimes(process, &created, &exited, &kernel, &user); e != nil || time.Unix(0, created.Nanoseconds()).Before(launched) {
		return errors.New("candidate process predates activation")
	}
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if e = windows.QueryFullProcessImageName(process, 0, &path[0], &size); e != nil || size == 0 || size >= uint32(len(path)) {
		return errors.New("candidate process image unavailable")
	}
	actual := windows.UTF16ToString(path[:size])
	if !strings.EqualFold(filepath.Clean(expectedPath), filepath.Clean(actual)) {
		return errors.New("candidate is not running from the expected image")
	}
	if info, e := os.Lstat(expectedPath); e != nil || !info.Mode().IsRegular() {
		return errors.New("candidate image path is not a regular file")
	}
	p, e := windows.UTF16PtrFromString(expectedPath)
	if e != nil {
		return errors.New("invalid image path")
	}
	handle, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return errors.New("cannot read candidate image")
	}
	var identity windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(handle, &identity); e != nil || identity.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(handle)
		return errors.New("candidate image must not be a reparse point")
	}
	file := os.NewFile(uintptr(handle), expectedPath)
	defer file.Close()
	if e = checkUpdateBlob(expected, file); e != nil {
		return e
	}
	if !stillRunning() {
		return errors.New("candidate exited during verification")
	}
	return nil
}
