package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

// BusTools finds the agent-bus on env's PATH, which the runtime starts as the
// session's bus tools.
func BusTools(env []string, runtime string) (string, error) {
	program, err := lookIn(env, "agent-bus")
	if err != nil {
		return "", fmt.Errorf("%w%s", err, without(runtime))
	}
	return program, nil
}

func without(runtime string) string {
	return fmt.Sprintf("; AB_LAUNCHER=old ab-%s starts without it", runtime)
}

// programWait is how long agent-bus has for busProgram's two questions. A test waits
// less.
var programWait = 15 * time.Second

// busProgram says why the agent-bus on env's PATH, which the runtime starts as the
// session's bus tools, cannot serve a session of this launcher, or nil. It must be of
// version or later. And for a runtime without a channel it must know how to hand a
// message to the launcher: an older one writes Claude's form to the runtime, which
// drops it, and the message counts as delivered.
func busProgram(ctx context.Context, env []string, runtime, version string) error {
	program, err := BusTools(env, runtime)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, programWait)
	defer cancel()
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
		return fmt.Errorf("%s did not answer %s in %s%s", program, args, spoken(programWait), without(runtime))
	}
	has := says("--version")
	if err := late("--version"); err != nil {
		return err
	}
	if !atLeast(has, version) {
		return fmt.Errorf("%s is not of version %s or later%s", program, version, without(runtime))
	}
	if !link.Handed(runtime) {
		return nil
	}
	hands := says("connector", "--hands-over")
	if err := late("connector --hands-over"); err != nil && hands != "yes" {
		return err
	}
	if hands != "yes" {
		return fmt.Errorf("%s cannot hand messages to this launcher%s", program, without(runtime))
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
