package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/authkeys"
	"golang.org/x/sys/unix"
)

const darwinInstallerKeyLimit = 16 * 1024

func darwinInstallerKeyUID() (uint32, error) {
	uid := os.Geteuid()
	if uid != 0 || (os.Getenv("SUDO_USER") == "" && os.Getenv("SUDO_UID") == "") {
		return uint32(uid), nil
	}
	if login, why := verifiedInvoker(); login == "" {
		return 0, fmt.Errorf("cannot verify the macOS installer for the first-user key: %s", why)
	}
	installer, err := strconv.ParseUint(os.Getenv("SUDO_UID"), 10, 32)
	return uint32(installer), err
}

func readDarwinInstallerKey(path string, owner uint32) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || st.Uid != owner {
		return nil, fmt.Errorf("%s must be a regular public key owned by installer uid %d", path, owner)
	}
	data, err := io.ReadAll(io.LimitReader(f, darwinInstallerKeyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > darwinInstallerKeyLimit {
		return nil, fmt.Errorf("%s exceeds the %d byte public-key limit", path, darwinInstallerKeyLimit)
	}
	key, err := authkeys.CanonicalPublicKey(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return []byte(key + "\n"), nil
}
