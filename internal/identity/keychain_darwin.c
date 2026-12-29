//go:build darwin && cgo

#include "keychain_darwin.h"

#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

// li_identity_kc_query builds the generic-password query shared by get, set
// and delete. The caller owns the returned dictionary.
enum {
    // Classic Mac OS error codes used when a query cannot be allocated.
    li_kc_err_param = -50,
    li_kc_err_mem_full = -108,
};

static CFMutableDictionaryRef li_identity_kc_query(const char *service, const char *account) {
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(
        kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (query == NULL) {
        return NULL;
    }
    CFStringRef svc = CFStringCreateWithCString(kCFAllocatorDefault, service, kCFStringEncodingUTF8);
    CFStringRef acc = CFStringCreateWithCString(kCFAllocatorDefault, account, kCFStringEncodingUTF8);
    if (svc == NULL || acc == NULL) {
        if (svc != NULL) CFRelease(svc);
        if (acc != NULL) CFRelease(acc);
        CFRelease(query);
        return NULL;
    }
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, svc);
    CFDictionarySetValue(query, kSecAttrAccount, acc);
    CFRelease(svc);
    CFRelease(acc);
    return query;
}

int li_identity_kc_get(const char *service, const char *account, uint8_t **out, size_t *out_len) {
    if (out == NULL || out_len == NULL) {
        return li_kc_err_param;
    }
    *out = NULL;
    *out_len = 0;

    CFMutableDictionaryRef query = li_identity_kc_query(service, account);
    if (query == NULL) {
        return li_kc_err_mem_full;
    }
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);

    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query, &result);
    CFRelease(query);
    if (status != errSecSuccess) {
        if (result != NULL) CFRelease(result);
        return (int)status;
    }
    if (result == NULL || CFGetTypeID(result) != CFDataGetTypeID()) {
        if (result != NULL) CFRelease(result);
        return errSecInternalError;
    }

    CFDataRef data = (CFDataRef)result;
    CFIndex length = CFDataGetLength(data);
    uint8_t *buf = NULL;
    if (length > 0) {
        buf = (uint8_t *)malloc((size_t)length);
        if (buf == NULL) {
            CFRelease(result);
            return li_kc_err_mem_full;
        }
        CFDataGetBytes(data, CFRangeMake(0, length), buf);
    }
    CFRelease(result);
    *out = buf;
    *out_len = (size_t)length;
    return errSecSuccess;
}

int li_identity_kc_set(const char *service, const char *account, const uint8_t *data, size_t len) {
    CFDataRef value = CFDataCreate(kCFAllocatorDefault, data, (CFIndex)len);
    if (value == NULL) {
        return li_kc_err_mem_full;
    }

    CFMutableDictionaryRef query = li_identity_kc_query(service, account);
    if (query == NULL) {
        CFRelease(value);
        return li_kc_err_mem_full;
    }
    CFDictionarySetValue(query, kSecValueData, value);
    CFDictionarySetValue(query, kSecAttrLabel, CFSTR("LanInput Device Identity"));
    OSStatus status = SecItemAdd(query, NULL);
    CFRelease(query);

    if (status == errSecDuplicateItem) {
        CFMutableDictionaryRef match = li_identity_kc_query(service, account);
        CFMutableDictionaryRef attrs = CFDictionaryCreateMutable(
            kCFAllocatorDefault, 0,
            &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        if (match == NULL || attrs == NULL) {
            if (match != NULL) CFRelease(match);
            if (attrs != NULL) CFRelease(attrs);
            CFRelease(value);
            return li_kc_err_mem_full;
        }
        CFDictionarySetValue(attrs, kSecValueData, value);
        status = SecItemUpdate(match, attrs);
        CFRelease(match);
        CFRelease(attrs);
    }
    CFRelease(value);
    return (int)status;
}

int li_identity_kc_delete(const char *service, const char *account) {
    CFMutableDictionaryRef query = li_identity_kc_query(service, account);
    if (query == NULL) {
        return li_kc_err_mem_full;
    }
    OSStatus status = SecItemDelete(query);
    CFRelease(query);
    if (status == errSecItemNotFound) {
        return errSecSuccess;
    }
    return (int)status;
}

void li_identity_kc_free(void *ptr) {
    free(ptr);
}
