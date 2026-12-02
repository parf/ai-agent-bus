package api

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLinuxSocketPathsGolden(t *testing.T) {
	const installed = "/run/agent-bus"
	const shared = "bus.sock"
	account := ""
	if current, err := user.Current(); err == nil {
		account = current.Username
	}
	loginSocket := shared
	if account != "" {
		loginSocket = "user-" + account + ".sock"
	}
	cases := []struct {
		name           string
		xdg            bool
		accountEntry   string
		sharedEntry    string
		accountWinsXDG bool
		sharedWinsXDG  bool
	}{
		{name: "no XDG directory"},
		{name: "missing XDG sockets fall back to installed paths", xdg: true},
		{name: "regular files are ignored", xdg: true, accountEntry: "file", sharedEntry: "file"},
		{name: "account socket serves a caller without a token", xdg: true, accountEntry: "socket", accountWinsXDG: true},
		{name: "shared socket serves a caller with a token", xdg: true, sharedEntry: "socket", sharedWinsXDG: true},
		{name: "XDG first for both identities", xdg: true, accountEntry: "socket", sharedEntry: "socket", accountWinsXDG: true, sharedWinsXDG: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := shortSocketDir(t)
			temp := filepath.Join(base, "tmp")
			xdg := filepath.Join(base, "xdg")
			loginDir := filepath.Join(xdg, "agent-bus")
			if err := os.MkdirAll(loginDir, 0o700); err != nil {
				t.Fatal(err)
			}
			// A Linux client must never choose the hand-started daemon's temp path.
			if err := os.MkdirAll(filepath.Join(temp, "agent-bus"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", temp)
			legacy := filepath.Join(temp, fmt.Sprintf("agent-bus-%d.sock", os.Getuid()))
			listenGoldenSocket(t, legacy)
			listenGoldenSocket(t, filepath.Join(temp, "agent-bus", shared))
			if account != "" {
				listenGoldenSocket(t, filepath.Join(temp, "agent-bus", loginSocket))
				writeGoldenSocketEntry(t, filepath.Join(loginDir, loginSocket), tc.accountEntry)
			}
			writeGoldenSocketEntry(t, filepath.Join(loginDir, shared), tc.sharedEntry)

			wantDefault := legacy
			if tc.xdg {
				t.Setenv("XDG_RUNTIME_DIR", xdg)
				wantDefault = filepath.Join(loginDir, shared)
			} else {
				t.Setenv("XDG_RUNTIME_DIR", "")
			}
			if got := DefaultSocket(); got != wantDefault {
				t.Errorf("daemon default = %q, want %q", got, wantDefault)
			}

			accountWinsXDG := tc.accountWinsXDG
			if account == "" {
				accountWinsXDG = tc.sharedWinsXDG
			}
			for _, caller := range []struct {
				name    string
				file    string
				token   bool
				usesXDG bool
			}{
				{name: "account", file: loginSocket, usesXDG: accountWinsXDG},
				{name: "token", file: shared, token: true, usesXDG: tc.sharedWinsXDG},
			} {
				dir := installed
				if caller.usesXDG {
					dir = loginDir
				}
				want := filepath.Join(dir, caller.file)
				if got := ClientSocketFor(caller.token); got != want {
					t.Errorf("%s discovery = %q, want %q", caller.name, got, want)
				}
			}
		})
	}
	if got, want := SystemSocket(), filepath.Join(installed, shared); got != want {
		t.Errorf("installed shared socket = %q, want %q", got, want)
	}
}

func TestLinuxSocketCreatedUnderGroupWritableUmaskIsAdmitted(t *testing.T) {
	// Umask is process-wide, so this test must run serially.
	previousUmask := syscall.Umask(0o002)
	defer syscall.Umask(previousUmask)

	xdg := shortSocketDir(t)
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	path, err := DefaultSocketPath()
	want := filepath.Join(xdg, "agent-bus", "bus.sock")
	if err != nil || path != want {
		t.Fatalf("default socket = %q, %v; want %q", path, err, want)
	}
	dir := filepath.Dir(path)
	if err := PrepareSocketDir(dir); err != nil {
		t.Fatal(err)
	}
	listenGoldenSocket(t, path)
	if got, err := DiscoverClientSocket(true); err != nil || got != path {
		t.Fatalf("token discovery refused the daemon's new socket: got %q, %v; want %q", got, err, path)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o711 {
		t.Fatalf("socket directory mode = %04o; want 0711", mode)
	}
}

func writeGoldenSocketEntry(t *testing.T, path, kind string) {
	t.Helper()
	switch kind {
	case "file":
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	case "socket":
		listenGoldenSocket(t, path)
	}
}

func listenGoldenSocket(t *testing.T, path string) {
	t.Helper()
	listener, err := listenTestUnix(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
}
