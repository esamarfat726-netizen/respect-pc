//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func hideTasklistConsole(command *exec.Cmd) {}

func decodeTasklist(output []byte) (string, error) {
	return string(output), nil
}

func openedFilePath(file *os.File) (string, error) {
	if runtime.GOOS == "linux" {
		return os.Readlink(fmt.Sprintf("/proc/self/fd/%d", file.Fd()))
	}
	return filepath.EvalSymlinks(file.Name())
}
