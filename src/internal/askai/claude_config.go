package askai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Claude Code asks two first-run questions in a terminal before it serves
// anyone: its onboarding (which includes the theme) and whether to trust the
// directory it runs in. Ask AI's terminal is hidden, so the runner answers
// them in the person's Claude config before a start. It sets only these keys;
// every other value is kept as it was. It answers nothing about permission
// modes: Ask AI's own settings already carry those.
var ClaudeFirstRunKeys = []string{"hasCompletedOnboarding", "theme", "projects.<dir>.hasTrustDialogAccepted"}

const claudeConfigAttempts = 5

// beforeClaudeConfigSwap runs between writing the new file and checking the
// old one again; a test changes the file there.
var beforeClaudeConfigSwap = func() {}

// PrepareClaudeConfig answers Claude's first-run questions for dir in
// $CLAUDE_CONFIG_DIR/.claude.json or ~/.claude.json. The write is atomic: a
// temporary file beside it, synced, then renamed over it with the old mode and
// owner, and only when the file has not changed since it was read; a change
// in between is read again. A file that is not a JSON object is never replaced.
func PrepareClaudeConfig(env []string, dir string) error {
	path := filepath.Join(envValue(env, "HOME"), ".claude.json")
	if config := envValue(env, "CLAUDE_CONFIG_DIR"); config != "" {
		path = filepath.Join(config, ".claude.json")
	}
	for range claudeConfigAttempts {
		before, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return claudeConfigRefusal(path, err)
		}
		after, changed, err := claudeAnswered(before, filepath.Clean(dir))
		if err != nil {
			return claudeConfigRefusal(path, err)
		}
		if !changed {
			return nil
		}
		swapped, err := replaceIfUnchanged(path, before, after)
		if err != nil {
			return claudeConfigRefusal(path, err)
		}
		if swapped {
			return nil
		}
	}
	return claudeConfigRefusal(path, errors.New("it kept changing while Ask AI set it up; try again"))
}

func claudeConfigRefusal(path string, err error) error {
	return &Prerequisite{Hint: fmt.Sprintf("Ask AI could not prepare Claude's settings in %s: %v. Fix or move that file, then select Start again.", path, err), Runtime: "Claude Code"}
}

// claudeAnswered sets the first-run answers in a config, keeping every other
// value as its own JSON. It reports whether anything had to change.
func claudeAnswered(config []byte, dir string) ([]byte, bool, error) {
	top := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(config)) > 0 {
		if err := json.Unmarshal(config, &top); err != nil || top == nil {
			return nil, false, errors.New("it is not a JSON object")
		}
	}
	changed := false
	set := func(object map[string]json.RawMessage, key, value string, onlyIfAbsent bool) {
		if old, ok := object[key]; ok && (onlyIfAbsent || bytes.Equal(bytes.TrimSpace(old), []byte(value))) {
			return
		}
		object[key] = json.RawMessage(value)
		changed = true
	}
	set(top, "hasCompletedOnboarding", "true", false)
	set(top, "theme", `"dark"`, true)
	projects := map[string]json.RawMessage{}
	if raw, ok := top["projects"]; ok {
		if err := json.Unmarshal(raw, &projects); err != nil || projects == nil {
			return nil, false, errors.New("its projects are not a JSON object")
		}
	}
	project := map[string]json.RawMessage{}
	if raw, ok := projects[dir]; ok {
		if err := json.Unmarshal(raw, &project); err != nil || project == nil {
			return nil, false, fmt.Errorf("its project %s is not a JSON object", dir)
		}
	}
	set(project, "hasTrustDialogAccepted", "true", false)
	if !changed {
		return config, false, nil
	}
	encoded, err := json.Marshal(project)
	if err != nil {
		return nil, false, err
	}
	projects[dir] = encoded
	if top["projects"], err = json.Marshal(projects); err != nil {
		return nil, false, err
	}
	out, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// replaceIfUnchanged writes body over path through a synced temporary file in
// the same directory, keeping the file's mode and owner, unless path no
// longer holds before; then it reports false and writes nothing.
func replaceIfUnchanged(path string, before, body []byte) (bool, error) {
	mode := os.FileMode(0o600)
	uid, gid := -1, -1
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return false, errors.New("it is not a regular file")
		}
		mode = info.Mode().Perm()
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".ask-ai-*")
	if err != nil {
		return false, err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(body); err != nil {
		temp.Close()
		return false, err
	}
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		return false, err
	}
	if uid >= 0 && (uid != os.Geteuid() || gid != os.Getegid()) {
		if err := temp.Chown(uid, gid); err != nil {
			temp.Close()
			return false, err
		}
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return false, err
	}
	if err := temp.Close(); err != nil {
		return false, err
	}
	beforeClaudeConfigSwap()
	now, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if !bytes.Equal(now, before) {
		return false, nil
	}
	if err := os.Rename(name, path); err != nil {
		return false, err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		d.Sync()
		d.Close()
	}
	return true, nil
}

func envValue(env []string, key string) string {
	value := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			value = v
		}
	}
	return value
}

// StateDirRelative is the runner's Ask AI state directory under the login's home.
const StateDirRelative = ".local/state/agent-bus-ask-ai"

// WorkDirParts are the folders, under a login's home, of Ask AI's own working
// directory: an agent-bus folder, never the home folder itself, the one
// directory its runtimes are told to trust. Every install type uses it.
var WorkDirParts = []string{".local", "state", "agent-bus", "ask-ai", "work"}

// WorkDir is Ask AI's working directory for a home.
func WorkDir(home string) string { return filepath.Join(append([]string{home}, WorkDirParts...)...) }
