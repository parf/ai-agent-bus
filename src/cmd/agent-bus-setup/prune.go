package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// pruneReleases removes every release but keep, once an upgrade to keep has
// been checked and its recovery marker removed: a node keeps only its live
// release, and the way back is a reinstall (docs/07-setup.md#update-or-configure).
// It deletes nothing unless current still names keep, and leaves alone any
// entry that is not a plain release directory, such as the Mac .guard file or a
// staging directory, and any release a process still runs from, such as a
// runner the upgrade did not restart. A failure only warns: the upgrade has
// already succeeded.
func (p releasePaths) pruneReleases(keep string, warn io.Writer) []string {
	removed, err := p.pruneReleasesErr(keep)
	if err != nil {
		fmt.Fprintf(warn, "warning: older releases were not all removed: %v\n", err)
	}
	return removed
}

func (p releasePaths) pruneReleasesErr(keep string) ([]string, error) {
	current, err := p.currentReleaseID()
	if err != nil {
		return nil, fmt.Errorf("read current release: %w", err)
	}
	if current != keep {
		return nil, fmt.Errorf("current release is %s, not %s; nothing removed", current, keep)
	}
	releases := filepath.Join(p.root, "releases")
	if err := p.check(releases); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(releases)
	if err != nil {
		return nil, err
	}
	var removed []string
	var failed []string
	for _, e := range entries {
		name := e.Name()
		if name == keep || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(releases, name)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		if _, err := versionNumbers(releaseVersion(name)); err != nil {
			continue
		}
		if err := p.check(path); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		if pids := releaseProcesses(path); len(pids) > 0 {
			failed = append(failed, fmt.Sprintf("%s: kept, still running as process %s; the next upgrade removes it", name, strings.Join(pids, ", ")))
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		removed = append(removed, name)
	}
	if err := syncDir(releases); err != nil {
		failed = append(failed, err.Error())
	}
	if len(failed) > 0 {
		return removed, fmt.Errorf("%s", strings.Join(failed, "; "))
	}
	return removed, nil
}

func reportPrunedReleases(out io.Writer, removed []string) {
	if len(removed) > 0 {
		fmt.Fprintf(out, "removed older releases: %s\n", strings.Join(removed, ", "))
	}
}

// releaseProcesses names the processes running a program from dir, or naming
// a path in it as an argument. It reads /proc; where there is none (macOS,
// whose upgrade restarts every job it runs) it finds nothing.
var releaseProcesses = procReleaseProcesses

func procReleaseProcesses(dir string) []string {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	prefix := dir + "/"
	var pids []string
	for _, e := range entries {
		pid := e.Name()
		if pid == "" || strings.Trim(pid, "0123456789") != "" {
			continue
		}
		if exe, err := os.Readlink(filepath.Join("/proc", pid, "exe")); err == nil && strings.HasPrefix(exe, prefix) {
			pids = append(pids, pid)
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
		if err != nil {
			continue
		}
		for _, arg := range strings.Split(string(cmdline), "\x00") {
			if strings.HasPrefix(arg, prefix) {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}
