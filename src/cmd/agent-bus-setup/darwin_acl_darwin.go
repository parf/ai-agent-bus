package main

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func darwinPathACL(path string) ([]byte, error) {
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	attr, buf := darwinACLRequest()
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
		unix.FSOPT_NOFOLLOW|unix.FSOPT_REPORT_FULLSIZE, 0)
	if errno != 0 {
		return nil, errno
	}
	return buf, nil
}

func darwinACLRequest() (unix.Attrlist, []byte) {
	attr := unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr:  unix.ATTR_CMN_EXTENDED_SECURITY,
	}
	return attr, make([]byte, darwinACLAttrHeader+darwinACLHeader+darwinACLMaxEntries*darwinACEBytes)
}

func darwinFileACL(f *os.File) ([]byte, error) {
	attr, buf := darwinACLRequest()
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, f.Fd(),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
		unix.FSOPT_REPORT_FULLSIZE, 0)
	runtime.KeepAlive(f)
	if errno != 0 {
		return nil, errno
	}
	return buf, nil
}
