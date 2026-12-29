//go:build !windows

package main

import (
	"fmt"
	"os"
	"runtime"
)

// The tray companion is a Windows GUI; this stub keeps `go build ./...` and
// tests working on other platforms.
func main() {
	fmt.Fprintf(os.Stderr, "lan-input-tray runs on Windows only (current GOOS=%s).\n", runtime.GOOS)
	os.Exit(2)
}
