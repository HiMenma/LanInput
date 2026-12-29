//go:build darwin && cgo

package identity

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <stdlib.h>
#include "keychain_darwin.h"
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"unsafe"
)

const (
	// keychainService namespaces LanInput identity items in the login keychain.
	keychainService = "app.laninput.identity"
	// errSecItemNotFound is returned by the Security framework when no item
	// matches the query (Security/SecBase.h).
	errSecItemNotFound = -25300
)

// keychainProtector keeps the Ed25519 seed as a generic-password item in the
// user's login keychain. No key material is written to identity.json.
type keychainProtector struct{}

func platformProtector() seedProtector { return keychainProtector{} }

func (keychainProtector) Name() string { return keyStoreKeychain }

// keychainAccount derives a stable Keychain account name from the identity
// file path so separate data directories (service vs interactive, tests) keep
// independent keys.
func keychainAccount(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:])
}

func (keychainProtector) Seal(path string, seed []byte) ([]byte, error) {
	service := C.CString(keychainService)
	account := C.CString(keychainAccount(path))
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))

	var data *C.uint8_t
	if len(seed) > 0 {
		buf := C.CBytes(seed)
		defer C.free(buf)
		data = (*C.uint8_t)(buf)
	}
	if st := C.li_identity_kc_set(service, account, data, C.size_t(len(seed))); st != 0 {
		return nil, fmt.Errorf("identity: keychain store failed (OSStatus %d)", int(st))
	}
	return nil, nil
}

func (keychainProtector) Open(path string, _ []byte) ([]byte, error) {
	service := C.CString(keychainService)
	account := C.CString(keychainAccount(path))
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))

	var out *C.uint8_t
	var outLen C.size_t
	st := C.li_identity_kc_get(service, account, &out, &outLen)
	if int(st) == errSecItemNotFound {
		return nil, errKeyNotFound
	}
	if st != 0 {
		return nil, fmt.Errorf("identity: keychain lookup failed (OSStatus %d)", int(st))
	}
	if out == nil || outLen == 0 {
		return nil, errKeyNotFound
	}
	defer C.li_identity_kc_free(unsafe.Pointer(out))
	return C.GoBytes(unsafe.Pointer(out), C.int(outLen)), nil
}

// deleteKeychainSeed removes the Keychain item for path. It is used by tests
// and cleanup paths; normal operation never deletes keys.
func deleteKeychainSeed(path string) error {
	service := C.CString(keychainService)
	account := C.CString(keychainAccount(path))
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	if st := C.li_identity_kc_delete(service, account); st != 0 {
		return fmt.Errorf("identity: keychain delete failed (OSStatus %d)", int(st))
	}
	return nil
}
