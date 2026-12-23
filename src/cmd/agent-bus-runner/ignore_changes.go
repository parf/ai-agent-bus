package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// checkIgnoredPaths refuses an ignore_changes entry that is, or is a folder above, a file whose
// change must always count: the agent's own description files and what its command names
// (docs/runner/configuration.md#package-options). dir is the package's resolved directory.
func (a agentFile) checkIgnoredPaths(dir string) error {
	if len(a.IgnoreChanges) == 0 {
		return nil
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	type protected struct{ path, why string }
	var list []protected
	protect := func(path, why string) {
		for _, p := range linkedPaths(root, path) {
			list = append(list, protected{p, why})
		}
	}
	for _, name := range []string{"agent.json", "protocol.json", "env.dist"} {
		protect(filepath.Join(root, name), "which the runner reads")
	}
	if a.Image != "" {
		protect(filepath.Join(root, a.Image), "the agent's image")
	}
	for _, path := range commandFiles(root, a.Command) {
		protect(path, "which command names")
	}
	for _, entry := range a.IgnoreChanges {
		for _, p := range list {
			if p.path == entry {
				return fmt.Errorf("agent.json: ignore_changes %q is a file whose changes always count, %s", entry, p.why)
			}
			if strings.HasPrefix(p.path, entry+"/") {
				return fmt.Errorf("agent.json: ignore_changes %q holds %s, %s; its changes always count", entry, p.path, p.why)
			}
		}
	}
	return nil
}

// commandFiles are the existing files a command line names: relative words as paths in the
// package at root, absolute ones as written. The line is split at whitespace, not read as a shell
// would, so a file named another way is not found.
func commandFiles(root, line string) []string {
	var files []string
	for _, word := range strings.Fields(line) {
		if n := len(word); n >= 2 && word[0] == word[n-1] && (word[0] == '\'' || word[0] == '"') {
			word = word[1 : n-1]
		}
		if !filepath.IsAbs(word) {
			word = filepath.Join(root, word)
		}
		if info, err := os.Lstat(word); err == nil && !info.IsDir() {
			files = append(files, word)
		}
	}
	return files
}

// linkHops bounds how many links one path is followed through, so a loop ends.
const linkHops = 40

// linkedPaths is an absolute path followed link by link: its own place in the package at root,
// and that of every link on the way and of what they lead to. A place outside begins with "..",
// which no entry may, so it protects nothing.
func linkedPaths(root, path string) []string {
	var found []string
	record := func(path string) {
		if rel, err := filepath.Rel(root, path); err == nil {
			found = append(found, filepath.ToSlash(rel))
		}
	}
	record(path)
	split := func(path string) []string { return strings.Split(path, string(filepath.Separator)) }
	// done holds no link; rest is still to be followed from there.
	done, rest := string(filepath.Separator), split(path)
	for hops := 0; len(rest) > 0; {
		// Join takes "", "." and ".." as a path does: done has no link for ".." to step out of.
		next := filepath.Join(done, rest[0])
		rest = rest[1:]
		target, err := os.Readlink(next)
		if err != nil {
			done = next
			continue
		}
		record(filepath.Join(next, filepath.Join(rest...)))
		if hops++; hops > linkHops {
			return found
		}
		if filepath.IsAbs(target) {
			done = string(filepath.Separator)
		}
		rest = append(split(target), rest...)
	}
	record(done)
	return found
}
