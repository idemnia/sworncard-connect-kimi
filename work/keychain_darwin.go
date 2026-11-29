//go:build darwin

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

#define SC_MAX_SECRET_LEN 2560

static CFStringRef sc_string(const char *value) {
    return CFStringCreateWithCString(kCFAllocatorDefault, value, kCFStringEncodingUTF8);
}

static CFMutableDictionaryRef sc_query(const char *service, const char *account) {
    CFStringRef serviceValue = sc_string(service);
    CFStringRef accountValue = sc_string(account);
    if (serviceValue == NULL || accountValue == NULL) {
        if (serviceValue != NULL) CFRelease(serviceValue);
        if (accountValue != NULL) CFRelease(accountValue);
        return NULL;
    }
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (query != NULL) {
        CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
        CFDictionarySetValue(query, kSecAttrService, serviceValue);
        CFDictionarySetValue(query, kSecAttrAccount, accountValue);
        CFDictionarySetValue(query, kSecAttrSynchronizable, kCFBooleanFalse);
    }
    CFRelease(serviceValue);
    CFRelease(accountValue);
    return query;
}

static OSStatus sc_write(const char *service, const char *account, const void *bytes, CFIndex length) {
    CFMutableDictionaryRef query = sc_query(service, account);
    if (query == NULL) return errSecAllocate;
    CFDataRef value = CFDataCreate(kCFAllocatorDefault, bytes, length);
    if (value == NULL) { CFRelease(query); return errSecAllocate; }

    CFMutableDictionaryRef update = CFDictionaryCreateMutable(kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (update == NULL) { CFRelease(value); CFRelease(query); return errSecAllocate; }
    CFDictionarySetValue(update, kSecValueData, value);
    OSStatus status = SecItemUpdate(query, update);
    CFRelease(update);
    if (status == errSecItemNotFound) {
        CFDictionarySetValue(query, kSecValueData, value);
        CFDictionarySetValue(query, kSecAttrAccessible, kSecAttrAccessibleWhenUnlockedThisDeviceOnly);
        status = SecItemAdd(query, NULL);
    }
    CFRelease(value);
    CFRelease(query);
    return status;
}

static OSStatus sc_read(const char *service, const char *account, unsigned char **out, CFIndex *outLength) {
    *out = NULL;
    *outLength = 0;
    CFMutableDictionaryRef query = sc_query(service, account);
    if (query == NULL) return errSecAllocate;
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query, &result);
    CFRelease(query);
    if (status != errSecSuccess) return status;
    if (CFGetTypeID(result) != CFDataGetTypeID()) { CFRelease(result); return errSecDecode; }
    CFDataRef data = (CFDataRef)result;
    CFIndex length = CFDataGetLength(data);
    if (length <= 0 || length > SC_MAX_SECRET_LEN) { CFRelease(result); return errSecDecode; }
    unsigned char *copy = malloc((size_t)(length > 0 ? length : 1));
    if (copy == NULL) { CFRelease(result); return errSecAllocate; }
    if (length > 0) memcpy(copy, CFDataGetBytePtr(data), (size_t)length);
    CFRelease(result);
    *out = copy;
    *outLength = length;
    return errSecSuccess;
}

static OSStatus sc_delete(const char *service, const char *account) {
    CFMutableDictionaryRef query = sc_query(service, account);
    if (query == NULL) return errSecAllocate;
    OSStatus status = SecItemDelete(query);
    CFRelease(query);
    return status;
}

static void sc_secret_free(void *value, CFIndex length) {
    if (value != NULL) {
        volatile unsigned char *bytes = (volatile unsigned char *)value;
        for (CFIndex i = 0; i < length; i++) bytes[i] = 0;
        free(value);
    }
}
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

const (
	kimiWorkKeychainService = "Idemnia/SwornCard/KimiWork"
	maxPATBytes             = 5 * 512
)

var (
	errPATNotFound         = errors.New("stored SwornCard credential not found")
	errKeychainUnavailable = errors.New("macOS Keychain is unavailable")
)

func savePAT(id, token string) error {
	if err := validCredentialInput(id, token); err != nil {
		return err
	}
	service := C.CString(kimiWorkKeychainService)
	defer C.free(unsafe.Pointer(service))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	secretBytes := []byte(token)
	defer zeroBytes(secretBytes)
	secret := C.CBytes(secretBytes)
	defer C.sc_secret_free(secret, C.CFIndex(len(token)))

	return keychainError(C.sc_write(service, account, secret, C.CFIndex(len(token))))
}

func readPAT(id string) (string, error) {
	if err := validCredentialID(id); err != nil {
		return "", err
	}
	service := C.CString(kimiWorkKeychainService)
	defer C.free(unsafe.Pointer(service))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))

	var secret *C.uchar
	var length C.CFIndex
	if err := keychainError(C.sc_read(service, account, &secret, &length)); err != nil {
		return "", err
	}
	defer C.sc_secret_free(unsafe.Pointer(secret), length)
	return string(C.GoBytes(unsafe.Pointer(secret), C.int(length))), nil
}

func deletePAT(id string) error {
	if err := validCredentialID(id); err != nil {
		return err
	}
	service := C.CString(kimiWorkKeychainService)
	defer C.free(unsafe.Pointer(service))
	account := C.CString(id)
	defer C.free(unsafe.Pointer(account))
	return keychainError(C.sc_delete(service, account))
}

func validCredentialInput(id, token string) error {
	if err := validCredentialID(id); err != nil {
		return err
	}
	if token == "" || len(token) > maxPATBytes {
		return errors.New("PAT must not be empty")
	}
	return nil
}

func validCredentialID(id string) error {
	if id == "" || len(id) > 256 || strings.IndexByte(id, 0) >= 0 {
		return errors.New("invalid connection identifier")
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return errors.New("invalid connection identifier")
		}
	}
	return nil
}

func keychainError(status C.OSStatus) error {
	if status == C.errSecSuccess {
		return nil
	}
	if status == C.errSecItemNotFound {
		return errPATNotFound
	}
	if status == C.errSecNotAvailable || status == C.errSecInteractionNotAllowed {
		return errKeychainUnavailable
	}
	return errors.New("unable to access macOS Keychain")
}

func zeroBytes(value []byte) {
	for i := range value {
		value[i] = 0
	}
}
