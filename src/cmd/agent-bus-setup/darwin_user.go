package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// User mode on macOS (Plans/R1.1/user-install): the whole install inside the
// login's home folder, run as that login, with no sudo at any step. It reuses
// the darwin release install through its layout; the root install's role
// account, root-owned chains and ACL checks are simply not called.

// darwinSocketPathMax is the room macOS gives a unix socket path:
// sizeof(sun_path) is 104 bytes, the last one the terminating NUL.
const darwinSocketPathMax = 103

// darwinUserLabel is the daemon's launchd label in the login's gui domain.
const darwinUserLabel = "org.agent-bus.daemon"

// darwinUserLayout is user mode's layout for the login with this home and uid.
func darwinUserLayout(home string, uid int, login string) (darwinLayout, error) {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return darwinLayout{}, fmt.Errorf("user install needs an absolute home folder, not %q", home)
	}
	if login == "" {
		return darwinLayout{}, errors.New("user install needs the login's name")
	}
	l := darwinLayout{
		account:     login,
		login:       login,
		home:        filepath.Join(home, "Library", "Application Support", "agent-bus"),
		run:         filepath.Join(home, ".local", "state", "agent-bus"),
		plist:       filepath.Join(home, "Library", "LaunchAgents", darwinUserLabel+".plist"),
		label:       darwinUserLabel,
		root:        filepath.Join(home, ".local", "lib", "agent-bus"),
		bin:         filepath.Join(home, ".local", "bin"),
		domain:      "gui/" + strconv.Itoa(uid),
		lock:        filepath.Join(home, ".local", "lib", "agent-bus", ".upgrade.lock"),
		parentCheck: func(path string) error { return insideHome(home, path) },
		self:        true,
	}
	return l, nil
}

// checkSocketPaths refuses a socket directory whose sockets would not fit in
// a macOS socket address: the shared socket and the login's own.
func (l darwinLayout) checkSocketPaths() error {
	for _, name := range []string{"bus.sock", "user-" + l.login + ".sock"} {
		path := filepath.Join(l.run, name)
		if len(path) > darwinSocketPathMax {
			return fmt.Errorf("the socket path %s is %d bytes; macOS allows %d. Use a home folder with a shorter path",
				path, len(path), darwinSocketPathMax)
		}
	}
	return nil
}

// insideHome admits a path only inside home: the cleaned path lexically, and
// its nearest existing ancestor once links are resolved.
func insideHome(home, path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("user install refuses %q: not an absolute path", path)
	}
	clean := filepath.Clean(path)
	if clean != path {
		return fmt.Errorf("user install refuses %q: not a clean path (%s)", path, clean)
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return fmt.Errorf("user install cannot resolve the home folder %s: %w", home, err)
	}
	if !under(home, clean) && !under(realHome, clean) {
		return fmt.Errorf("user install refuses %s: outside the home folder %s", path, home)
	}
	existing := clean
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return err
	}
	if resolved != realHome && !under(realHome, resolved) {
		return fmt.Errorf("user install refuses %s: %s resolves to %s, outside the home folder %s", path, existing, resolved, home)
	}
	return nil
}

func under(dir, path string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// darwinUserOps are user mode's effects that tests replace.
type darwinUserOps struct {
	home, login string
	uid, euid   int
	bundleDir   string // the unpacked release setup runs from
	addr, key   string
	service     darwinUserServiceOps
	// terminalTools is UI.3's hook (team 2): tmux and kitty for the login.
	// Nil skips it.
	terminalTools func(ctx context.Context, home, binDir, releaseDir string) (tmux, kitty string, err error)
}

// darwinUserSetup is `setup --user-install` on macOS.
func darwinUserSetup(l darwinLayout, ops darwinUserOps, me protocol.Name, dry bool) error {
	if ops.euid == 0 {
		return errors.New("--user-install installs for the login that runs it; run it without sudo")
	}
	addr, err := darwinUserAddress(ops.addr)
	if err != nil {
		return err
	}
	if addr == darwinSelfWebAddress {
		return fmt.Errorf("port 6781 is reserved for the user Web Face; choose a daemon port with --addr 127.0.0.1:<port>")
	}
	key, err := readDarwinUserKey(ops.home, ops.key, uint32(ops.uid))
	if err != nil {
		return err
	}
	steps := []string{
		"install the complete release under " + l.releasePaths().root + ", its commands in " + l.releasePaths().bin,
		"make " + l.home + " yours, 0700: the database and its logs",
		"make " + l.run + " yours, 0700: the bus sockets",
		fmt.Sprintf("initialize the database %s, owned by %s", filepath.Join(l.home, "agent-bus.db"), me),
		"write " + l.plist + " and start the daemon at " + addr + " when the desktop domain is available",
		"write the user runner and Web Face LaunchAgents (Web Face at http://" + darwinSelfWebAddress + ")",
		"put " + l.releasePaths().bin + " on PATH for every zsh in ~/.zshenv, unless a line there already does",
	}
	if dry {
		for _, s := range steps {
			fmt.Println("would " + s)
		}
		return nil
	}
	bundle, err := checkBundle(ops.bundleDir)
	if err != nil {
		return err
	}
	lock, err := l.lockUserDaemon(true)
	if err != nil {
		return err
	}
	defer lock.Close()
	alreadyServing, err := l.checkUserInstallPort(ops.service, addr, me)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(l.selfJobPath(darwinSelfWebLabel)); errors.Is(err, os.ErrNotExist) {
		if err := l.checkSelfWebPort(ops.service); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	current, err := l.releasePaths().installBundleChecked(bundle, nil)
	if err != nil {
		return fmt.Errorf("install package: %w", err)
	}
	for _, dir := range []string{l.home, filepath.Join(l.home, "logs"), l.run} {
		if err := l.privateDir(dir); err != nil {
			return err
		}
	}
	db := filepath.Join(l.home, "agent-bus.db")
	if err := l.checkUserDaemonPaths(); err != nil {
		return err
	}
	if info, err := os.Lstat(db); errors.Is(err, os.ErrNotExist) {
		if err := darwinCommand(nil, filepath.Join(current, "agent-busd"), "--owner", me.String(), "--db", db, "--init"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular database file", db)
	}
	if ops.terminalTools != nil {
		tmux, kitty, err := ops.terminalTools(context.Background(), ops.home, l.releasePaths().bin, current)
		if err != nil {
			return fmt.Errorf("terminal tools: %w", err)
		}
		fmt.Printf("tmux: %s\n", tmux)
		if kitty != "" {
			fmt.Printf("kitty: %s\n", kitty)
		}
	}
	if err := l.installUserDaemon(ops.service, current, addr, me, key, alreadyServing, ops.uid); err != nil {
		return err
	}
	if err := l.syncSelfJobs(ops.service, true); err != nil {
		return err
	}
	// Ask AI works out of the box: its folder, guides and Claude's first-run
	// answers, written as this login. A failure waits for the first Start.
	if err := askai.PrepareWorkDir(ops.home, current); err != nil {
		fmt.Fprintf(os.Stderr, "warning: Ask AI is set up at its first Start instead: %v\n", err)
	}
	if err := ensureZshenvPath(ops.home, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "warning: ~/.local/bin is not on PATH for ssh commands: %v\n", err)
	}
	fmt.Printf("agent-bus is installed in %s for %s; its data is in %s\n", l.releasePaths().root, ops.login, l.home)
	return nil
}

// privateDir makes dir, inside the layout, the login's own at 0700.
func (l darwinLayout) privateDir(dir string) error {
	if err := l.checkParents(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return os.Chmod(dir, 0o700)
}

// userInstallGOOS and userInstallCommand are setup's user-mode dispatch;
// a test pins the dispatch with a recorder.
var userInstallGOOS = runtime.GOOS
var userInstallCommand = func(goos string, fs *flag.FlagSet, owner string, dry bool) error {
	if goos != "darwin" {
		return errors.New("--user-install is for macOS for now; on this system run setup as root")
	}
	return darwinUserCommand(fs, owner, dry)
}

type darwinUserAction struct {
	verb, addr, key string
	purge           bool
}

func parseDarwinUserAction(fs *flag.FlagSet) (darwinUserAction, error) {
	action := darwinUserAction{verb: "install"}
	if fs.NArg() != 0 {
		if fs.NArg() != 1 || (fs.Arg(0) != "start" && fs.Arg(0) != "uninstall") {
			return action, fmt.Errorf("--user-install takes only the start or uninstall verb, not %v", fs.Args())
		}
		action.verb = fs.Arg(0)
	}
	for _, verb := range []string{"upgrade", "recover"} {
		if f := fs.Lookup(verb); f != nil && f.Value.String() == "true" {
			if action.verb != "install" {
				return action, fmt.Errorf("--user-install --%s cannot be combined with %s", verb, action.verb)
			}
			action.verb = verb
		}
	}
	var contrary []string
	fs.Visit(func(f *flag.Flag) {
		switch {
		case f.Name == "user-install", f.Name == action.verb:
		case action.verb == "uninstall" && f.Name == "purge":
			action.purge = f.Value.String() == "true"
		case action.verb == "install" && f.Name == "addr":
			action.addr = f.Value.String()
		case action.verb == "install" && f.Name == "key":
			action.key = f.Value.String()
		case action.verb == "install" && (f.Name == "owner" || f.Name == "dry-run"):
		default:
			contrary = append(contrary, "--"+f.Name)
		}
	})
	if len(contrary) != 0 {
		return action, fmt.Errorf("--user-install %s does not take %s", action.verb, strings.Join(contrary, ", "))
	}
	return action, nil
}

// darwinUserCommand runs user mode for the login running setup.
func darwinUserCommand(fs *flag.FlagSet, owner string, dry bool) error {
	action, err := parseDarwinUserAction(fs)
	if err != nil {
		return err
	}
	if os.Geteuid() == 0 {
		return errors.New("--user-install is for the login that invokes it; run it without sudo")
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return err
	}
	l, err := darwinUserLayout(filepath.Clean(u.HomeDir), uid, u.Username)
	if err != nil {
		return err
	}
	if err := l.checkSocketPaths(); err != nil {
		return err
	}
	service := hostDarwinUserService()
	switch action.verb {
	case "start":
		return l.startUserDaemon(service, uid, l.syncSelfJobs)
	case "upgrade", "recover":
		return darwinUserUpgradeCommand(l, service, hostDarwinUserProcess(), uid, action.verb == "recover")
	case "uninstall":
		return l.uninstallUserDaemon(service, hostDarwinUserProcess(), action.purge)
	}
	me, err := protocol.ParseName(owner)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return darwinUserSetup(l, darwinUserOps{
		home: filepath.Clean(u.HomeDir), login: u.Username, uid: uid, euid: os.Geteuid(),
		bundleDir: filepath.Dir(self), addr: action.addr, key: action.key, service: service, terminalTools: darwinUserTerminalTools,
	}, me, dry)
}

// darwinUserTerminalTools is UI.3's tmux and kitty for the login: a tmux
// on PATH, else the release's tools/tmux linked through current into the
// command folder, so the link survives an upgrade and uninstall removes it;
// kitty when it can be had, else a warning on stderr that names the manual
// step. Only a missing tmux or a write fault fails the install.
var darwinUserTerminalTools = func(ctx context.Context, home, binDir, releaseDir string) (string, string, error) {
	return resolveTerminalTools(ctx, home, binDir, releaseDir, darwinUserTerminalOps())
}

// darwinUserTerminalOps is the host the terminal tools use; tests replace it.
var darwinUserTerminalOps = defaultTerminalOps
