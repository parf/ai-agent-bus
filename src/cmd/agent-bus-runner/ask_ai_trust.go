//go:build linux || darwin

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/parf/ai-agent-bus/internal/askai"
)

// Claude asks whether it may trust a folder before its first session there.
// The macOS session starts in a real directory, and the runner sends that
// dialog no key. It records the answer for the one dedicated directory in the
// dedicated profile's own state before launch (Q434), and changes no other
// key. The file also holds Claude's account, so a shape the runner does not
// know is refused, never rewritten.
func recordAskAITrust(profile, workdir string, version func() string) error {
	const name, flag = ".claude.json", "hasTrustDialogAccepted"
	unknown := func(what string) error {
		return &askai.Prerequisite{Runtime: "Claude Code", Hint: "Ask AI cannot record trust for its working directory: " +
			what + " in " + profile + "/" + name + " is not in a form this runner knows (" + version() + "). Update AgentBus, or report this Claude version."}
	}
	object := func(raw json.RawMessage, what string) (map[string]json.RawMessage, error) {
		fields := map[string]json.RawMessage{}
		if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fields, nil
		}
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil, unknown(what)
		}
		return fields, nil
	}
	dir, err := os.OpenRoot(profile)
	if err != nil {
		return err
	}
	defer dir.Close()
	data, err := dir.ReadFile(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	top, err := object(data, "the state")
	if err != nil {
		return err
	}
	projects, err := object(top["projects"], "the projects key")
	if err != nil {
		return err
	}
	project, err := object(projects[workdir], "the project entry")
	if err != nil {
		return err
	}
	if raw, present := project[flag]; present {
		var trusted bool
		if json.Unmarshal(raw, &trusted) != nil {
			return unknown("the " + flag + " key")
		}
		if trusted {
			return nil
		}
	}
	project[flag] = json.RawMessage("true")
	for _, level := range []struct {
		into map[string]json.RawMessage
		key  string
		from map[string]json.RawMessage
	}{{projects, workdir, project}, {top, "projects", projects}} {
		raw, err := json.Marshal(level.from)
		if err != nil {
			return err
		}
		level.into[level.key] = raw
	}
	body, err := json.MarshalIndent(top, "", "  ")
	if err != nil {
		return err
	}
	// What is written must itself pass the check every start makes.
	if key, err := askAIClaudeMCPKey(body); err != nil || key != "" {
		return unknown("the MCP server list")
	}
	return writeAskAIProfileFile(dir, name, append(body, '\n'))
}
