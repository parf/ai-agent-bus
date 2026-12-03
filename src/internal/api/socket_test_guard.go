package api

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const hostXDGMemo = "AB_GO_TEST_HOST_XDG_RUNTIME_DIR"

var (
	hostTestSocketsOnce sync.Once
	hostTestSocketDirs  atomic.Pointer[[]string]
	errHostTestSocket   = errors.New("Go test blocked a host Agent Bus socket")
)

// BlockHostSocketsForTests is called at initialization by Go test binaries
// that exercise the local client. Their CLI subprocesses keep the original
// XDG path even when a fixture supplies its own XDG_RUNTIME_DIR.
func BlockHostSocketsForTests() {
	hostTestSocketsOnce.Do(func() {
		xdg, inherited := os.LookupEnv(hostXDGMemo)
		if !inherited {
			xdg = os.Getenv("XDG_RUNTIME_DIR")
			if err := os.Setenv(hostXDGMemo, xdg); err != nil {
				panic(err)
			}
		}
		dirs := hostSocketTestDirs(xdg)
		hostTestSocketDirs.Store(&dirs)
	})
}

func hostSocketTestDirs(xdg string) []string {
	paths := []string{linuxRuntimeDir, darwinRuntimeDir, "/var/run/agent-bus",
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "agent-bus")}
	if xdg != "" {
		paths = append(paths, filepath.Join(xdg, "agent-bus"))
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
