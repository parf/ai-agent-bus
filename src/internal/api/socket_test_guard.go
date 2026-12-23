package api

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	hostXDGMemo   = "AB_GO_TEST_HOST_XDG_RUNTIME_DIR"
	hostStateMemo = "AB_GO_TEST_HOST_XDG_STATE_HOME"
)

var (
	hostTestSocketsOnce sync.Once
	hostTestSocketDirs  atomic.Pointer[[]string]
	errHostTestSocket   = errors.New("Go test blocked a host Agent Bus socket")
)

// BlockHostSocketsForTests is called at initialization by Go test binaries
// that exercise the local client. Their CLI subprocesses keep the original
// XDG paths even when a fixture supplies its own XDG_RUNTIME_DIR or
// XDG_STATE_HOME.
func BlockHostSocketsForTests() {
	hostTestSocketsOnce.Do(func() {
		dirs := hostSocketTestDirs(hostValue(hostXDGMemo, "XDG_RUNTIME_DIR"), hostValue(hostStateMemo, "XDG_STATE_HOME"))
		hostTestSocketDirs.Store(&dirs)
	})
}

// hostValue is the variable as the first test process had it.
func hostValue(memo, name string) string {
	value, inherited := os.LookupEnv(memo)
	if !inherited {
		value = os.Getenv(name)
		if err := os.Setenv(memo, value); err != nil {
			panic(err)
		}
	}
	return value
}

func hostSocketTestDirs(xdg, state string) []string {
	paths := []string{linuxRuntimeDir, darwinRuntimeDir, "/var/run/agent-bus",
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "agent-bus")}
	if xdg != "" {
		paths = append(paths, filepath.Join(xdg, "agent-bus"))
	}
	// A macOS user install's directory, asked for on every system so that Linux
	// tests it too. The home is the account's own: $HOME may be a fixture's.
	places := []map[string]string{{"XDG_STATE_HOME": state}}
	if account, err := user.LookupId(strconv.Itoa(os.Getuid())); err == nil {
		places = append(places, map[string]string{"HOME": account.HomeDir})
	}
	for _, env := range places {
		if dir := userStateSocketDir("darwin", func(key string) string { return env[key] }); dir.Path != "" {
			paths = append(paths, dir.Path)
		}
	}
	if runtime.GOOS == "darwin" {
		if base, err := systemDarwinTempDir(); err == nil {
			paths = append(paths, filepath.Join(base, "agent-bus"))
		}
	}
	var dirs []string
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			panic(err)
		}
		dirs = append(dirs, absolute)
		if real, err := filepath.EvalSymlinks(absolute); err == nil && real != absolute {
			dirs = append(dirs, real)
		}
	}
	return dirs
}

func checkHostTestSocket(path string) error {
	dirs := hostTestSocketDirs.Load()
	if dirs == nil {
		return nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if belowHostSocketDir(absolute, *dirs) {
		return fmt.Errorf("%w: %s", errHostTestSocket, path)
	}
	if real, err := filepath.EvalSymlinks(absolute); err == nil && belowHostSocketDir(real, *dirs) {
		return fmt.Errorf("%w: %s", errHostTestSocket, path)
	}
	return nil
}

func belowHostSocketDir(path string, dirs []string) bool {
	for _, dir := range dirs {
		if path == dir || strings.HasPrefix(path, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
