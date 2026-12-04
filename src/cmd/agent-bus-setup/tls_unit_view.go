package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type daemonTLSMask struct {
	root, setting string
}

// The generated unit masks these paths. In-place upgrades keep the old unit
// and its filesystem view, so only setup's replacement checks this list.
var linuxDaemonTLSMasks = []daemonTLSMask{
	{"/home", "ProtectHome=yes"},
	{"/root", "ProtectHome=yes"},
	{"/run/user", "ProtectHome=yes"},
	{"/tmp", "PrivateTmp=yes"},
	{"/var/tmp", "PrivateTmp=yes"},
}

func (c *tlsChoice) checkTLSUnitPaths(masks []daemonTLSMask) error {
	if !c.carried || len(masks) == 0 {
		return nil
	}
	paths, err := tlsReadPaths(c.dir)
	if err == nil {
		for _, path := range paths {
			if err = checkTLSUnitPath(path, masks); err != nil {
				break
			}
		}
	}
	if err != nil {
		return fmt.Errorf("cannot keep TLS from %q in the rewritten daemon unit: %w", c.dir, err)
	}
	return nil
}

// Check every component including the links in a resolution chain. A path
// can end outside a masked directory while still requiring traversal of it.
func checkTLSUnitPath(path string, masks []daemonTLSMask) error {
	remaining := strings.Split(path, "/")
	resolved := "/"
	followed := 0
	for len(remaining) != 0 {
		leaf := remaining[0]
		remaining = remaining[1:]
		switch leaf {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, leaf)
		for _, mask := range masks {
			if next == mask.root {
				return fmt.Errorf("%s hides %q", mask.setting, mask.root)
			}
		}
		st, err := os.Lstat(next)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink == 0 {
			resolved = next
			continue
		}
		followed++
		if followed > 40 {
			return fmt.Errorf("too many symbolic links in %q", path)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return err
		}
		if filepath.IsAbs(target) {
			resolved = "/"
		}
		remaining = append(strings.Split(target, "/"), remaining...)
	}
	return nil
}
