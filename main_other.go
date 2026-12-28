//go:build !darwin

package main

import (
	"fmt"
	"os"
	"runtime"
)

// The MyGo sender UI captures input with CGEventTap and only builds on macOS.
// On other systems this stub keeps `go build ./...` and cross-compilation of
// the shared packages working; the Windows receiver lives in
// cmd/lan-input-service.
func main() {
	fmt.Fprintf(os.Stderr, "laninput sender UI runs on macOS only (current GOOS=%s).\n", runtime.GOOS)
	fmt.Fprintln(os.Stderr, "On Windows build and run ./cmd/lan-input-service instead.")
	os.Exit(2)
}
