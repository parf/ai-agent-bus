package api

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	linuxRuntimeDir  = "/run/agent-bus"
	darwinRuntimeDir = "/usr/local/var/run/agent-bus"
	sharedSocket     = "bus.sock"
)

// SocketDir is a candidate directory. A failed admission check remains in the
// list so discovery can explain why it never tried to connect there.
type SocketDir struct {
	Path          string
	told          string // for a Path taken from the environment: the same by the variable's name
	resolvedPath  string // native Darwin directory without the verified /var alias
	systemAccount string
	admissionErr  error
}

func (dir SocketDir) bindPath() string {
	if dir.resolvedPath != "" {
		return dir.resolvedPath
	}
	return dir.Path
}

// SocketDirs orders discovery candidates for the given platform and caller.
// A Mac's hand-started daemon can bind in a caller-owned temporary directory;
// clients admit it only after checking its ownership and mode.
func SocketDirs(goos string, getenv func(string) string, uid int) []SocketDir {
	return socketDirs(goos, getenv, uid, systemDarwinTempDir)
}

func socketDirs(goos string, getenv func(string) string, uid int, darwinTempDir func() (string, error)) []SocketDir {
	installed := darwinRuntimeDir
	systemAccount := "_agentbusd"
	if goos == "linux" {
		installed = linuxRuntimeDir
		systemAccount = "agent-busd"
	}
	var dirs []SocketDir
	if xdg := getenv("XDG_RUNTIME_DIR"); xdg != "" {
		dirs = append(dirs, SocketDir{Path: filepath.Join(xdg, "agent-bus"), told: "$XDG_RUNTIME_DIR/agent-bus"})
	}
	system := SocketDir{Path: installed, systemAccount: systemAccount}
	// A Mac user install binds in its own state directory. Its own CLI tries
	// that first; any other CLI tries the system install first. Both are tried.
	if user := userStateSocketDir(goos, getenv); user.Path == "" {
		dirs = append(dirs, system)
	} else if runningFromUserInstall(getenv) {
		dirs = append(dirs, user, system)
	} else {
		dirs = append(dirs, system, user)
	}
	if goos == "darwin" {
		base, err := darwinTempDir()
		temp := SocketDir{admissionErr: err}
		if err == nil {
			temp.Path = filepath.Join(base, "agent-bus")
			temp.resolvedPath, temp.admissionErr = resolveDarwinVarAlias(temp.Path, os.Lstat, os.Readlink)
			if temp.admissionErr == nil {
				temp.admissionErr = trustedSocketDir(temp.bindPath(), uid, "")
			}
			if dirs[0].Path == temp.Path && temp.Path != installed {
				dirs[0].admissionErr = temp.admissionErr
			}
		}
		dirs = append(dirs, temp)
	}
	return dirs
}

// userStateSocketDir is a macOS user install's socket directory:
// $XDG_STATE_HOME/agent-bus, else ~/.local/state/agent-bus (docs/platforms/macos.md).
// Discovery admits it only when the caller owns it and nobody else can write it.
func userStateSocketDir(goos string, getenv func(string) string) SocketDir {
	if goos != "darwin" {
		return SocketDir{}
	}
	base, told := getenv("XDG_STATE_HOME"), "$XDG_STATE_HOME/agent-bus"
	if base == "" {
		home := getenv("HOME")
		if home == "" || !filepath.IsAbs(home) {
			return SocketDir{}
		}
		base, told = filepath.Join(home, ".local/state"), "~/.local/state/agent-bus"
	}
	if !filepath.IsAbs(base) {
		return SocketDir{}
	}
	return SocketDir{Path: filepath.Join(base, "agent-bus"), told: told}
}

// SearchedSockets says where a client with a token looks for the local bus. It
// tells no value of the environment, so anybody may see it.
func SearchedSockets(getenv func(string) string) string {
	return searchedSockets(SocketDirs(runtime.GOOS, getenv, os.Getuid()))
}

func searchedSockets(dirs []SocketDir) string {
	var places []string
	for _, dir := range dirs {
		if dir.Path == "" {
			places = append(places, "the Darwin user temp directory")
			continue
		}
		places = append(places, cmp.Or(dir.told, dir.Path)+"/"+sharedSocket)
	}
	return strings.Join(places, ", ")
}

// runningFromUserInstall says whether this program is a user install's own:
// its executable, links resolved, lies under ~/.local/lib/agent-bus.
var runningFromUserInstall = func(getenv func(string) string) bool {
	exe, err := os.Executable()
	return err == nil && isUserInstallProgram(getenv("HOME"), exe)
}

func isUserInstallProgram(home, exe string) bool {
	if home == "" || exe == "" {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	roots := []string{home}
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		roots = append(roots, resolved)
	}
	for _, root := range roots {
		if strings.HasPrefix(exe, filepath.Join(root, ".local/lib/agent-bus")+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func legacyTempDir(getenv func(string) string) string {
	if dir := getenv("TMPDIR"); dir != "" {
		return dir
	}
	return "/tmp"
}

// Calling getconf keeps the Darwin user directory available to CGO-disabled
// binaries. TMPDIR can be absent under ssh or point elsewhere in a shell.
var systemDarwinTempDir = sync.OnceValues(func() (string, error) {
	return readDarwinTempDir(func(name string, args ...string) ([]byte, error) {
		return exec.Command(name, args...).Output()
	})
})

// DarwinUserTempDir returns the caller's private temp directory on macOS,
// the same in Terminal, over SSH and under launchd. It is admitted as socket
// discovery admits it: real, owned by the caller, with no group or other
// write permission on it and no unsafe ancestor.
func DarwinUserTempDir(uid int) (string, error) {
	return darwinUserTempDir(uid, systemDarwinTempDir, os.Lstat, os.Readlink)
}

func darwinUserTempDir(uid int, tempDir func() (string, error), lstat func(string) (os.FileInfo, error), readlink func(string) (string, error)) (string, error) {
	base, err := tempDir()
	if err != nil {
		return "", err
	}
	resolved, err := resolveDarwinVarAlias(base, lstat, readlink)
	if err != nil {
		return "", err
	}
	return resolved, checkSocketDir(resolved, uid, "", lstat)
}

func readDarwinTempDir(run func(name string, args ...string) ([]byte, error)) (string, error) {
	result, err := run("/usr/bin/getconf", "DARWIN_USER_TEMP_DIR")
	if err != nil {
		return "", fmt.Errorf("getconf DARWIN_USER_TEMP_DIR: %w", err)
	}
	path := filepath.Clean(strings.TrimSpace(string(result)))
	if !filepath.IsAbs(path) || path == "/" || path == "/tmp" || strings.HasPrefix(path, "/tmp/") || path == "/private/tmp" || strings.HasPrefix(path, "/private/tmp/") {
		return "", errors.New("getconf DARWIN_USER_TEMP_DIR returned no usable per-user directory")
	}
	return path, nil
}

// The native Darwin path can be spelled through the system /var alias. Only
// the trusted getconf candidate uses this mapping. Walk /private/var itself.
func resolveDarwinVarAlias(path string, lstat func(string) (os.FileInfo, error), readlink func(string) (string, error)) (string, error) {
	if !strings.HasPrefix(path, "/var/") {
		return path, nil
	}
	info, err := lstat("/var")
	if err != nil {
		return "", err
	}
	owner, ok := socketOwnerUID(info)
	if !ok || owner != 0 || info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("/var: expected a root-owned symlink to /private/var; owner %s", socketOwnerName(owner, ok))
	}
	target, err := readlink("/var")
	if err != nil {
		return "", err
	}
	if target != "/private/var" && target != "private/var" {
		return "", fmt.Errorf("/var: symlink points to %q; expected /private/var", target)
	}
	return "/private" + path, nil
}

func trustedSocketDir(path string, uid int, systemAccount string) error {
	return checkSocketDir(path, uid, systemAccount, os.Lstat)
}

func checkSocketDir(path string, uid int, systemAccount string, lstat func(string) (os.FileInfo, error)) error {
	leaf, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	childUID := -1
	for component := leaf; ; component = filepath.Dir(component) {
		info, err := lstat(component)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s: not a real directory (symlink)", component)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: not a real directory", component)
		}
		owner, known := socketOwnerUID(info)
		if !known || !admittedSocketOwner(owner, uid, systemAccount) && (component == leaf || owner != 0) {
			return fmt.Errorf("%s: directory is not owned by an admitted account (owner %s)", component, socketOwnerName(owner, known))
		}
		stickyParent := component != leaf && info.Mode()&os.ModeSticky != 0 && (childUID == uid || childUID == 0)
		if info.Mode().Perm()&0o022 != 0 && !stickyParent {
			return fmt.Errorf("%s: directory is group- or other-writable", component)
		}
		if component == filepath.Dir(component) {
			return nil
		}
		childUID = owner
	}
}

func socketOwnerUID(info os.FileInfo) (int, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, false
	}
	return int(stat.Uid), true
}

func socketOwnerName(uid int, known bool) string {
	if !known {
		return "unknown"
	}
	if owner, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		return fmt.Sprintf("%s (uid %d)", owner.Username, uid)
	}
	return fmt.Sprintf("uid %d", uid)
}

func admittedSocketOwner(owner, uid int, systemAccount string) bool {
	if owner == uid {
		return true
	}
	if systemAccount == "" {
		return false
	}
	if owner == 0 {
		return true
	}
	account, err := user.Lookup(systemAccount)
	return err == nil && account.Uid == strconv.Itoa(owner)
}

// SystemSocket is the installed daemon's shared listener.
func SystemSocket() string { return filepath.Join(SystemRuntimeDir, sharedSocket) }

// DefaultSocket is the daemon's bind default. Setup supplies its own socket.
func DefaultSocket() string {
	path, _ := DefaultSocketPath()
	return path
}

// DefaultSocketPath can fail on macOS when the system's per-user directory
// cannot be found. An explicit daemon bind path is still available.
func DefaultSocketPath() (string, error) {
	return defaultSocket(runtime.GOOS, os.Getenv, os.Getuid(), SocketDirs(runtime.GOOS, os.Getenv, os.Getuid()))
}

func defaultSocket(goos string, getenv func(string) string, uid int, dirs []SocketDir) (string, error) {
	if goos == "darwin" {
		temp := dirs[len(dirs)-1]
		if temp.resolvedPath == "" {
			return "", fmt.Errorf("Darwin user temp directory unavailable: %w; set --socket or AGENT_BUS_SOCKET", temp.admissionErr)
		}
		return filepath.Join(temp.bindPath(), sharedSocket), nil
	}
	if len(dirs) > 1 {
		return filepath.Join(dirs[0].Path, sharedSocket), nil
	}
	return filepath.Join(legacyTempDir(getenv), fmt.Sprintf("agent-bus-%d.sock", uid)), nil
}

// PrepareSocketDir prepares the daemon's socket directory. Check a Mac's
// temporary directory before making it private to the daemon account.
func PrepareSocketDir(dir string) error {
	return prepareSocketDir(dir, runtime.GOOS, os.Getuid(), SocketDirs(runtime.GOOS, os.Getenv, os.Getuid()))
}

func prepareSocketDir(dir, goos string, uid int, dirs []SocketDir) error {
	if goos == "darwin" {
		if temp := dirs[len(dirs)-1]; dir != darwinRuntimeDir && (dir == temp.Path || dir == temp.resolvedPath) {
			if temp.resolvedPath == "" {
				return temp.admissionErr
			}
			dir = temp.resolvedPath
			if errors.Is(temp.admissionErr, os.ErrNotExist) {
				if err := trustedSocketDir(filepath.Dir(dir), uid, ""); err != nil {
					return err
				}
				if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
					return err
				}
			}
			if err := trustedSocketDir(dir, uid, ""); err != nil {
				return err
			}
			return os.Chmod(dir, 0o700)
		}
	}
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return err
	}
	return os.Chmod(dir, 0o711)
}

// DiscoverClientSocket returns the first reachable local socket, or a
// diagnostic for the paths it checked. Auto-discovery presents a token only
// on a trusted shared socket. Explicit addresses bypass discovery, including
// account sockets that accept tokens for agents their principal owns.
func DiscoverClientSocket(hasToken bool) (string, error) {
	return DiscoverClientSocketIn(os.Getenv, hasToken)
}

// DiscoverClientSocketIn is the same for a caller whose environment is getenv.
func DiscoverClientSocketIn(getenv func(string) string, hasToken bool) (string, error) {
	account := ""
	if current, err := user.Current(); err == nil {
		account = current.Username
	}
	uid := os.Getuid()
	return discoverSocket(SocketDirs(runtime.GOOS, getenv, uid), account, hasToken, uid)
}

// AccountSocket is the account's own socket among dirs, found as a client
// without a token finds it: the first admitted, listening user-<account>.sock.
func AccountSocket(dirs []SocketDir, account string, uid int) (string, error) {
	if account == "" {
		return "", errors.New("no account name")
	}
	return discoverSocket(dirs, account, false, uid)
}

// ClientSocket retains the path-only form for callers inspecting a path.
// Callers sending credentials must use discovery's error-returning form.
func ClientSocket() string { return ClientSocketFor(os.Getenv("AGENT_BUS_TOKEN") != "") }

func ClientSocketFor(hasToken bool) string {
	path, _ := DiscoverClientSocket(hasToken)
	return path
}

func clientSocket(dirs []string, account string, hasToken bool) string {
	candidates := make([]SocketDir, 0, len(dirs))
	for _, dir := range dirs {
		candidates = append(candidates, SocketDir{Path: dir})
	}
	path, _ := discoverSocket(candidates, account, hasToken, os.Getuid())
	return path
}

// ErrNoSocket is discovery's error when no socket is there at all: not one that
// nobody serves, and not one in a directory that is not to be trusted.
var ErrNoSocket = errors.New("no agent-bus daemon found")

// socketThere says whether path may be a socket: also when that cannot be seen.
func socketThere(path string) bool {
	if checkHostTestSocket(path) != nil { // to a test there is none
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	return info.Mode()&os.ModeSocket != 0
}

func discoverSocket(dirs []SocketDir, account string, hasToken bool, uid int) (string, error) {
	var fallback string
	var tried []string
	there := false
	for _, dir := range dirs {
		if dir.Path == "" {
			tried = append(tried, fmt.Sprintf("Darwin user temp directory (unavailable: %v)", dir.admissionErr))
			continue
		}
		path := filepath.Join(dir.bindPath(), sharedSocket)
		if !hasToken && account != "" {
			path = UserSocket(dir.bindPath(), account)
		}
		there = there || socketThere(path)
		err := dir.admissionErr
		if err == nil {
			err = trustedSocketDir(dir.bindPath(), uid, dir.systemAccount)
			if err == nil || errors.Is(err, os.ErrNotExist) {
				fallback = path
			}
			if err == nil {
				err = probeSocket(path, uid, dir.systemAccount, hasToken)
				if err == nil {
					return path, nil
				}
			}
		}
		reason := err.Error()
		switch {
		case errors.Is(err, os.ErrNotExist):
			reason = "missing"
		case errors.Is(err, os.ErrPermission):
			reason = "permission denied"
		case errors.Is(err, syscall.ECONNREFUSED):
			reason = "connection refused"
		}
		tried = append(tried, fmt.Sprintf("%s (%s)", filepath.Join(dir.Path, filepath.Base(path)), reason))
	}
	found := ErrNoSocket
	if there {
		found = errors.New(ErrNoSocket.Error())
	}
	return fallback, fmt.Errorf("%w; tried: %s; start agent-busd or run setup (docs/07-setup.md)", found, strings.Join(tried, ", "))
}

const socketProbeTimeout = 200 * time.Millisecond

func probeSocket(path string, uid int, systemAccount string, hasToken bool) error {
	if err := checkHostTestSocket(path); err != nil {
		return err
	}
	stat := os.Stat
	if hasToken {
		stat = os.Lstat // Never follow a shared socket name to another listener.
	}
	info, err := stat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("not a socket")
	}
	if hasToken {
		owner, known := socketOwnerUID(info)
		if !known || !admittedSocketOwner(owner, uid, systemAccount) {
			return fmt.Errorf("%s: socket owner is not trusted (owner %s)", path, socketOwnerName(owner, known))
		}
	}
	conn, err := net.DialTimeout("unix", path, socketProbeTimeout)
	if err != nil {
		return err
	}
	conn.Close() // The probe never sends any bytes, including credentials.
	return nil
}

// ExplicitSocketMissing says, for an explicit socket path that does not
// exist, where the address came from and how to search instead. An explicit
// address is still never replaced by discovery; the caller fixes or unsets it.
func ExplicitSocketMissing(addr string) error {
	if addr == "" || IsTCP(addr) {
		return nil
	}
	if _, err := os.Lstat(addr); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	source := fmt.Sprintf("--addr %s", addr)
	if os.Getenv("AGENT_BUS_ADDR") == addr {
		source = fmt.Sprintf("AGENT_BUS_ADDR=%s (from the environment)", addr)
	}
	account := ""
	if current, err := user.Current(); err == nil {
		account = current.Username
	}
	return fmt.Errorf("%s not found; unset it to search: %s", source, strings.Join(searchList(SocketDirs(runtime.GOOS, os.Getenv, os.Getuid()), account, os.Getenv("AGENT_BUS_TOKEN") != ""), ", "))
}

// searchList is every socket discovery would try, in order.
func searchList(dirs []SocketDir, account string, hasToken bool) []string {
	var paths []string
	for _, dir := range dirs {
		if dir.Path == "" {
			continue
		}
		if !hasToken && account != "" {
			paths = append(paths, UserSocket(dir.Path, account))
		} else {
			paths = append(paths, filepath.Join(dir.Path, sharedSocket))
		}
	}
	return paths
}

// UserSocket is one account's own socket in the daemon's socket directory.
// See docs/02-access.md#local-socket.
func UserSocket(dir, account string) string {
	return filepath.Join(dir, "user-"+account+".sock")
}

// IsUserSocket says whether the socket can supply the caller's credential.
func IsUserSocket(path string) bool {
	base := filepath.Base(path)
	return strings.HasPrefix(base, "user-") && strings.HasSuffix(base, ".sock")
}
