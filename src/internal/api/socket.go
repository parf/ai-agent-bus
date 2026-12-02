package api

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
)

const (
	linuxRuntimeDir  = "/run/agent-bus"
	darwinRuntimeDir = "/usr/local/var/run/agent-bus"
	sharedSocket     = "bus.sock"
)

// SocketDir is a candidate directory. A failed admission check remains in the
// list so discovery can explain why it never tried to connect there.
type SocketDir struct {
	Path         string
	admissionErr error
}

// SocketDirs orders discovery candidates for the given platform and caller.
// A Mac's hand-started daemon can bind in a caller-owned temporary directory;
// clients admit it only after checking its ownership and mode.
func SocketDirs(goos string, getenv func(string) string, uid int) []SocketDir {
	return socketDirs(goos, getenv, uid, systemDarwinTempDir)
}

func socketDirs(goos string, getenv func(string) string, uid int, darwinTempDir func() (string, error)) []SocketDir {
	installed := darwinRuntimeDir
	if goos == "linux" {
		installed = linuxRuntimeDir
	}
	var dirs []SocketDir
	if xdg := getenv("XDG_RUNTIME_DIR"); xdg != "" {
		dirs = append(dirs, SocketDir{Path: filepath.Join(xdg, "agent-bus")})
	}
	dirs = append(dirs, SocketDir{Path: installed})
	if goos == "darwin" {
		base, err := darwinTempDir()
		temp := SocketDir{admissionErr: err}
		if err == nil {
			temp.Path = filepath.Join(base, "agent-bus")
			temp.admissionErr = trustedTempSocketDir(temp.Path, uid)
			if dirs[0].Path == temp.Path && temp.Path != installed {
				dirs[0].admissionErr = temp.admissionErr
			}
		}
		dirs = append(dirs, temp)
	}
	return dirs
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

func trustedTempSocketDir(path string, uid int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("not a real directory")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != uid {
		return errors.New("directory is not owned by the caller")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return errors.New("directory is group- or other-writable")
	}
	return nil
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
		if temp.Path == "" {
			return "", fmt.Errorf("Darwin user temp directory unavailable: %w; set --socket or AGENT_BUS_SOCKET", temp.admissionErr)
		}
		return filepath.Join(temp.Path, sharedSocket), nil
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
		if temp := dirs[len(dirs)-1]; temp.Path != "" && dir == temp.Path && dir != darwinRuntimeDir {
			if errors.Is(temp.admissionErr, os.ErrNotExist) {
				if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
					return err
				}
			}
			if err := trustedTempSocketDir(dir, uid); err != nil {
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

// DiscoverClientSocket returns the first matching local socket, or returns a
// diagnostic for the paths it checked. Address overrides skip this search.
func DiscoverClientSocket(hasToken bool) (string, error) {
	account := ""
	if current, err := user.Current(); err == nil {
		account = current.Username
	}
	return discoverSocket(SocketDirs(runtime.GOOS, os.Getenv, os.Getuid()), account, hasToken)
}

// ClientSocket retains the path-only form used by callers that report their
// own dial errors. Discovery never falls back to an untrusted temp directory.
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
	path, _ := discoverSocket(candidates, account, hasToken)
	return path
}

func discoverSocket(dirs []SocketDir, account string, hasToken bool) (string, error) {
	var fallback string
	var tried []string
	for _, dir := range dirs {
		if dir.Path == "" {
			tried = append(tried, fmt.Sprintf("Darwin user temp directory (unavailable: %v)", dir.admissionErr))
			continue
		}
		path := filepath.Join(dir.Path, sharedSocket)
		if !hasToken && account != "" {
			path = UserSocket(dir.Path, account)
		}
		reason := "not a socket"
		err := dir.admissionErr
		if err == nil {
			fallback = path
			var info os.FileInfo
			info, err = os.Stat(path)
			if err == nil && info.Mode()&os.ModeSocket != 0 {
				return path, nil
			}
		}
		switch {
		case errors.Is(err, os.ErrNotExist):
			reason = "missing"
		case errors.Is(err, os.ErrPermission):
			reason = "permission denied"
		case err != nil:
			reason = err.Error()
		}
		tried = append(tried, fmt.Sprintf("%s (%s)", path, reason))
	}
	return fallback, fmt.Errorf("no agent-bus daemon found; tried: %s; start agent-busd or run setup (docs/07-setup.md)", strings.Join(tried, ", "))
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
