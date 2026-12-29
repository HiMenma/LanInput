//go:build darwin && !cgo

package identity

// platformProtector reports that Keychain support requires cgo on macOS;
// without it the identity falls back to the 0600 file format.
func platformProtector() seedProtector { return nil }
