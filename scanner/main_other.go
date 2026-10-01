//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "PC Checker local scanner runs on Windows only.")
	os.Exit(1)
}