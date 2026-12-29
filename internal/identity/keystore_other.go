//go:build !darwin && !windows

package identity

// platformProtector reports that this platform has no supported OS secure
// storage; the identity falls back to the 0600 file format.
func platformProtector() seedProtector { return nil }
