package app

import (
	"fmt"
	"golang.org/x/sys/windows"
	"unsafe"
)

var replaceFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

func swapConfig(staged, path string) (string, error) {
	prior := staged + "-previous"
	dst, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	src, err := windows.UTF16PtrFromString(staged)
	if err != nil {
		return "", err
	}
	backup, err := windows.UTF16PtrFromString(prior)
	if err != nil {
		return "", err
	}
	ok, _, err := replaceFileW.Call(uintptr(unsafe.Pointer(dst)), uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(backup)), 0, 0, 0)
	if ok == 0 {
		return "", fmt.Errorf("ReplaceFile failed, check recovery path %s: %w", prior, err)
	}
	return prior, nil
}
