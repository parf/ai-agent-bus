package core

import (
	"fmt"
	"strings"
)

// A name with ":" is a mounted name: an upstream mount's prefix, then the
// remote name (protocol.ParseName). Only that mount creates its records, so
// every local path that creates a record or a User refuses one, and no local
// record can take a name a mount will show
// (Plans/R1.0-Release/federation.md#names).
//
// The check is the ":" itself, not the parsed prefix, so a Group whose own
// part holds one, such as @alice/g:x, is refused as well.
func localName(name string) error {
	if strings.Contains(name, ":") {
		return fmt.Errorf("%w: %s is a mounted name, and only its mount creates one", ErrBadName, name)
	}
	return nil
}
