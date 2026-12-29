//go:build windows

package identity

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// dpapiEntropy binds the protected blob to LanInput so another program cannot
// decrypt it with a bare CryptUnprotectData call.
var dpapiEntropy = []byte("laninput-identity-v1")

// dpapiProtector seals the Ed25519 seed with Windows DPAPI (user scope). The
// encrypted blob is stored in identity.json as protectedKey.
type dpapiProtector struct{}

func platformProtector() seedProtector { return dpapiProtector{} }

func (dpapiProtector) Name() string { return keyStoreDPAPI }

func (dpapiProtector) Seal(_ string, seed []byte) ([]byte, error) {
	return dpapiProtect(seed)
}

func (dpapiProtector) Open(_ string, blob []byte) ([]byte, error) {
	if len(blob) == 0 {
		return nil, errKeyNotFound
	}
	return dpapiUnprotect(blob)
}

func dpapiBlob(data []byte) *windows.DataBlob {
	if len(data) == 0 {
		return nil
	}
	return &windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
}

// dpapiProtect encrypts data for the current Windows user. The service runs as
// LocalSystem and interactive mode as the logged-in user, so each mode's key
// is bound to its own Windows account.
func dpapiProtect(data []byte) ([]byte, error) {
	in := dpapiBlob(data)
	entropy := dpapiBlob(dpapiEntropy)
	var out windows.DataBlob
	if err := windows.CryptProtectData(in, nil, entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("identity: dpapi protect: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if out.Data == nil || out.Size == 0 {
		return nil, errors.New("identity: dpapi protect returned no data")
	}
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func dpapiUnprotect(blob []byte) ([]byte, error) {
	in := dpapiBlob(blob)
	entropy := dpapiBlob(dpapiEntropy)
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(in, nil, entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("identity: dpapi unprotect: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if out.Data == nil || out.Size == 0 {
		return nil, errors.New("identity: dpapi unprotect returned no data")
	}
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}
