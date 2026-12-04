package main

import (
	"errors"
	"flag"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/tlsdir"
)

func TestDarwinTLSRepairKeepsDirectoryAndKeyPrivate(t *testing.T) {
	l, ran := fakeDarwin(t)
	oldUser, oldGroup, oldRead := darwinLookupUser, darwinLookupGroup, readTLSAsDaemon
	t.Cleanup(func() {
		darwinLookupUser, darwinLookupGroup, readTLSAsDaemon = oldUser, oldGroup, oldRead
	})
	gid := strconv.Itoa(os.Getegid())
	darwinLookupUser = func(name string) (*user.User, error) {
		return &user.User{Username: name, Gid: gid}, nil
	}
	darwinLookupGroup = func(name string) (*user.Group, error) {
		return &user.Group{Name: name, Gid: gid}, nil
	}
	readTLSAsDaemon = func(string, string) error { return os.ErrPermission }
	dir := filepath.Join(t.TempDir(), "tls")
	carryTLSFixture(t, dir)
	key := filepath.Join(dir, tlsdir.KeyFile)
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	c := tlsChoice{dir: dir}
	err := l.install("/fixture/agent-busd", mustName(t, "alice"), &c, "fixture job")
	for path, want := range map[string]os.FileMode{dir: 0o700, key: 0o644} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatal(statErr)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("TLS repair changed %s to %04o, want %04o", path, got, want)
		}
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("install = %v, want refusal when the daemon cannot read the TLS files", err)
	}
	for _, call := range *ran {
		if strings.HasPrefix(call, "launchctl ") {
			t.Errorf("setup reached launchctl after TLS refusal: %s", call)
		}
	}
}

const darwinFixturePublicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestDarwinDryRunRefusesMalformedFirstUserKey(t *testing.T) {
	l, ran := fakeDarwin(t)
	t.Setenv("SUDO_USER", "")
	t.Setenv("SUDO_UID", "")
	dir := t.TempDir()
	key := filepath.Join(dir, "bad.pub")
	if err := os.WriteFile(key, []byte("ssh-ed25519 YQ==\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs := flag.NewFlagSet("fixture", flag.ContinueOnError)
	tls := &tlsChoice{dir: filepath.Join(dir, "tls")}
	err := darwinSetup(fs, l, "alice", "127.0.0.1:6767", "/fixture/agent-busd", key, false, true, tls)
	if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "public key") {
		t.Errorf("dry run = %v, want malformed public-key refusal for %s", err, key)
	}
	if len(*ran) != 0 {
		t.Errorf("dry run recorded service commands: %v", *ran)
	}
}

func TestDarwinInstallerKeyIsOwnedBoundedAndValidated(t *testing.T) {
	dir := t.TempDir()
	uid := uint32(os.Geteuid())
	for _, tc := range []struct {
		name, content, wantError string
		owner                    uint32
	}{
		{"valid", darwinFixturePublicKey + " installer comment\n", "", uid},
		{"foreign-owner", darwinFixturePublicKey, "owned by installer", uid + 1},
		{"malformed", "ssh-ed25519 YQ==", "public key", uid},
		{"multiple", darwinFixturePublicKey + "\n" + darwinFixturePublicKey, "one key", uid},
		{"oversized", darwinFixturePublicKey + " " + strings.Repeat("x", darwinInstallerKeyLimit), "byte public-key limit", uid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readDarwinInstallerKey(path, tc.owner)
			if tc.wantError == "" {
				if err != nil || string(got) != darwinFixturePublicKey+"\n" {
					t.Fatalf("key read = %q, %v", got, err)
				}
			} else if got != nil || err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("key read = %q, %v, want %q", got, err, tc.wantError)
			}
		})
	}
	link := filepath.Join(dir, "link.pub")
	if err := os.Symlink(filepath.Join(dir, "valid"), link); err != nil {
		t.Fatal(err)
	}
	if got, err := readDarwinInstallerKey(link, uid); got != nil || err == nil {
		t.Fatalf("read through a symlink: %q, %v", got, err)
	}
}
