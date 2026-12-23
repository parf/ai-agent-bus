package api

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDarwinSocketDirsUseTheNativeTempDirAcrossSessions(t *testing.T) {
	base := shortSocketDir(t)
	native := filepath.Join(base, "native")
	temp := filepath.Join(native, "agent-bus")
	xdg := filepath.Join(base, "xdg")
	if err := os.MkdirAll(temp, 0o700); err != nil {
		t.Fatal(err)
	}
	lookup := func() (string, error) { return native, nil }
	for _, tc := range []struct{ name, tmp, xdg string }{
		{name: "SSH without TMPDIR"},
		{name: "matching GUI TMPDIR", tmp: native, xdg: xdg},
		{name: "different shell TMPDIR", tmp: filepath.Join(base, "other"), xdg: xdg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"TMPDIR": tc.tmp, "XDG_RUNTIME_DIR": tc.xdg}
			getenv := func(key string) string { return env[key] }
			dirs := socketDirs("darwin", getenv, os.Getuid(), lookup)
			var paths []string
			for _, candidate := range dirs {
				if candidate.admissionErr != nil {
					t.Fatalf("candidate %s: %v", candidate.Path, candidate.admissionErr)
				}
				paths = append(paths, candidate.Path)
			}
			want := []string{"/usr/local/var/run/agent-bus", temp}
			if tc.xdg != "" {
				want = append([]string{filepath.Join(xdg, "agent-bus")}, want...)
			}
			if !slices.Equal(paths, want) {
				t.Fatalf("macOS candidates = %v, want %v", paths, want)
			}
			if got, err := defaultSocket("darwin", getenv, os.Getuid(), dirs); got != filepath.Join(temp, "bus.sock") || err != nil {
				t.Fatalf("daemon default = %q, %v", got, err)
			}
		})
	}

	// Use an isolated installed path when checking selection, so this can also
	// run on a Mac with the real service installed.
	dirs := socketDirs("darwin", func(string) string { return "" }, os.Getuid(), lookup)
	dirs[0].Path = filepath.Join(base, "absent-installation")
	for _, tc := range []struct {
		token bool
		file  string
	}{{false, "user-tester.sock"}, {true, "bus.sock"}} {
		want := filepath.Join(temp, tc.file)
		listener, err := listenTestUnix(t, want)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		if got, err := discoverSocket(dirs, "tester", tc.token, os.Getuid()); got != want || err != nil {
			t.Errorf("token=%v: socket = %q, %v; want %q", tc.token, got, err, want)
		}
	}
}

func TestDarwinUntrustedTempSocketIsNeverSelected(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason string
		mode   os.FileMode
		uid    int
		link   bool
	}{
		{name: "group writable", reason: "directory is group- or other-writable", mode: 0o770, uid: os.Getuid()},
		{name: "other writable", reason: "directory is group- or other-writable", mode: 0o702, uid: os.Getuid()},
		{name: "owned by another user", reason: "directory is not owned by an admitted account (owner ", mode: 0o700, uid: os.Getuid() + 1},
		{name: "symlink", reason: "not a real directory", mode: 0o700, uid: os.Getuid(), link: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := shortSocketDir(t)
			candidate := filepath.Join(base, "agent-bus")
			real := candidate
			if tc.link {
				real = filepath.Join(base, "target")
			}
			if err := os.Mkdir(real, 0o700); err != nil {
				t.Fatal(err)
			}
			listener, err := listenTestUnix(t, filepath.Join(real, "bus.sock"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			if err := os.Chmod(real, tc.mode); err != nil {
				t.Fatal(err)
			}
			if tc.link {
				if err := os.Symlink(real, candidate); err != nil {
					t.Fatal(err)
				}
			}
			getenv := func(key string) string {
				if key == "XDG_RUNTIME_DIR" {
					return base // Another reference to the same unsafe directory.
				}
				return ""
			}
			dirs := socketDirs("darwin", getenv, tc.uid, func() (string, error) { return base, nil })
			dirs[1].Path = filepath.Join(base, "absent-installation")
			if got, err := discoverSocket(dirs, "tester", true, tc.uid); got != filepath.Join(dirs[1].Path, "bus.sock") || err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("unsafe temp socket selected or unexplained: %q, %v", got, err)
			}
			if err := prepareSocketDir(candidate, "darwin", tc.uid, dirs); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("unsafe daemon bind directory was accepted: %v", err)
			}
			if st, err := os.Stat(real); err != nil || st.Mode().Perm() != tc.mode {
				t.Fatalf("directory mode changed on rejection: %v, %v", st, err)
			}
		})
	}
}

func TestDarwinTempLookupDoesNotFallBackToEnvironment(t *testing.T) {
	for _, tc := range []struct {
		output string
		err    error
		want   string
	}{
		{output: "/var/folders/test/T/\n", want: "/var/folders/test/T"},
		{output: "undefined\n"}, {output: "/tmp\n"}, {output: "/private/tmp/\n"}, {output: "/tmp/other\n"}, {output: "/private/tmp/other\n"},
		{err: errors.New("getconf unavailable")},
	} {
		got, err := readDarwinTempDir(func(name string, args ...string) ([]byte, error) {
			if name != "/usr/bin/getconf" || !slices.Equal(args, []string{"DARWIN_USER_TEMP_DIR"}) {
				t.Fatalf("unexpected command: %s %v", name, args)
			}
			return []byte(tc.output), tc.err
		})
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("getconf output %q, error %v: got %q, %v", tc.output, tc.err, got, err)
		}
	}
	base := shortSocketDir(t)
	getenv := func(key string) string {
		if key == "TMPDIR" {
			return base
		}
		return ""
	}
	dirs := socketDirs("darwin", getenv, os.Getuid(), func() (string, error) { return "", errors.New("getconf unavailable") })
	dirs[0].Path = filepath.Join(base, "absent-installation")
	if got, err := discoverSocket(dirs, "tester", true, os.Getuid()); got != filepath.Join(dirs[0].Path, "bus.sock") || err == nil || !strings.Contains(err.Error(), "Darwin user temp directory (unavailable: getconf unavailable)") {
		t.Fatalf("missing native path: got %q, %v", got, err)
	}
	if got, err := defaultSocket("darwin", getenv, os.Getuid(), dirs); got != "" || err == nil || !strings.Contains(err.Error(), "--socket or AGENT_BUS_SOCKET") {
		t.Fatalf("missing native daemon bind path: got %q, %v", got, err)
	}
}

func TestDarwinDefaultSocketPreparesTheUserDirectory(t *testing.T) {
	native := shortSocketDir(t)
	getenv := func(string) string { return "" }
	uid := os.Getuid()
	dirs := socketDirs("darwin", getenv, uid, func() (string, error) { return native, nil })
	socket, err := defaultSocket("darwin", getenv, uid, dirs)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(socket)
	if err := prepareSocketDir(dir, "darwin", uid, dirs); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); dir != filepath.Join(native, "agent-bus") || err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("prepared socket directory: %q, %v, %v", dir, info, err)
	}
}

func TestMissingDaemonListsSocketCandidatesAndReasons(t *testing.T) {
	base := shortSocketDir(t)
	wrong := filepath.Join(base, "wrong")
	if err := os.Mkdir(wrong, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrong, "bus.sock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing")
	native := filepath.Join(base, "native")
	getenv := func(key string) string {
		if key == "XDG_RUNTIME_DIR" {
			return base
		}
		return ""
	}
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			dirs := socketDirs(goos, getenv, os.Getuid(), func() (string, error) { return native, nil })
			dirs[0].Path, dirs[1].Path = wrong, missing
			_, err := discoverSocket(dirs, "tester", true, os.Getuid())
			want := "no agent-bus daemon found; tried: " + filepath.Join(wrong, "bus.sock") + " (not a socket), " + filepath.Join(missing, "bus.sock") + " (missing)"
			if goos == "darwin" {
				want += ", " + filepath.Join(native, "agent-bus", "bus.sock") + " (missing)"
			}
			want += "; start agent-busd or run setup (docs/07-setup.md)"
			if err == nil || err.Error() != want {
				t.Fatalf("diagnostic = %v, want %q", err, want)
			}
		})
	}
}

func TestDarwinUserTempDirIsAdmittedBeforeUse(t *testing.T) {
	uid := os.Getuid()
	dir := filepath.Join(shortSocketDir(t), "T")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	temp := func() (string, error) { return dir, nil }
	if got, err := darwinUserTempDir(uid, temp, os.Lstat, os.Readlink); err != nil || got != dir {
		t.Fatalf("the caller's own private temp directory = %q, %v", got, err)
	}
	if _, err := darwinUserTempDir(uid+1, temp, os.Lstat, os.Readlink); err == nil {
		t.Error("another login's temp directory was admitted")
	}
	if err := os.Chmod(dir, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := darwinUserTempDir(uid, temp, os.Lstat, os.Readlink); err == nil || !strings.Contains(err.Error(), "group- or other-writable") {
		t.Errorf("a group-writable temp directory was admitted: %v", err)
	}
	link := filepath.Join(filepath.Dir(dir), "link")
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := darwinUserTempDir(uid, func() (string, error) { return link, nil }, os.Lstat, os.Readlink); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("a symlinked temp directory was admitted: %v", err)
	}
	if _, err := darwinUserTempDir(uid, func() (string, error) { return "", errors.New("getconf unavailable") }, os.Lstat, os.Readlink); err == nil {
		t.Error("a missing getconf answer was admitted")
	}
}

// Ask AI's launcher finds the person's own socket as a tokenless client on a
// Mac: the installed directory, then the private temporary one; never the
// shared bus.sock.
func TestAccountSocketFindsTheMacLayoutWithoutAToken(t *testing.T) {
	base := shortSocketDir(t)
	dir := filepath.Join(base, "agent-bus")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	shared, err := listenTestUnix(t, filepath.Join(dir, "bus.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { shared.Close() })
	dirs := socketDirs("darwin", func(string) string { return "" }, os.Getuid(), func() (string, error) { return base, nil })
	if len(dirs) != 2 || dirs[0].Path != darwinRuntimeDir || dirs[1].Path != dir {
		t.Fatalf("Mac socket directories = %+v", dirs)
	}
	dirs[0].Path = filepath.Join(base, "absent-installation")
	if got, err := AccountSocket(dirs, "tester", os.Getuid()); err == nil {
		t.Fatalf("without the account's own socket, discovery chose %q", got)
	}
	own, err := listenTestUnix(t, filepath.Join(dir, "user-tester.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { own.Close() })
	if got, err := AccountSocket(dirs, "tester", os.Getuid()); got != filepath.Join(dir, "user-tester.sock") || err != nil {
		t.Fatalf("account socket = %q, %v", got, err)
	}
}

func TestSearchedSocketsNameAVariableAndNeverItsValue(t *testing.T) {
	const system, temp = "/usr/local/var/run/agent-bus/bus.sock", "/var/folders/x/agent-bus/bus.sock"
	for _, tc := range []struct {
		goos string
		env  map[string]string
		none error // of the temp directory
		want string
	}{
		{"linux", nil, nil, "/run/agent-bus/bus.sock"},
		{"linux", map[string]string{"XDG_RUNTIME_DIR": "/value"}, nil, "$XDG_RUNTIME_DIR/agent-bus/bus.sock, /run/agent-bus/bus.sock"},
		{"darwin", map[string]string{"HOME": "/value"}, nil, system + ", ~/.local/state/agent-bus/bus.sock, " + temp},
		{"darwin", map[string]string{"XDG_RUNTIME_DIR": "/value", "XDG_STATE_HOME": "/value"}, nil,
			"$XDG_RUNTIME_DIR/agent-bus/bus.sock, " + system + ", $XDG_STATE_HOME/agent-bus/bus.sock, " + temp},
		{"darwin", nil, errors.New("no value of it"), system + ", the Darwin user temp directory"},
	} {
		dirs := socketDirs(tc.goos, func(key string) string { return tc.env[key] }, os.Getuid(), func() (string, error) { return "/var/folders/x", tc.none })
		if got := searchedSockets(dirs); got != tc.want {
			t.Errorf("%s with %v: %q, want %q", tc.goos, tc.env, got, tc.want)
		}
	}
}
