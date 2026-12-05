package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestBundleInstallDoesNotCopyQuarantine(t *testing.T) {
	testBundleInstallDoesNotCopyQuarantine(t, "com.apple.quarantine", unix.ENOATTR, false)
}
