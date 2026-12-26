package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"runtime"
	"unsafe"
)

func providerProtect(src []byte, protect bool) ([]byte, error) {
	if len(src) == 0 || len(src) > 65536 {
		return nil, errors.New("invalid credential size")
	}
	in := windows.DataBlob{Size: uint32(len(src)), Data: &src[0]}
	var out windows.DataBlob
	var e error
	const noUI = 1
	if protect {
		e = windows.CryptProtectData(&in, nil, nil, 0, nil, noUI, &out)
	} else {
		e = windows.CryptUnprotectData(&in, nil, nil, 0, nil, noUI, &out)
	}
	runtime.KeepAlive(src)
	if out.Data != nil {
		defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	}
	if e != nil || out.Data == nil || out.Size == 0 || out.Size > 65536 {
		return nil, errors.New("credential protection unavailable")
	}
	buf := unsafe.Slice(out.Data, int(out.Size))
	result := append([]byte(nil), buf...)
	if !protect {
		clear(buf)
	}
	return result, nil
}
