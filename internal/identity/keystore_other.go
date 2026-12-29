//go:build !darwin && !windows

package identity

// platformProtector reports that this platform has no supported OS secure
// storage. Save refuses to write plaintext unless the file backend was
// explicitly selected via LANINPUT_IDENTITY_KEY_STORE=file.
func platformProtector() seedProtector { return nil }
