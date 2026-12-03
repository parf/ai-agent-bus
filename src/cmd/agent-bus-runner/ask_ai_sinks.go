//go:build linux || darwin

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
)

// The owner signs in by running the CLI on the host against the dedicated
// profile. Whatever that run would load as hooks, MCP servers or plugins is a
// sink: the runner owns it, the sandbox binds it read-only, and a start
// refuses a profile whose sinks no longer hold what the runner left there.

func askAISinkRefusal(label, path, why string) error {
	return &askai.Prerequisite{Runtime: label, Hint: "Ask AI's dedicated " + label + " profile has " + why +
		" that a host-side run of the CLI would load: " + path + ". Review and remove it, then reopen Ask AI."}
}

// Claude's sinks carry runner-written files. Their hashes live beside the
// profile, never inside a sandbox mount.
func askAIClaudeManifest(state string) string { return filepath.Join(state, "claude.sinks.json") }

// Hash every file below the sinks, keyed by its path in the profile.
func askAISinkFiles(root string, sinks []askaiexec.Sink) (map[string]string, error) {
	found := map[string]string{}
	for _, sink := range sinks {
		err := filepath.WalkDir(filepath.Join(root, sink.Path), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			sum := sha256.Sum256(data)
			found[rel] = hex.EncodeToString(sum[:])
			return err
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return found, nil
}

// Refuse a sink file the runner did not write, or one changed since. A
// profile from before the manifest has none: provisioning rebuilds its sinks.
func checkAskAIClaudeSinks(state, profile string) error {
	data, err := os.ReadFile(askAIClaudeManifest(state))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	want := map[string]string{}
	if err == nil {
		err = json.Unmarshal(data, &want)
	}
	if err != nil {
		return fmt.Errorf("reading the Ask AI sink manifest: %w", err)
	}
	found, err := askAISinkFiles(profile, askaiexec.Sinks(""))
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(found))
	for path := range found {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if _, known := want[path]; !known {
			return askAISinkRefusal("Claude", filepath.Join(profile, path), "an unexpected file")
		}
		if want[path] != found[path] {
			return askAISinkRefusal("Claude", filepath.Join(profile, path), "a changed file")
		}
	}
	return nil
}

// .claude.json has to stay writable for Claude's own state, and it can also
// declare MCP servers. Refuse the start when it does, or when one of the
// backups Claude keeps of it does.
func checkAskAIClaudeState(profile string) error {
	paths := []string{filepath.Join(profile, ".claude.json")}
	backups, err := os.ReadDir(filepath.Join(profile, "backups"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, backup := range backups {
		if !backup.IsDir() {
			paths = append(paths, filepath.Join(profile, "backups", backup.Name()))
		}
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && len(bytes.TrimSpace(data)) == 0) {
			continue
		}
		key := ""
		if err == nil {
			key, err = askAIClaudeMCPKey(data)
		}
		if err != nil {
			return askAISinkRefusal("Claude", path, "state that cannot be read")
		}
		if key != "" {
			return askAISinkRefusal("Claude", path, "an MCP server entry under the key "+key)
		}
	}
	return nil
}

// Name the first key that declares an MCP server. Keys match exactly, as
// Claude reads them: a decode into a struct would let a differently cased
// twin overwrite the entry it checks.
func askAIClaudeMCPKey(data []byte) (string, error) {
	object := func(raw json.RawMessage) (map[string]json.RawMessage, error) {
		var fields map[string]json.RawMessage
		if len(raw) == 0 {
			return nil, nil
		}
		return fields, json.Unmarshal(raw, &fields)
	}
	top, err := object(data)
	if err != nil {
		return "", err
	}
	servers, err := object(top["mcpServers"])
	if err != nil || len(servers) != 0 {
		return "mcpServers", err
	}
	projects, err := object(top["projects"])
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(projects))
	for name := range projects {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		project, err := object(projects[name])
		if err != nil {
			return "", err
		}
		servers, err := object(project["mcpServers"])
		if err != nil || len(servers) != 0 {
			return "projects." + name + ".mcpServers", err
		}
	}
	return "", nil
}

// Rebuild every Claude sink from the runner's own content and record what
// was written. The manifest is absent while the sinks are in flux, so an
// interrupted rebuild starts over.
func provisionAskAIClaudeSinks(state, profile string, seen askAIClaudeView) error {
	manifest := askAIClaudeManifest(state)
	if err := os.Remove(manifest); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	dir, err := os.OpenRoot(profile)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, sink := range askaiexec.Sinks("") {
		if !sink.Dir {
			// An empty object stands where Claude would cache what it was sent.
			// provisionAskAIProfile then writes the real settings.json.
			if err := writeAskAIProfileFile(dir, sink.Path, []byte("{}\n")); err != nil {
				return err
			}
			continue
		}
		if err := dir.RemoveAll(sink.Path); err != nil {
			return err
		}
		if err := dir.Mkdir(sink.Path, 0700); err != nil {
			return err
		}
	}
	if err := provisionAskAIProfile(profile, seen); err != nil {
		return err
	}
	written, err := askAISinkFiles(profile, askaiexec.Sinks(""))
	if err != nil {
		return err
	}
	body, err := json.MarshalIndent(written, "", "  ")
	if err != nil {
		return err
	}
	staged := manifest + ".staged"
	if err := os.WriteFile(staged, append(body, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(staged, manifest)
}

// A native sink is a placeholder: the session's own policy comes from the
// adapter, so the profile's copy stays as the runner created it.
func askAINativePlaceholder(sink askaiexec.Sink) []byte {
	if sink.Path == "hooks.json" {
		return []byte("{}\n")
	}
	return nil
}

func provisionAskAINativeSinks(runtime askaiexec.Runtime, profile string, uid int) error {
	label := askAIRuntimeName(runtime)
	root := askaiexec.SessionRoot(runtime, profile)
	if root != profile {
		if err := makeAskAIDir(root, uid, 0077); err != nil {
			return err
		}
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	for _, sink := range askaiexec.Sinks(runtime) {
		path := filepath.Join(root, sink.Path)
		info, err := dir.Lstat(sink.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist) && sink.Dir:
			err = dir.Mkdir(sink.Path, 0700)
		case errors.Is(err, fs.ErrNotExist):
			err = writeAskAIProfileFile(dir, sink.Path, askAINativePlaceholder(sink))
		case err != nil:
		case sink.Dir != info.IsDir() || (!sink.Dir && !info.Mode().IsRegular()):
			return askAISinkRefusal(label, path, "an entry of the wrong kind")
		case sink.Dir:
			var entries []fs.DirEntry
			if entries, err = os.ReadDir(path); err == nil && len(entries) != 0 {
				return askAISinkRefusal(label, filepath.Join(path, entries[0].Name()), "an unexpected file")
			}
		default:
			var data []byte
			if data, err = os.ReadFile(path); err == nil && !bytes.Equal(data, askAINativePlaceholder(sink)) {
				return askAISinkRefusal(label, path, "a changed file")
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func askAIRuntimeName(runtime askaiexec.Runtime) string {
	switch runtime {
	case askaiexec.Codex:
		return "Codex"
	case askaiexec.OpenCode:
		return "OpenCode"
	default:
		return "Claude Code"
	}
}
