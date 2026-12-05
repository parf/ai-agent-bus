package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The kitty release a user install fetches when none is present: its
// disk image, that image's sha256 and the Team ID that signs kitty.app.
// Changing the version changes all three, here, under review.
type kittyPin struct {
	version, url, sha256, teamID string
}

var kittyRelease = kittyPin{
	version: "0.51.1",
	url:     "https://github.com/kovidgoyal/kitty/releases/download/v0.51.1/kitty-0.51.1.dmg",
	sha256:  "7a1c492103d7e5ff825351bdda1833bdf6f95d33da9e1ae22e52f61cc5ec013e",
	teamID:  "NTY7FVCEKP",
}

// kittyImageLimit caps the download; the pinned image is about 80 MB.
const kittyImageLimit = 512 << 20

// terminalOps is everything resolveTerminalTools asks of the host.
type terminalOps struct {
	goos     string
	lookPath func(string) (string, error)
	// run executes a system program by its absolute path and returns its
	// combined output.
	run   func(ctx context.Context, name string, args ...string) ([]byte, error)
	fetch func(ctx context.Context, url, dest string) error
	// applications is the system-wide applications folder.
	applications string
	warnings     io.Writer
}

func defaultTerminalOps() terminalOps {
	return terminalOps{
		goos: runtime.GOOS, lookPath: exec.LookPath, run: runTerminalProgram, fetch: fetchKittyImage,
		applications: "/Applications", warnings: os.Stderr,
	}
}

func runTerminalProgram(ctx context.Context, name string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(name) {
		return nil, fmt.Errorf("run %q: not an absolute program", name)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	return cmd.CombinedOutput()
}

func fetchKittyImage(ctx context.Context, url, dest string) error {
	if !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("fetch %s: only https", url)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch %s: %s", url, resp.Status)
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, kittyImageLimit+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > kittyImageLimit {
		err = fmt.Errorf("fetch %s: larger than %d bytes", url, kittyImageLimit)
	}
	return err
}

// resolveTerminalTools finds the tmux and kitty a user install runs, adding
// what is missing without root: a tmux already on PATH, else the release's
// bundled tools/tmux linked as binDir/tmux; a kitty on PATH or in an
// Applications folder, else the pinned, verified kitty.app copied into
// home/Applications. kitty is optional: when it cannot be installed, kitty
// is "" and a warning names the manual step. It writes only under home.
func resolveTerminalTools(ctx context.Context, home, binDir, releaseDir string, ops terminalOps) (tmux, kitty string, err error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) == "/" {
		return "", "", fmt.Errorf("home %q must be an absolute directory", home)
	}
	if !terminalInside(home, binDir) {
		return "", "", fmt.Errorf("%s is outside %s; a user install writes only in the home folder", binDir, home)
	}
	if tmux, err = resolveTmux(binDir, releaseDir, ops); err != nil {
		return "", "", err
	}
	return tmux, resolveKitty(ctx, home, ops), nil
}

// terminalInside reports whether path is dir or below it.
func terminalInside(dir, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

func resolveTmux(binDir, releaseDir string, ops terminalOps) (string, error) {
	link := filepath.Join(binDir, "tmux")
	if p, err := ops.lookPath("tmux"); err == nil && filepath.Clean(p) != link {
		return p, nil
	}
	if ops.goos != "darwin" {
		return "", errors.New("tmux is not on PATH; install it with the system's package manager")
	}
	bundled := filepath.Join(releaseDir, "tools", "tmux")
	if info, err := os.Stat(bundled); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("the release carries no runnable %s: %v", bundled, err)
	}
	if err := linkBundledTmux(link, bundled, filepath.Dir(releaseDir), ops.warnings); err != nil {
		return "", err
	}
	return link, nil
}

// linkBundledTmux points link at bundled. A link into our releases folder,
// another release's tools/tmux, is replaced. Any other link is the user's:
// it stays, used with a warning when it reaches a runnable program and
// refused otherwise. A file that is not a link is refused.
func linkBundledTmux(link, bundled, releases string, warnings io.Writer) error {
	switch info, err := os.Lstat(link); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case info.Mode()&os.ModeSymlink == 0:
		return fmt.Errorf("%s exists and is not agent-bus's tmux link; move it, or put its tmux on PATH", link)
	default:
		target, err := os.Readlink(link)
		if err != nil {
			return err
		}
		if target == bundled {
			return nil
		}
		if !releaseTmux(releases, target) {
			if !terminalExecutable(link) {
				return fmt.Errorf("%s links to %s, which is not a runnable program; remove or fix %s", link, target, link)
			}
			fmt.Fprintf(warnings, "%s links to %s, not to an agent-bus release; leaving it, so that tmux is used\n", link, target)
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	tmp := link + ".new-" + terminalSuffix()
	if err := os.Symlink(bundled, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// releaseTmux reports whether target is <releases>/<release>/tools/tmux.
func releaseTmux(releases, target string) bool {
	tools := filepath.Dir(target)
	return filepath.IsAbs(target) && filepath.Base(target) == "tmux" && filepath.Base(tools) == "tools" &&
		filepath.Dir(filepath.Dir(tools)) == filepath.Clean(releases)
}

func terminalSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func kittyAppProgram(app string) string { return filepath.Join(app, "Contents", "MacOS", "kitty") }

func resolveKitty(ctx context.Context, home string, ops terminalOps) string {
	if p, err := ops.lookPath("kitty"); err == nil {
		return p
	}
	userApps := filepath.Join(home, "Applications")
	for _, dir := range []string{ops.applications, userApps} {
		if p := kittyAppProgram(filepath.Join(dir, "kitty.app")); terminalExecutable(p) {
			return p
		}
	}
	if ops.goos != "darwin" {
		fmt.Fprintln(ops.warnings, "kitty is not on PATH; Ask AI and team windows use another terminal until it is installed")
		return ""
	}
	app, err := installKitty(ctx, home, userApps, ops)
	if err != nil {
		fmt.Fprintf(ops.warnings, "kitty not installed: %v\n  continuing without it; to install by hand, download %s,\n  check `shasum -a 256` is %s, open it and drag kitty.app to %s\n",
			err, kittyRelease.url, kittyRelease.sha256, userApps)
		return ""
	}
	return kittyAppProgram(app)
}

func terminalExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// installKitty fetches the pinned image into a private folder in the user's
// caches, checks its hash, copies kitty.app out of the read-only mount,
// verifies its signature and Team ID, and only then moves it into place.
func installKitty(ctx context.Context, home, userApps string, ops terminalOps) (string, error) {
	caches := filepath.Join(home, "Library", "Caches")
	if err := os.MkdirAll(caches, 0o700); err != nil {
		return "", err
	}
	work, err := os.MkdirTemp(caches, "agent-bus-kitty-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	image := filepath.Join(work, "kitty.dmg")
	if err := ops.fetch(ctx, kittyRelease.url, image); err != nil {
		return "", fmt.Errorf("download kitty %s: %w", kittyRelease.version, err)
	}
	if got, err := kittyImageSHA256(image); err != nil {
		return "", err
	} else if got != kittyRelease.sha256 {
		return "", fmt.Errorf("kitty image sha256 %s, want %s", got, kittyRelease.sha256)
	}

	mount := filepath.Join(work, "mount")
	if err := os.Mkdir(mount, 0o700); err != nil {
		return "", err
	}
	if out, err := ops.run(ctx, "/usr/bin/hdiutil", "attach", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", mount, image); err != nil {
		return "", fmt.Errorf("hdiutil attach: %w: %s", err, bytes.TrimSpace(out))
	}
	defer func() { _, _ = ops.run(context.WithoutCancel(ctx), "/usr/bin/hdiutil", "detach", mount) }()

	if err := os.MkdirAll(userApps, 0o755); err != nil {
		return "", err
	}
	app := filepath.Join(userApps, "kitty.app")
	staging := filepath.Join(userApps, ".kitty.app.agent-bus-"+terminalSuffix())
	defer os.RemoveAll(staging)
	if out, err := ops.run(ctx, "/usr/bin/ditto", filepath.Join(mount, "kitty.app"), staging); err != nil {
		return "", fmt.Errorf("copy kitty.app: %w: %s", err, bytes.TrimSpace(out))
	}
	if out, err := ops.run(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", staging); err != nil {
		return "", fmt.Errorf("kitty.app signature: %w: %s", err, bytes.TrimSpace(out))
	}
	out, err := ops.run(ctx, "/usr/bin/codesign", "--display", "--verbose=2", staging)
	if err != nil {
		return "", fmt.Errorf("read kitty.app signature: %w: %s", err, bytes.TrimSpace(out))
	}
	if team := signingTeam(out); team != kittyRelease.teamID {
		return "", fmt.Errorf("kitty.app is signed by Team ID %q, want %s", team, kittyRelease.teamID)
	}
	if !terminalExecutable(kittyAppProgram(staging)) {
		return "", errors.New("kitty.app has no runnable Contents/MacOS/kitty")
	}
	// Rename refuses nothing on its own; never replace an app that
	// appeared while this ran.
	if _, err := os.Lstat(app); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("%s appeared during the install; leaving it as it is", app)
	}
	if err := os.Rename(staging, app); err != nil {
		return "", err
	}
	return app, nil
}

// signingTeam is codesign --display's TeamIdentifier.
func signingTeam(out []byte) string {
	for line := range strings.SplitSeq(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "TeamIdentifier="); ok {
			return v
		}
	}
	return ""
}

func kittyImageSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
