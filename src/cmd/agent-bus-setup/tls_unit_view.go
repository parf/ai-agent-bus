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

// The unit and the TLS preflight share one filesystem view. In-place
// upgrades keep their installed unit, so only a rewrite checks these masks.
var linuxDaemonUnitView, linuxDaemonTLSMasks = daemonUnitView()

func daemonUnitView() (string, []daemonTLSMask) {
	rules := []struct {
		setting string
		hidden  []string
	}{
		{"ProtectSystem=strict", nil}, // read-only, still readable
		{"ProtectHome=yes", []string{"/home", "/root", "/run/user"}},
		{"PrivateTmp=yes", []string{"/tmp", "/var/tmp"}},
		{"ReadWritePaths=" + svcHome + " " + logDir, nil},
	}

	var lines strings.Builder
	var masks []daemonTLSMask
	for _, rule := range rules {
		lines.WriteString(rule.setting)
		lines.WriteByte('\n')
		for _, root := range rule.hidden {
			masks = append(masks, daemonTLSMask{root: root, setting: rule.setting})
		}
	}
	return lines.String(), masks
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
