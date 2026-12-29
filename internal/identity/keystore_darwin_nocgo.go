//go:build darwin && !cgo

package identity

// platformProtector reports that Keychain support requires cgo on macOS.
// Without it, Save refuses to write plaintext unless the file backend was
// explicitly selected via LANINPUT_IDENTITY_KEY_STORE=file.
func platformProtector() seedProtector { return nil }
