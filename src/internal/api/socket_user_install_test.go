package api

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A Mac user install binds in ~/.local/state/agent-bus (docs/platforms/macos.md).
// Discovery tries it beside the system install: first for the user install's
// own programs, after the system directory for every other program.

func pathsOf(dirs []SocketDir) []string {
	var paths []string
	for _, dir := range dirs {
		paths = append(paths, dir.Path)
	}
	return paths
}

func withUserInstallProgram(t *testing.T, yes bool) {
	t.Helper()
	saved := runningFromUserInstall
	runningFromUserInstall = func(func(string) string) bool { return yes }
	t.Cleanup(func() { runningFromUserInstall = saved })
}

func TestDarwinSocketDirsOrderTheUserInstall(t *testing.T) {
	temp := func() (string, error) { return "/private/var/folders/x/T", nil }
	env := map[string]string{"HOME": "/Users/alice", "XDG_RUNTIME_DIR": "/run/user/501"}
	getenv := func(key string) string { return env[key] }
	cases := []struct {
		name  string
		own   bool
		state string
		want  []string
	}{
		{"another program", false, "", []string{"/run/user/501/agent-bus", darwinRuntimeDir, "/Users/alice/.local/state/agent-bus", "/private/var/folders/x/T/agent-bus"}},
		{"the user install's own program", true, "", []string{"/run/user/501/agent-bus", "/Users/alice/.local/state/agent-bus", darwinRuntimeDir, "/private/var/folders/x/T/agent-bus"}},
		{"XDG_STATE_HOME", true, "/Users/alice/state", []string{"/run/user/501/agent-bus", "/Users/alice/state/agent-bus", darwinRuntimeDir, "/private/var/folders/x/T/agent-bus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withUserInstallProgram(t, tc.own)
			env["XDG_STATE_HOME"] = tc.state
			got := pathsOf(socketDirs("darwin", getenv, 501, temp))
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Fatalf("socket directories = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLinuxHasNoUserInstallSocketDir(t *testing.T) {
	withUserInstallProgram(t, true)
	getenv := func(key string) string { return map[string]string{"HOME": "/home/alice"}[key] }
	if got := pathsOf(socketDirs("linux", getenv, 1000, nil)); len(got) != 1 || got[0] != linuxRuntimeDir {
		t.Fatalf("Linux socket directories = %q", got)
	}
}

// The Mac case from the owner: a disabled system install's directory the
// caller cannot enter is reported as tried and does not hide the user install.
func TestUnreachableSystemDirDoesNotHideTheUserInstall(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root enters any directory")
	}
	base := shortSocketDir(t)
	system := filepath.Join(base, "sys")
	if err := os.Mkdir(system, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(system, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(system, 0o700) })
	state := filepath.Join(base, "home", ".local/state")
	if err := os.MkdirAll(filepath.Join(state, "agent-bus"), 0o700); err != nil {
		t.Fatal(err)
	}
	own, err := listenTestUnix(t, filepath.Join(state, "agent-bus", "user-tester.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { own.Close() })
	withUserInstallProgram(t, false)
	getenv := func(key string) string { return map[string]string{"XDG_STATE_HOME": state}[key] }
	dirs := socketDirs("darwin", getenv, os.Getuid(), func() (string, error) { return filepath.Join(base, "native"), nil })
	if dirs[0].Path != darwinRuntimeDir {
		t.Fatalf("socket directories = %q", pathsOf(dirs))
	}
	dirs[0].Path, dirs[0].systemAccount = system, ""
	got, err := discoverSocket(dirs, "tester", false, os.Getuid())
	if err != nil || got != filepath.Join(state, "agent-bus", "user-tester.sock") {
		t.Fatalf("discovery = %q, %v; want the user install's socket", got, err)
	}
	// With nothing in the user install either, the system directory is listed as tried.
	own.Close()
	os.Remove(filepath.Join(state, "agent-bus", "user-tester.sock"))
	_, err = discoverSocket(dirs, "tester", false, os.Getuid())
	if err == nil || !strings.Contains(err.Error(), filepath.Join(system, "user-tester.sock")+" (permission denied)") {
		t.Fatalf("the unreachable system directory is not listed as tried: %v", err)
	}
}

func TestMissingDaemonListsEveryMacLocation(t *testing.T) {
	base := shortSocketDir(t)
	withUserInstallProgram(t, false)
	env := map[string]string{"XDG_RUNTIME_DIR": filepath.Join(base, "xdg"), "HOME": filepath.Join(base, "home")}
	dirs := socketDirs("darwin", func(key string) string { return env[key] }, os.Getuid(), func() (string, error) { return filepath.Join(base, "native"), nil })
	dirs[1].Path, dirs[1].systemAccount = filepath.Join(base, "sys"), ""
	_, err := discoverSocket(dirs, "tester", false, os.Getuid())
	for _, want := range []string{
		filepath.Join(base, "xdg", "agent-bus", "user-tester.sock") + " (missing)",
		filepath.Join(base, "sys", "user-tester.sock") + " (missing)",
		filepath.Join(base, "home", ".local/state/agent-bus", "user-tester.sock") + " (missing)",
		filepath.Join(base, "native", "agent-bus", "user-tester.sock") + " (missing)",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("not-found error lacks %q: %v", want, err)
		}
	}
}

func TestUserInstallProgramIsKnownByItsResolvedExecutable(t *testing.T) {
	home := shortSocketDir(t)
	release := filepath.Join(home, ".local/lib/agent-bus/releases/r1")
	bin := filepath.Join(home, ".local/bin")
	for _, dir := range []string{release, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(release, "agent-bus")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(bin, "agent-bus")
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	if !isUserInstallProgram(home, link) {
		t.Fatal("the command link into the user install was not recognised")
	}
	if isUserInstallProgram(home, "/usr/local/bin/agent-bus") || isUserInstallProgram("", link) {
		t.Fatal("a program outside the user install was taken for it")
	}
}

// An explicit address is never replaced, but a missing one names its source
// and the search that unsetting it would run.
func TestMissingExplicitSocketNamesItsSourceAndTheSearch(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "bus.sock")
	t.Setenv("AGENT_BUS_ADDR", missing)
	err := ExplicitSocketMissing(missing)
	if err == nil || !strings.HasPrefix(err.Error(), "AGENT_BUS_ADDR="+missing+" (from the environment) not found; unset it to search: ") {
		t.Fatalf("environment address: %v", err)
	}
	for _, dir := range SocketDirs(runtime.GOOS, os.Getenv, os.Getuid()) {
		if dir.Path != "" && !strings.Contains(err.Error(), dir.Path) {
			t.Fatalf("the search list lacks %s: %v", dir.Path, err)
		}
	}
	t.Setenv("AGENT_BUS_ADDR", "")
	if err := ExplicitSocketMissing(missing); err == nil || !strings.HasPrefix(err.Error(), "--addr "+missing+" not found; unset it to search: ") {
		t.Fatalf("flag address: %v", err)
	}
	client, base := DialClient(missing)
	if _, err := client.Get(base + "/status"); err == nil || !strings.Contains(err.Error(), "--addr "+missing+" not found") {
		t.Fatalf("a dial of the missing address does not say so: %v", err)
	}
	for _, addr := range []string{"", "http://127.0.0.1:1", t.TempDir()} {
		if err := ExplicitSocketMissing(addr); err != nil {
			t.Fatalf("%q: %v", addr, err)
		}
	}
}
