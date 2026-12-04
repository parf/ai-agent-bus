package main

import (
	"encoding/binary"
	"fmt"
	"os"
)

var readDarwinPathACL = darwinPathACL
var readDarwinFileACL = darwinFileACL

const (
	// Layout of getattrlist(2)'s length and attrreference_t, followed by
	// XNU's kauth_filesec header and kauth_ace entries (bsd/sys/kauth.h).
	darwinACLAttrHeader = 12
	darwinACLHeader     = 44
	darwinACEBytes      = 24
	darwinACLMaxEntries = 128
	darwinACLNoEntries  = ^uint32(0)
	darwinACLMagic      = 0x012cc16d
	darwinACEKind       = 0xf
	darwinACEPermit     = 1
	darwinACEDeny       = 2

	// Read data, search, read attributes, read extended attributes,
	// read security, synchronize, and generic execute and read.
	// Refuse unfamiliar rights on permits.
	darwinACLReadOnly = 1<<1 | 1<<3 | 1<<7 | 1<<9 | 1<<11 | 1<<20 | 1<<22 | 1<<24
)

const darwinRootGUID = "\xff\xff\xee\xee\xdd\xdd\xcc\xcc\xbb\xbb\xaa\xaa\x00\x00\x00\x00"

func checkDarwinPathACL(path string) error {
	raw, err := readDarwinPathACL(path)
	return checkDarwinACL(path, raw, err)
}

func checkDarwinOpenACL(f *os.File) error {
	raw, err := readDarwinFileACL(f)
	return checkDarwinACL(f.Name(), raw, err)
}

func checkDarwinACL(path string, raw []byte, err error) error {
	if err != nil {
		return fmt.Errorf("cannot verify macOS ACL on %s: %w", path, err)
	}
	grantsWrite, err := darwinACLGrantsWrite(raw)
	if err != nil {
		return fmt.Errorf("cannot verify macOS ACL on %s: %w", path, err)
	}
	if grantsWrite {
		return fmt.Errorf("%s: macOS ACL grants changes to an account other than root", path)
	}
	return nil
}

func darwinACLGrantsWrite(raw []byte) (bool, error) {
	if raw == nil { // The Linux implementation does not query a Darwin ACL.
		return false, nil
	}
	u32 := binary.NativeEndian.Uint32
	if len(raw) < darwinACLAttrHeader {
		return false, fmt.Errorf("short extended security header")
	}
	end := int(u32(raw))
	if end < darwinACLAttrHeader || end > len(raw) {
		return false, fmt.Errorf("invalid extended security size")
	}
	length := int(u32(raw[8:]))
	if length == 0 && end == darwinACLAttrHeader {
		return false, nil
	}
	offset := 4 + int(int32(u32(raw[4:]))) // The offset starts at the attrreference.
	if offset < darwinACLAttrHeader || offset > end || length < darwinACLHeader || length > end-offset {
		return false, fmt.Errorf("invalid extended security reference")
	}
	acl := raw[offset : offset+length]
	if u32(acl) != darwinACLMagic {
		return false, fmt.Errorf("invalid extended security signature")
	}
	count := u32(acl[36:])
	if count == darwinACLNoEntries {
		count = 0
	}
	if count > darwinACLMaxEntries || len(acl) != darwinACLHeader+int(count)*darwinACEBytes {
		return false, fmt.Errorf("invalid ACL entry count")
	}
	for entry := acl[darwinACLHeader:]; len(entry) > 0; entry = entry[darwinACEBytes:] {
		switch u32(entry[16:]) & darwinACEKind {
		case darwinACEPermit:
			if string(entry[:16]) != darwinRootGUID && u32(entry[20:])&^uint32(darwinACLReadOnly) != 0 {
				return true, nil
			}
		case darwinACEDeny:
			// A deny entry cannot grant access.
		default:
			return false, fmt.Errorf("unrecognized ACL entry kind")
		}
	}
	return false, nil
}
