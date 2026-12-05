package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeTerminalHost is a Mac with no tmux or kitty on PATH. Its programs are
// stubs: nothing real is fetched, mounted, copied or verified.
type fakeTerminalHost struct {
	t                *testing.T
	home, apps       string
	onPath           map[string]string
	image            []byte
	fetchErr         error
	verifyErr        error
	team             string
	calls            []string
	mounted, copied  bool
	binDir, releases string
}

func newFakeTerminalHost(t *testing.T) *fakeTerminalHost {
	t.Helper()
	root := t.TempDir()
	h := &fakeTerminalHost{
		t: t, home: filepath.Join(root, "home"), apps: filepath.Join(root, "Applications"),
		onPath: map[string]string{}, image: []byte("fixture kitty image"), team: "TEAMFIXTURE",
	}
	h.binDir = filepath.Join(h.home, ".local", "bin")
	h.releases = filepath.Join(h.home, ".local", "lib", "agent-bus", "releases", "1.1.0")
	for _, dir := range []string{h.home, h.apps} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutable(t, filepath.Join(h.releases, "tools", "tmux"))
	sum := sha256.Sum256(h.image)
	saved := kittyRelease
	kittyRelease = kittyPin{version: "0.0.1", url: "https://kitty.invalid/kitty.dmg", sha256: hex.EncodeToString(sum[:]), teamID: "TEAMFIXTURE"}
	t.Cleanup(func() { kittyRelease = saved })
	return h
}

func writeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (h *fakeTerminalHost) ops(warnings *bytes.Buffer) terminalOps {
	return terminalOps{
		goos: "darwin", applications: h.apps, warnings: warnings,
		lookPath: func(name string) (string, error) {
			if p, ok := h.onPath[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		fetch: func(_ context.Context, url, dest string) error {
			h.calls = append(h.calls, "fetch "+url)
			if h.fetchErr != nil {
				return h.fetchErr
			}
			return os.WriteFile(dest, h.image, 0o600)
		},
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			call := filepath.Base(name) + " " + args[0]
			if name == "/usr/bin/ditto" {
				call = "ditto"
			}
			h.calls = append(h.calls, call)
			switch {
			case name == "/usr/bin/hdiutil" && args[0] == "attach":
				mount := args[len(args)-2]
				writeExecutable(h.t, kittyAppProgram(filepath.Join(mount, "kitty.app")))
				h.mounted = true
			case name == "/usr/bin/hdiutil" && args[0] == "detach":
				h.mounted = false
			case name == "/usr/bin/ditto":
				if !h.mounted {
					h.t.Fatalf("ditto before the image was mounted")
				}
				writeExecutable(h.t, kittyAppProgram(args[1]))
				h.copied = true
			case name == "/usr/bin/codesign" && args[0] == "--verify":
				return nil, h.verifyErr
			case name == "/usr/bin/codesign" && args[0] == "--display":
				return []byte("Executable=…/kitty\nIdentifier=net.kovidgoyal.kitty\nTeamIdentifier=" + h.team + "\n"), nil
			default:
				h.t.Fatalf("unexpected program %s %q", name, args)
			}
			return nil, nil
		},
	}
}

func (h *fakeTerminalHost) resolve() (string, string, string, error) {
	var warnings bytes.Buffer
	tmux, kitty, err := resolveTerminalTools(context.Background(), h.home, h.binDir, h.releases, h.ops(&warnings))
	return tmux, kitty, warnings.String(), err
}

func (h *fakeTerminalHost) userApp() string {
	return filepath.Join(h.home, "Applications", "kitty.app")
}

// Nothing is left behind in the home folder but the app itself.
func (h *fakeTerminalHost) assertNoScraps() {
	h.t.Helper()
	if h.mounted {
		h.t.Errorf("the kitty image is still mounted")
	}
	scraps, _ := filepath.Glob(filepath.Join(h.home, "Library", "Caches", "agent-bus-kitty-*"))
	staged, _ := filepath.Glob(filepath.Join(h.home, "Applications", ".kitty.app.agent-bus-*"))
	if len(scraps)+len(staged) != 0 {
		h.t.Errorf("left behind: %v %v", scraps, staged)
	}
}

func TestTerminalToolsRefusesBinDirOutsideHome(t *testing.T) {
	h := newFakeTerminalHost(t)
	for _, bin := range []string{"/usr/local/bin", filepath.Join(h.home, "..", "bin"), "relative/bin", filepath.Dir(h.home)} {
		h.binDir = bin
		if _, _, _, err := h.resolve(); err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("binDir %s: %v, want a refusal", bin, err)
		}
	}
	if len(h.calls) != 0 {
		t.Fatalf("a refused call still acted: %v", h.calls)
	}
}

func TestTerminalToolsPrefersTmuxOnPath(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	h.onPath["kitty"] = "/opt/local/bin/kitty"
	tmux, kitty, _, err := h.resolve()
	if err != nil || tmux != "/opt/local/bin/tmux" || kitty != "/opt/local/bin/kitty" {
		t.Fatalf("resolve = %q, %q, %v", tmux, kitty, err)
	}
	if _, err := os.Lstat(filepath.Join(h.binDir, "tmux")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("linked the bundled tmux despite one on PATH: %v", err)
	}
}

func TestTerminalToolsLinksBundledTmux(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["kitty"] = "/opt/local/bin/kitty"
	link := filepath.Join(h.binDir, "tmux")
	bundled := filepath.Join(h.releases, "tools", "tmux")
	for range 2 {
		tmux, _, _, err := h.resolve()
		if err != nil || tmux != link {
			t.Fatalf("resolve = %q, %v, want %s", tmux, err, link)
		}
		if target, err := os.Readlink(link); err != nil || target != bundled {
			t.Fatalf("%s -> %q (%v), want %s", link, target, err, bundled)
		}
		// The next run finds its own link on PATH and keeps it.
		h.onPath["tmux"] = link
	}
	// A later release moves the link.
	h.releases = filepath.Join(filepath.Dir(h.releases), "1.1.1")
	writeExecutable(t, filepath.Join(h.releases, "tools", "tmux"))
	if _, _, _, err := h.resolve(); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); target != filepath.Join(h.releases, "tools", "tmux") {
		t.Fatalf("link not moved to the new release: %s", target)
	}
}

func TestTerminalToolsLeavesTheUsersOwnTmuxAlone(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["kitty"] = "/opt/local/bin/kitty"
	link := filepath.Join(h.binDir, "tmux")
	writeExecutable(t, link)
	if _, _, _, err := h.resolve(); err == nil || !strings.Contains(err.Error(), "not agent-bus's tmux link") {
		t.Fatalf("a regular file at %s: %v, want a refusal", link, err)
	}
	root := filepath.Dir(h.home)
	runnable := []string{filepath.Join(root, "elsewhere", "screen"), filepath.Join(root, "other", "tools", "tmux"), filepath.Join(h.home, "src", "tools", "tmux")}
	for _, foreign := range runnable {
		writeExecutable(t, foreign)
	}
	plain := filepath.Join(root, "other", "notes", "tmux")
	if err := os.MkdirAll(filepath.Dir(plain), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plain, []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	relink := func(target string) {
		t.Helper()
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, foreign := range runnable {
		relink(foreign)
		tmux, _, warnings, err := h.resolve()
		if err != nil || tmux != link || !strings.Contains(warnings, "not to an agent-bus release") {
			t.Fatalf("a runnable foreign link to %s: %q, %v, warnings %q; want it used with a warning", foreign, tmux, err, warnings)
		}
		if target, _ := os.Readlink(link); target != foreign {
			t.Fatalf("the user's link to %s was changed to %s", foreign, target)
		}
	}
	for _, broken := range []string{filepath.Join(root, "gone", "tmux"), plain} {
		relink(broken)
		if _, _, _, err := h.resolve(); err == nil || !strings.Contains(err.Error(), "remove or fix "+link) {
			t.Fatalf("a foreign link to %s: %v, want a refusal naming the repair", broken, err)
		}
		if target, _ := os.Readlink(link); target != broken {
			t.Fatalf("the user's link to %s was changed to %s", broken, target)
		}
	}
}

func TestTerminalToolsOffMacOnlyLooksOnPath(t *testing.T) {
	h := newFakeTerminalHost(t)
	var warnings bytes.Buffer
	ops := h.ops(&warnings)
	ops.goos = "linux"
	if _, _, err := resolveTerminalTools(context.Background(), h.home, h.binDir, h.releases, ops); err == nil {
		t.Fatal("no tmux on PATH off macOS was accepted")
	}
	h.onPath["tmux"] = "/usr/bin/tmux"
	tmux, kitty, err := resolveTerminalTools(context.Background(), h.home, h.binDir, h.releases, ops)
	if err != nil || tmux != "/usr/bin/tmux" || kitty != "" || len(h.calls) != 0 {
		t.Fatalf("resolve = %q, %q, %v; calls %v", tmux, kitty, err, h.calls)
	}
}

func TestKittyUsesExistingApp(t *testing.T) {
	for _, where := range []string{"system", "user"} {
		h := newFakeTerminalHost(t)
		h.onPath["tmux"] = "/opt/local/bin/tmux"
		app := filepath.Join(h.apps, "kitty.app")
		if where == "user" {
			app = h.userApp()
		}
		writeExecutable(t, kittyAppProgram(app))
		_, kitty, _, err := h.resolve()
		if err != nil || kitty != kittyAppProgram(app) || len(h.calls) != 0 {
			t.Fatalf("%s app: kitty %q, %v; calls %v", where, kitty, err, h.calls)
		}
	}
}

func TestKittyInstallsVerifiedApp(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	_, kitty, warnings, err := h.resolve()
	if err != nil || kitty != kittyAppProgram(h.userApp()) || warnings != "" {
		t.Fatalf("kitty %q, %v, warnings %q", kitty, err, warnings)
	}
	want := []string{"fetch https://kitty.invalid/kitty.dmg", "hdiutil attach", "ditto", "codesign --verify", "codesign --display", "hdiutil detach"}
	if !slices.Equal(h.calls, want) {
		t.Fatalf("calls = %q, want %q", h.calls, want)
	}
	h.assertNoScraps()
}

// Every refused install leaves no kitty.app, no mount and no scraps, warns
// with the manual command, and lets setup go on.
func assertKittySkipped(t *testing.T, h *fakeTerminalHost, why string) {
	t.Helper()
	tmux, kitty, warnings, err := h.resolve()
	if err != nil || tmux == "" || kitty != "" {
		t.Fatalf("tmux %q, kitty %q, %v; want setup to continue without kitty", tmux, kitty, err)
	}
	if !strings.Contains(warnings, why) || !strings.Contains(warnings, kittyRelease.url) || !strings.Contains(warnings, kittyRelease.sha256) {
		t.Fatalf("warning %q does not say %q and name the manual download", warnings, why)
	}
	if _, err := os.Lstat(h.userApp()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kitty.app installed after a refusal: %v", err)
	}
	h.assertNoScraps()
}

func TestKittyRefusesWrongHash(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	h.image = []byte("an image someone swapped")
	assertKittySkipped(t, h, "kitty image sha256")
	if len(h.calls) != 1 {
		t.Fatalf("acted on an unverified image: %v", h.calls)
	}
}

func TestKittyRefusesWrongTeamID(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	h.team = "SOMEONEELSE"
	assertKittySkipped(t, h, `Team ID "SOMEONEELSE"`)
}

func TestKittyRefusesABrokenSignature(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	h.verifyErr = errors.New("exit status 1")
	assertKittySkipped(t, h, "kitty.app signature")
}

func TestKittyOfflineContinues(t *testing.T) {
	h := newFakeTerminalHost(t)
	h.onPath["tmux"] = "/opt/local/bin/tmux"
	h.fetchErr = errors.New("dial tcp: no route to host")
	assertKittySkipped(t, h, "no route to host")
}

func TestKittyPinIsComplete(t *testing.T) {
	p := kittyRelease
	if !strings.HasPrefix(p.url, "https://github.com/kovidgoyal/kitty/releases/download/v"+p.version+"/kitty-"+p.version+".dmg") ||
		len(p.sha256) != 64 || p.teamID == "" {
		t.Fatalf("kitty pin %+v is incomplete or inconsistent", p)
	}
}
