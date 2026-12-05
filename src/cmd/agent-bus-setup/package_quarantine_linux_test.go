package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestBundleInstallDoesNotCopyQuarantine(t *testing.T) {
	testBundleInstallDoesNotCopyQuarantine(t, "user.com.apple.quarantine", unix.ENODATA, true)
}
