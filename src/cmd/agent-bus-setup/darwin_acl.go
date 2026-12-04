package main

import (
	"encoding/binary"
	"fmt"
	"os"
)

var readDarwinFileACL = darwinFileACL
var stripDarwinFileACL = removeDarwinFileACL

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
)

const darwinRootGUID = "\xff\xff\xee\xee\xdd\xdd\xcc\xcc\xbb\xbb\xaa\xaa\x00\x00\x00\x00"

func readCheckedDarwinACL(f *os.File) ([]byte, error) {
	raw, err := readDarwinFileACL(f)
	if err == nil {
		var entries []byte
		entries, err = darwinACLEntries(raw)
		if err == nil {
			return entries, nil
		}
	}
	return nil, fmt.Errorf("cannot verify macOS ACL on %s: %w", f.Name(), err)
}

func checkDarwinRootACL(f *os.File) error {
	entries, err := readCheckedDarwinACL(f)
	if err != nil {
		return err
	}
	for entry := entries; len(entry) > 0; entry = entry[darwinACEBytes:] {
		switch binary.NativeEndian.Uint32(entry[16:]) & darwinACEKind {
		case darwinACEPermit:
			if string(entry[:16]) != darwinRootGUID {
				return fmt.Errorf("%s: macOS ACL grants access to an account other than root", f.Name())
			}
		case darwinACEDeny:
			// A deny entry cannot grant access.
		default:
			return fmt.Errorf("cannot verify macOS ACL on %s: unrecognized ACL entry kind", f.Name())
		}
	}
	return nil
}

func verifyDarwinEmptyACL(f *os.File) error {
	entries, err := readCheckedDarwinACL(f)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("%s: private macOS setup directory has an ACL", f.Name())
	}
	return nil
}

func darwinACLEntries(raw []byte) ([]byte, error) {
	if raw == nil { // The Linux implementation does not query a Darwin ACL.
		return nil, nil
	}
	u32 := binary.NativeEndian.Uint32
	if len(raw) < darwinACLAttrHeader {
		return nil, fmt.Errorf("short extended security header")
	}
	end := int(u32(raw))
	if end < darwinACLAttrHeader || end > len(raw) {
		return nil, fmt.Errorf("invalid extended security size")
	}
	length := int(u32(raw[8:]))
	if length == 0 && end == darwinACLAttrHeader {
		return nil, nil
	}
	offset := 4 + int(int32(u32(raw[4:]))) // The offset starts at the attrreference.
	if offset < darwinACLAttrHeader || offset > end || length < darwinACLHeader || length > end-offset {
		return nil, fmt.Errorf("invalid extended security reference")
	}
	acl := raw[offset : offset+length]
	if u32(acl) != darwinACLMagic {
		return nil, fmt.Errorf("invalid extended security signature")
	}
	count := u32(acl[36:])
	if count == darwinACLNoEntries {
		count = 0
	}
	if count > darwinACLMaxEntries || len(acl) != darwinACLHeader+int(count)*darwinACEBytes {
		return nil, fmt.Errorf("invalid ACL entry count")
	}
	return acl[darwinACLHeader:], nil
}
