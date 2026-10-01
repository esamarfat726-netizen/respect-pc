//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf8"
	"unsafe"
)

func hideTasklistConsole(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}
}

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	multiByteToWideChar      = kernel32.NewProc("MultiByteToWideChar")
	getFinalPathNameByHandle = kernel32.NewProc("GetFinalPathNameByHandleW")
)

func decodeTasklist(output []byte) (string, error) {
	if utf8.Valid(output) {
		return string(output), nil
	}
	if len(output) == 0 {
		return "", nil
	}
	const cpOEM = 1
	n, _, err := multiByteToWideChar.Call(cpOEM, 0, uintptr(unsafe.Pointer(&output[0])), uintptr(len(output)), 0, 0)
	if n == 0 {
		return "", fmt.Errorf("تعذّر فك ترميز قائمة العمليات: %w", err)
	}
	wide := make([]uint16, n)
	n, _, err = multiByteToWideChar.Call(cpOEM, 0, uintptr(unsafe.Pointer(&output[0])), uintptr(len(output)), uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)))
	if n == 0 {
		return "", fmt.Errorf("تعذّر فك ترميز قائمة العمليات: %w", err)
	}
	return syscall.UTF16ToString(wide), nil
}

func openedFilePath(file *os.File) (string, error) {
	handle := uintptr(file.Fd())
	n, _, err := getFinalPathNameByHandle.Call(handle, 0, 0, 0)
	if n == 0 {
		return "", fmt.Errorf("تعذّر قراءة المسار الحقيقي للملف: %w", err)
	}
	wide := make([]uint16, n+1)
	n, _, err = getFinalPathNameByHandle.Call(handle, uintptr(unsafe.Pointer(&wide[0])), uintptr(len(wide)), 0)
	if n == 0 || n >= uintptr(len(wide)) {
		return "", fmt.Errorf("تعذّر قراءة المسار الحقيقي للملف: %w", err)
	}
	path := syscall.UTF16ToString(wide)
	if strings.HasPrefix(path, `\\?\UNC\`) {
		path = `\\` + strings.TrimPrefix(path, `\\?\UNC\`)
	} else {
		path = strings.TrimPrefix(path, `\\?\`)
	}
	return path, nil
}
