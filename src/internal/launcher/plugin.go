package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

const pluginName, marketplace = "agent-bus@agent-bus-local", "agent-bus-local"

// LightPlugin says why a session under configHome would not get the light client,
// or nil: its plugin has to know it. It changes nothing.
func LightPlugin(configHome string) error {
	read := func(file string, into any) error {
		text, err := os.ReadFile(filepath.Join(configHome, "plugins", file))
		if err == nil {
			err = json.Unmarshal(text, into)
		}
		return err
	}
	var known map[string]struct{ Source struct{ Path string } }
	var installed struct{ Plugins map[string][]any }
	if read("known_marketplaces.json", &known) != nil || read("installed_plugins.json", &installed) != nil ||
		known[marketplace].Source.Path == "" || len(installed.Plugins[pluginName]) == 0 {
		return fmt.Errorf("the agent-bus plugin is not installed in %s", configHome)
	}
	manifest := filepath.Join(known[marketplace].Source.Path, "plugin/.claude-plugin/plugin.json")
	if text, err := os.ReadFile(manifest); err != nil || !strings.Contains(string(text), "exec agent-bus connector") {
		return fmt.Errorf("the agent-bus plugin at %s does not know the light client", manifest)
	}
	return nil
}

// BusTools as Run's face is the agent-bus that the session has as its bus tools.
const BusTools = "agent-bus"

// ownProgram is this launcher's program when it is agent-bus itself, or "": a
// launcher that was built alone has no bus tools. It is where the program is, so
// a build that replaces it there while the session runs is used too. A test sets it.
var ownProgram = func() string {
	if own, err := os.Executable(); err == nil && filepath.Base(own) == BusTools {
		return own
	}
	return ""
}

// programWait is how long an agent-bus has for the questions of serves. After
// programSlow the person is told what the start waits for. A test waits less.
var programWait, programSlow = 15 * time.Second, 2 * time.Second

// busTools gives the program of the session's bus tools: the agent-bus on env's PATH,
// or this launcher's own when that one is missing or cannot serve the session. A
// plugin starts it by its name, so then path has a folder first, in the run directory
// dir, that has nothing but the own program. path is what has to be the session's PATH,
// or "" for the one that it has.
//
// The folder of another session, from which this launcher was started, does not count and
// is left out: it goes with that session, and this one would go on with whatever
// agent-bus comes next.
func busTools(ctx context.Context, env []string, runtime, version, dir string, warn func(string)) (program, path string, err error) {
	was := setting(env, "PATH")
	entries := filepath.SplitList(was)
	kept := slices.DeleteFunc(slices.Clone(entries), func(entry string) bool {
		return filepath.Base(entry) == "bin" && filepath.Dir(filepath.Dir(entry)) == filepath.Dir(dir)
	})
	if len(kept) < len(entries) {
		was = strings.Join(kept, string(filepath.ListSeparator))
		path, env = was, append(slices.Clone(env), "PATH="+was)
	}
	if program, err = lookIn(env, BusTools); err == nil {
		err = serves(ctx, program, env, runtime, version, warn)
	}
	if err == nil {
		return program, path, nil
	}
	old := program
	if program = ownProgram(); program == "" || ctx.Err() != nil {
		return "", "", fmt.Errorf("%w; AB_LAUNCHER=old ab-%s starts without it", err, runtime)
	}
	if old != "" {
		warn(fmt.Sprintf("%v; this session uses %s", err, program))
	}
	if err := serves(ctx, program, env, runtime, version, warn); err != nil {
		return "", "", err
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		return "", "", err
	}
	if err := os.Symlink(program, filepath.Join(bin, BusTools)); err != nil {
		return "", "", err
	}
	path = bin
	if was != "" { // an empty entry would be the folder of the session
		path += string(filepath.ListSeparator) + was
	}
	if found, err := lookIn([]string{"PATH=" + path}, BusTools); err != nil || found != filepath.Join(bin, BusTools) {
		return "", "", fmt.Errorf("%s cannot stand in PATH, so the session would not find its bus tools", bin)
	}
	return program, path, nil
}

// serves says why program, an agent-bus, cannot serve a session of this launcher, or
// nil. It must be of version or later. And for a runtime without a channel it must know
// how to hand a message to the launcher: an older one writes Claude's form to the
// runtime, which drops it, and the message counts as delivered.
func serves(ctx context.Context, program string, env []string, runtime, version string, warn func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, programWait)
	defer cancel()
	defer time.AfterFunc(programSlow, func() {
		warn(fmt.Sprintf("waiting up to %s for %s", spoken(programWait), program))
	}).Stop()
	says := func(args ...string) string {
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Env = env
		cmd.WaitDelay = time.Second
		text, err := cmd.Output()
		if err != nil {
			return ""
		}
		first, _, _ := strings.Cut(string(text), "\n")
		return first
	}
	late := func(args string) error {
		if ctx.Err() == nil {
			return nil
		}
		return fmt.Errorf("%s did not answer %s in %s", program, args, spoken(programWait))
	}
	has := says("--version")
	if err := late("--version"); err != nil {
		return err
	}
	if !atLeast(has, version) {
		return fmt.Errorf("%s is not of version %s or later", program, version)
	}
	if !link.Handed(runtime) {
		return nil
	}
	hands := says("connector", "--hands-over")
	if err := late("connector --hands-over"); err != nil && hands != "yes" {
		return err
	}
	if hands != "yes" {
		return fmt.Errorf("%s cannot hand messages to this launcher", program)
	}
	return nil
}

// atLeast compares two versions, MAJOR.MINOR.PATCH.
func atLeast(has, want string) bool {
	h, w := strings.Split(strings.TrimSpace(has), "."), strings.Split(want, ".")
	if len(h) != 3 || len(w) != 3 {
		return false
	}
	for i := range w {
		a, err := strconv.Atoi(h[i])
		b, err2 := strconv.Atoi(w[i])
		if err != nil || err2 != nil || a != b {
			return err == nil && err2 == nil && a > b
		}
	}
	return true
}

// lookIn finds a program on the PATH of env.
func lookIn(env []string, name string) (string, error) {
	for _, dir := range filepath.SplitList(setting(env, "PATH")) {
		if program, err := exec.LookPath(filepath.Join(dir, name)); err == nil && filepath.IsAbs(program) {
			return program, nil
		}
	}
	return "", errors.New("there is no " + name + " on PATH")
}

// setting is the last value of name in env, or "".
func setting(env []string, name string) (value string) {
	for _, set := range env {
		if v, ok := strings.CutPrefix(set, name+"="); ok {
			value = v
		}
	}
	return value
}
