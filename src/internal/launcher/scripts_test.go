package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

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
	for _, runtime := range []string{"claude", "codex", "opencode", "agy"} {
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
		launch := func(tree string) string { return tree + "/agent-bus <launcher> <" + runtime + ">" + args }
		missing := func(tree string) string {
			return script + ": " + top + "/" + tree + "/agent-bus is missing or not executable\n"
		}
		for _, system := range []string{"Linux", "Darwin"} {
			for _, c := range []struct {
				path, choice string
				code         int
				want         string
			}{
				{"release/launchers/", "-", 7, launch("release")},
				{"checkout/launchers/", "-", 7, launch("checkout")},
				{"bin/", "-", 7, launch("release")},
				{"bin/", "old", 7, launch("release")},
				{"checkout/launchers/", "old", 7, launch("checkout")},
				{"bare/launchers/", "-", 1, missing("bare")},
				{"blocked/launchers/", "old", 1, missing("blocked")},
			} {
				cmd := exec.CommandContext(t.Context(), filepath.Join(top, c.path+script), "--fresh", "two words", "", "--", "--help")
				cmd.Env = []string{"PATH=" + top + "/bin:/usr/bin:/bin", "HOME=" + top, "SYSTEM=" + system,
					"default=kept", "bus=kept"} // the session keeps the caller's own variables
				if c.choice != "-" {
					cmd.Env = append(cmd.Env, "AB_LAUNCHER="+c.choice)
				}
				text, _ := cmd.CombinedOutput()
				if cmd.ProcessState.ExitCode() != c.code || string(text) != c.want {
					t.Errorf("%s%s on %s, AB_LAUNCHER %q: %d, %s\nnot %s", c.path, script, system, c.choice, cmd.ProcessState.ExitCode(), text, c.want)
				}
			}
		}
	}
}
