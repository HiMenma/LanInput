//go:build windows

package main

import (
	"fmt"
	"os"

	"laninput/internal/companion"
)

func main() {
	if err := companion.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "lan-input-tray:", err)
		os.Exit(1)
	}
}
