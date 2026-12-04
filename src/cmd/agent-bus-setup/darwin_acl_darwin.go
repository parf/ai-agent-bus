package main

import (
	"encoding/binary"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func darwinACLAttr() unix.Attrlist {
	return unix.Attrlist{
		Bitmapcount: unix.ATTR_BIT_MAP_COUNT,
		Commonattr:  unix.ATTR_CMN_EXTENDED_SECURITY,
	}
}

func darwinFileACL(f *os.File) ([]byte, error) {
	attr := darwinACLAttr()
	buf := make([]byte, darwinACLAttrHeader+darwinACLHeader+darwinACLMaxEntries*darwinACEBytes)
	_, _, errno := unix.Syscall6(unix.SYS_FGETATTRLIST, f.Fd(),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
		unix.FSOPT_REPORT_FULLSIZE, 0)
	runtime.KeepAlive(f)
	if errno != 0 {
		return nil, errno
	}
	return buf, nil
}

// fsetattrlist consumes an attrreference without getattrlist's length prefix.
func removeDarwinFileACL(f *os.File) error {
	attr := darwinACLAttr()
	const refSize = 8
	var buf [refSize + darwinACLHeader]byte
	u32 := binary.NativeEndian.PutUint32
	u32(buf[:], refSize)
	u32(buf[4:], darwinACLHeader)
	u32(buf[refSize:], darwinACLMagic)
	u32(buf[refSize+36:], darwinACLNoEntries)
	_, _, errno := unix.Syscall6(unix.SYS_FSETATTRLIST, f.Fd(),
		uintptr(unsafe.Pointer(&attr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	runtime.KeepAlive(f)
	if errno != 0 {
		return errno
	}
	return nil
}
