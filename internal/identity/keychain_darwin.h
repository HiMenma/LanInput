#ifndef LANINPUT_IDENTITY_KEYCHAIN_H
#define LANINPUT_IDENTITY_KEYCHAIN_H

#include <stddef.h>
#include <stdint.h>

// Thin wrappers around the macOS Security framework for one generic-password
// item identified by (service, account).
//
// Return value: 0 on success, the OSStatus error otherwise. -25300
// (errSecItemNotFound) means no matching item exists.

int li_identity_kc_get(const char *service, const char *account, uint8_t **out, size_t *out_len);
int li_identity_kc_set(const char *service, const char *account, const uint8_t *data, size_t len);
int li_identity_kc_delete(const char *service, const char *account);
void li_identity_kc_free(void *ptr);

#endif
