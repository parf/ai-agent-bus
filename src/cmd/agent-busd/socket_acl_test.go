package main

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/store/sqlite"
)

func TestDarwinSocketACLIncludesAccountsAddedToTheStoreAfterSetup(t *testing.T) {
	uid := strconv.Itoa(os.Getuid())
	var names []string
	for _, name := range []string{"nobody", "daemon", "root"} {
		if account, err := user.Lookup(name); err == nil && account.Uid != uid {
			names = append(names, account.Username)
		}
	}
	if len(names) < 2 {
		t.Skip("test requires two local accounts other than the daemon")
	}
	first, second := names[0], names[1]
	db := filepath.Join(t.TempDir(), "bus.db")
	daemon := config{db: db, owner: "owner@h"}
	owner, err := requiredOwner(daemon.owner)
	if err != nil {
		t.Fatal(err)
	}
	dir := shortSocketDir(t)
	var commands [][]string
	acl := darwinSocketACL{command: func(name string, args ...string) ([]byte, error) {
		commands = append(commands, append([]string{name}, args...))
		return nil, nil
	}}
	verifyStart := func(want map[string]string) {
		t.Helper()
		commands = nil
		accounts, err := supervisorAccounts(daemon)
		if err != nil {
			t.Fatal(err)
		}
		accounts.add(ownerAccount(), owner)
		listeners, err := listenAccountSockets(dir, ownerAccount(), accounts.list(), acl)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			for _, socket := range listeners {
				socket.listener.Close()
			}
		}()
		if len(commands) != len(want) || len(listeners) != len(want)+1 {
			t.Fatalf("listeners = %d, ACL calls = %v; want %d mapped accounts", len(listeners), commands, len(want))
		}
		for account, principal := range want {
			path := api.UserSocket(dir, account)
			info, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0o600 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
				t.Errorf("socket %s should be daemon-owned at mode 0600: %v", path, info)
			}
			if !slices.ContainsFunc(listeners, func(socket accountSocket) bool { return socket.path == path && socket.name == "user:"+principal }) {
				t.Errorf("%s has no listener for %s", path, principal)
			}
			wantArgs := []string{"/bin/chmod", "+a", "user:" + account + " allow read,write", path}
			if !slices.ContainsFunc(commands, func(args []string) bool { return slices.Equal(args, wantArgs) }) {
				t.Errorf("missing ACL call %v; recorded %v", wantArgs, commands)
			}
		}
	}
	mapped := map[string]string{first: "first@h"}
	storeAccounts(t, db, mapped)
	verifyStart(mapped)
	addStoredLogin(t, db, second, "second@h")
	mapped[second] = "second@h"
	verifyStart(mapped)
}

func addStoredLogin(t *testing.T, path, account, principal string) {
	t.Helper()
	store, err := sqlite.Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	bus := core.New()
	if err := bus.Restore(state); err != nil {
		t.Fatal(err)
	}
	if err := bus.Persistence(store); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.SetUser("owner@h", protocol.User{Name: principal}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := bus.SetAccount("owner@h", account, principal, false); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinSocketACLFailureNamesAndClosesTheFailedSocket(t *testing.T) {
	dir := shortSocketDir(t)
	setErr := errors.New("grant failed")
	acl := darwinSocketACL{command: func(_ string, args ...string) ([]byte, error) {
		if args[1] == "user:denied allow read,write" {
			return []byte("operation not permitted"), setErr
		}
		return nil, nil
	}}
	uid := os.Getuid() + 1
	listeners, err := listenAccountSockets(dir, ownerAccount(), []account{{account: "first", uid: uid}, {account: "denied", uid: uid}}, acl)
	denied := api.UserSocket(dir, "denied")
	if len(listeners) != 0 || !errors.Is(err, setErr) || !strings.Contains(err.Error(), denied) || !strings.Contains(err.Error(), "operation not permitted") {
		t.Fatalf("failed ACL returned %d listeners, error %v", len(listeners), err)
	}
	for _, path := range []string{api.UserSocket(dir, "first"), denied} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("failed startup left a socket at %s: %v", path, err)
		}
	}
}
