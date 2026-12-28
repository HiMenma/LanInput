//go:build !windows

// Command lan-input-service is the Windows receiver: a LocalSystem service
// that receives encrypted input in Session 0 and forwards it to a per-session
// agent that injects it on the active input desktop. It only builds for
// Windows; this stub keeps `go build ./...` working on other platforms.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "lan-input-service is a Windows-only component (service, session agent, interactive receiver).")
	fmt.Fprintln(os.Stderr, "On macOS build the sender app with MyGo instead: CGO_ENABLED=1 mygo build")
	fmt.Fprintln(os.Stderr, "Cross-compile this tool on macOS with: GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o lan-input-service.exe ./cmd/lan-input-service")
	os.Exit(2)
}
