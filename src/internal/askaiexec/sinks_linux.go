package askaiexec

import (
	"fmt"
	"os"
	"path/filepath"
)

// A Sink is a profile entry that a host-side run of the CLI would load as
// executable configuration: hooks, MCP servers, plugins. The session never
// writes one. Each is a direct child of the session's writable root, because
// a read-only bind deeper down is lost when the session renames its parent.
type Sink struct {
	Path string
	Dir  bool
}

// Sinks lists the entries the caller provisions and the sandbox binds
// read-only for the runtime. The empty runtime is Claude.
func Sinks(runtime Runtime) []Sink {
	switch runtime {
	case "":
		// remote-settings.json caches server-managed settings, hooks included,
		// and the consent file approves them; workflows holds scripts Claude runs.
		return []Sink{{Path: "settings.json"}, {Path: "remote-settings.json"}, {Path: "remote-settings-consent.json"},
			{Path: "plugins", Dir: true}, {Path: "marketplace", Dir: true}, {Path: "workflows", Dir: true},
			{Path: "skills", Dir: true}, {Path: "commands", Dir: true}, {Path: "agents", Dir: true}}
	case Codex:
		// automations holds prompts the app server schedules; rules holds the
		// approval policy that lets a later run execute commands unasked.
		return []Sink{{Path: "config.toml"}, {Path: "hooks.json"}, {Path: ".env"},
			{Path: "plugins", Dir: true}, {Path: "skills", Dir: true},
			{Path: "automations", Dir: true}, {Path: "rules", Dir: true}}
	case OpenCode:
		return []Sink{{Path: "plugin", Dir: true}, {Path: "plugins", Dir: true}, {Path: "bin", Dir: true}}
	}
	return nil
}

// SessionRoot names the only part of a profile the session may write.
// OpenCode's documented sign-in also keeps config, state and cache in the
// profile; the session uses private copies, so those never enter the sandbox.
func SessionRoot(runtime Runtime, profile string) string {
	if runtime == OpenCode {
		return filepath.Join(profile, "opencode")
	}
	return profile
}

// SinkBinds returns the Bubblewrap arguments that keep every sink read-only
// over a writable bind of root at inside. A missing or wrong-typed sink is an
// error: the session could otherwise create it.
func SinkBinds(runtime Runtime, root, inside string) ([]string, error) {
	var args []string
	for _, sink := range Sinks(runtime) {
		path := filepath.Join(root, sink.Path)
		info, err := os.Lstat(path)
		if err != nil || info.IsDir() != sink.Dir || (!sink.Dir && !info.Mode().IsRegular()) {
			return nil, fmt.Errorf("Ask AI profile entry %s must exist before the session starts", path)
		}
		args = append(args, "--ro-bind", path, inside+"/"+sink.Path)
	}
	return args, nil
}
