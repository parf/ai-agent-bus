package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Which launcher each script runs without AB_LAUNCHER, but on a Mac always the old one.
// The empty lines let each change alone, without a conflict with the others.
var scriptDefault = map[string]string{
	"claude": "new",

	"codex": "old",

	"opencode": "new",

	"agy": "old",
}

// The scripts src/launchers/ab-* in a release tree and in a checkout, both of stand-in
// programs that say which one ran, with which arguments.
func TestScriptsRunTheLauncherThatIsAskedFor(t *testing.T) {
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(path, text string) {
		t.Helper()
		path = filepath.Join(top, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeProgram(path, text); err != nil {
			t.Fatal(err)
		}
	}
	says := func(name string) string {
		return "#!/bin/sh\nprintf '" + name + "'\nprintf ' <%s>' \"$@\"\necho \" $default $bus\"\nexit 7\n"
	}
	put("bin/uname", "#!/bin/sh\necho \"$SYSTEM\"\n")
	put("bin/bun", says("bun"))
	put("bin/agent-bus", says("agent-bus from PATH"))
	put("checkout/go.mod", "")
	for _, tree := range []string{"release", "checkout", "bare"} {
		if tree != "bare" {
			put(tree+"/agent-bus", says(tree+"/agent-bus"))
		}
		put(tree+"/agent-bus-ts", says(tree+"/agent-bus-ts"))
	}
	if err := os.Mkdir(filepath.Join(top, "release/links"), 0o700); err != nil {
		t.Fatal(err)
	}
	put("blocked/agent-bus-ts", says("blocked/agent-bus-ts"))
	put("blocked/agent-bus", "")
	if err := os.Chmod(filepath.Join(top, "blocked/agent-bus"), 0o600); err != nil {
		t.Fatal(err)
	}
	for runtime, standard := range scriptDefault {
		script := "ab-" + runtime
		text, err := os.ReadFile("../../launchers/" + script)
		if err != nil {
			t.Fatal(err)
		}
		for _, tree := range []string{"release", "checkout", "bare", "blocked"} {
			put(tree+"/launchers/"+script, string(text))
		}
		// Reached as an installed command is: a link to a link.
		if err := os.Symlink(filepath.Join("../launchers", script), filepath.Join(top, "release/links", script)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(top, "release/links", script), filepath.Join(top, "bin", script)); err != nil {
			t.Fatal(err)
		}
		const args = " <--fresh> <two words> <> <--> <--help> kept kept\n"
		older := map[string]string{
			"release":  "release/agent-bus-ts <launcher> <" + runtime + ">" + args,
			"checkout": "bun <" + top + "/checkout/launchers/launcher.ts> <" + runtime + ">" + args,
			"bare":     "bare/agent-bus-ts <launcher> <" + runtime + ">" + args,
			"blocked":  "blocked/agent-bus-ts <launcher> <" + runtime + ">" + args,
		}
		newer := func(tree string) string { return tree + "/agent-bus <launcher> <" + runtime + ">" + args }
		no := func(tree string) string {
			return script + ": " + top + "/" + tree + "/agent-bus is missing or not executable; AB_LAUNCHER=old " + script + " starts without it\n"
		}
		unset, without := older, 7 // without: the exit code where agent-bus cannot be run
		if standard == "new" {
			unset = map[string]string{"release": newer("release"), "checkout": newer("checkout"), "bare": no("bare"), "blocked": no("blocked")}
			without = 1
		}
		for _, c := range []struct {
			path, system, choice string
			code                 int
			want                 string
		}{
			{"release/launchers/", "Linux", "-", 7, unset["release"]},
			{"release/launchers/", "Linux", "", 7, unset["release"]},
			{"checkout/launchers/", "Linux", "-", 7, unset["checkout"]},
			{"release/launchers/", "Linux", "old", 7, older["release"]},
			{"checkout/launchers/", "Linux", "old", 7, older["checkout"]},
			{"release/launchers/", "Linux", "new", 7, newer("release")},
			{"checkout/launchers/", "Linux", "new", 7, newer("checkout")},
			{"bin/", "Linux", "new", 7, newer("release")},
			{"bin/", "Linux", "old", 7, older["release"]},
			{"bin/", "Linux", "-", 7, unset["release"]},
			{"bare/launchers/", "Linux", "-", without, unset["bare"]}, // no other launcher than the script's own, unasked
			{"blocked/launchers/", "Linux", "-", without, unset["blocked"]},
			{"bare/launchers/", "Linux", "new", 1, no("bare")},
			{"blocked/launchers/", "Linux", "new", 1, no("blocked")},
			{"release/launchers/", "Linux", "go", 1, script + ": AB_LAUNCHER is old or new, not 'go'\n"},
			{"release/launchers/", "Darwin", "-", 7, older["release"]},
			{"release/launchers/", "Darwin", "", 7, older["release"]},
			{"checkout/launchers/", "Darwin", "-", 7, older["checkout"]},
			{"bare/launchers/", "Darwin", "-", 7, older["bare"]},
			{"release/launchers/", "Darwin", "old", 7, older["release"]},
			{"release/launchers/", "Darwin", "new", 1, script + ": AB_LAUNCHER=new does not work on macOS yet\n"},
			{"release/launchers/", "Darwin", "go", 1, script + ": AB_LAUNCHER is old or new, not 'go'\n"},
		} {
			cmd := exec.CommandContext(t.Context(), filepath.Join(top, c.path+script), "--fresh", "two words", "", "--", "--help")
			cmd.Env = []string{"PATH=" + top + "/bin:/usr/bin:/bin", "HOME=" + top, "SYSTEM=" + c.system,
				"default=kept", "bus=kept"} // the session keeps the caller's own variables
			if c.choice != "-" {
				cmd.Env = append(cmd.Env, "AB_LAUNCHER="+c.choice)
			}
			text, _ := cmd.CombinedOutput()
			if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
				t.Errorf("%s%s on %s, AB_LAUNCHER %q: %d, %s\nnot %s", c.path, script, c.system, c.choice, cmd.ProcessState.ExitCode(), text, c.want)
			}
		}
	}
}
