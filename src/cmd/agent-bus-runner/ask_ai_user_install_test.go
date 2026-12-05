package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
)

type userInstallSocketInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (f userInstallSocketInfo) Mode() os.FileMode { return f.mode }
func (f userInstallSocketInfo) Sys() any          { return &syscall.Stat_t{Uid: uint32(os.Geteuid())} }

func TestAskAIUserInstallDiscoversOnlyItsOwnAccountSocket(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "agent-bus")
	want := api.UserSocket(private, "alice")
	mode := os.ModeSocket
	var statErr error
	lstat := func(path string) (os.FileInfo, error) {
		if path != want {
			t.Fatalf("looked up another socket: %s", path)
		}
		return userInstallSocketInfo{mode: mode}, statErr
	}
	env := map[string]string{
		"AGENT_BUS_USER_INSTALL": "1", "XDG_RUNTIME_DIR": dir, "AGENT_BUS_ADDR": filepath.Join(private, "bus.sock"),
	}
	getenv := func(key string) string { return env[key] }
	probes := 0
	discover := func(dirs []api.SocketDir, login string, uid int) (string, error) {
		probes++
		if !reflect.DeepEqual(dirs, []api.SocketDir{{Path: private}}) || login != "alice" || uid != os.Geteuid() {
			t.Fatalf("the user runner searched outside its socket directory: %v, %s, %d", dirs, login, uid)
		}
		return want, nil
	}
	got, err := askAIAccountSocket("darwin", getenv, "alice", os.Geteuid(), lstat, discover)
	if err != nil || got != want || probes != 1 {
		t.Fatalf("private account socket = %q, %v; discovery calls = %d", got, err, probes)
	}
	statErr = os.ErrNotExist
	got, err = askAIAccountSocket("darwin", getenv, "alice", os.Geteuid(), lstat, discover)
	if got != "" || !errors.Is(err, os.ErrNotExist) || probes != 1 {
		t.Fatalf("missing private socket = %q, %v; discovery calls = %d", got, err, probes)
	}
	statErr, mode = nil, os.ModeSymlink
	got, err = askAIAccountSocket("darwin", getenv, "alice", os.Geteuid(), lstat, discover)
	if got != "" || err == nil || probes != 1 {
		t.Fatalf("symlinked private socket = %q, %v; discovery calls = %d", got, err, probes)
	}
	env["AGENT_BUS_ADDR"] = "/usr/local/var/run/agent-bus/bus.sock"
	got, err = askAIAccountSocket("darwin", getenv, "alice", os.Geteuid(), lstat, discover)
	if got != "" || err == nil || probes != 1 {
		t.Fatalf("foreign runner address = %q, %v; discovery calls = %d", got, err, probes)
	}
}
