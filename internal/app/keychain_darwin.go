//go:build darwin && cgo

// gate:file keychain-darwin
package app

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>

// Select a specific file only in isolation tests. No changes to the default
// keychain or global search list. Production uses the system's default.
static OSStatus credential(const char *path, const char *account, const void *password, int size, CFDataRef *output) {
    CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL,0,&kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
    CFStringRef name = CFStringCreateWithCString(NULL,account,kCFStringEncodingUTF8);
    CFDictionarySetValue(q,kSecClass,kSecClassGenericPassword);
    CFDictionarySetValue(q,kSecAttrService,CFSTR("RedisPilot"));
    CFDictionarySetValue(q,kSecAttrAccount,name);
    CFRelease(name);
    OSStatus status;
    if (*path) {
        SecKeychainRef kc = NULL;
        // Apple has no modern replacement for opening a named file keychain.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        status = SecKeychainOpen(path,&kc);
#pragma clang diagnostic pop
        if (status != errSecSuccess || !kc) {CFRelease(q); return errSecNotAvailable;}
        if (password) {
            CFDictionarySetValue(q,kSecUseKeychain,kc);
        } else {
            const void *values[] = {kc};
            CFArrayRef list = CFArrayCreate(NULL,values,1,&kCFTypeArrayCallBacks);
            CFDictionarySetValue(q,kSecMatchSearchList,list);
            CFRelease(list);
        }
        CFRelease(kc);
    }
    if (password) {
        CFDataRef data = CFDataCreate(NULL,password,size);
        CFDictionarySetValue(q,kSecAttrLabel,CFSTR("RedisPilot"));
        CFDictionarySetValue(q,kSecValueData,data);
        CFRelease(data);
        status = SecItemAdd(q,NULL);
    } else if (output) {
        CFDictionarySetValue(q,kSecReturnData,kCFBooleanTrue);
        CFDictionarySetValue(q,kSecMatchLimit,kSecMatchLimitOne);
        status = SecItemCopyMatching(q,(CFTypeRef *)output);
    } else {
        status = SecItemDelete(q);
        if (status == errSecItemNotFound) status = errSecSuccess;
    }
    CFRelease(q);
    return status;
}
*/
import "C"

import (
	"unsafe"

	"github.com/google/uuid"
)

type systemVault struct{ path string }

func (v systemVault) request(id, value string, out *C.CFDataRef) error {
	if _, err := uuid.Parse(id); err != nil {
		return errSecret
	}
	path, key := C.CString(v.path), C.CString(id)
	defer C.free(unsafe.Pointer(path))
	defer C.free(unsafe.Pointer(key))
	var data unsafe.Pointer
	if value != "" {
		b := []byte(value)
		defer clear(b)
		data = unsafe.Pointer(&b[0])
	}
	if C.credential(path, key, data, C.int(len(value)), out) != C.errSecSuccess {
		return errSecret
	}
	return nil
}
func (v systemVault) get(id string) (string, error) {
	var data C.CFDataRef
	if err := v.request(id, "", &data); err != nil || data == 0 {
		return "", errSecret
	}
	defer C.CFRelease(C.CFTypeRef(data))
	n := C.CFDataGetLength(data)
	if n < 1 || n > 4096 {
		return "", errSecret
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(C.CFDataGetBytePtr(data))), C.int(n)), nil
}
func (v systemVault) put(id, value string) error {
	if value == "" || len(value) > 4096 {
		return errSecret
	}
	return v.request(id, value, nil)
}
func (v systemVault) remove(id string) error { return v.request(id, "", nil) }
