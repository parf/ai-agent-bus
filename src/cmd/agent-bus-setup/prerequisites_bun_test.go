package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestLinuxBunArchiveIsVerifiedBeforeUnpack(t *testing.T) {
	const entry = "bun-linux-x64/bun"
	const executable = "#!/bin/sh\necho 'fixture bun'\n"
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	member, err := writer.Create(entry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(member, executable); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	asset, err := linuxBunAsset("amd64")
	if err != nil || asset.entry != entry {
		t.Fatalf("select x64 Bun asset: %+v, %v", asset, err)
	}
	for _, test := range []struct {
		name string
		body []byte
		sha  string
	}{
		{"wrong checksum", archive.Bytes(), asset.sha},
		{"not a zip", []byte("this is not a zip"), asset.sha},
		{"verified archive", archive.Bytes(), fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSetupPrereqFixture(t)
			host := f.linuxPrereq()
			host.download = func(url string) (io.ReadCloser, error) {
				if url != asset.url {
					t.Fatalf("downloaded %q, want pinned %q", url, asset.url)
				}
				return io.NopCloser(bytes.NewReader(test.body)), nil
			}
			pinned := asset
			pinned.sha = test.sha
			dst := filepath.Join(f.bin, "bun")
			err := host.installLinuxBun(pinned, dst)
			if test.name != "verified archive" {
				if err == nil || !strings.Contains(err.Error(), "Bun archive SHA-256 mismatch") {
					t.Fatalf("unverified archive parsed or installed: %v", err)
				}
				if _, err := os.Stat(dst); !os.IsNotExist(err) {
					t.Fatalf("unverified archive left a binary: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if body, err := os.ReadFile(dst); err != nil || string(body) != executable {
				t.Fatalf("installed Bun content %q, %v", body, err)
			}
			info, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			owner := info.Sys().(*syscall.Stat_t)
			if info.Mode().Perm() != 0o755 || int(owner.Uid) != host.uid || int(owner.Gid) != host.gid {
				t.Fatalf("installed Bun mode %#o, owner %d:%d", info.Mode(), owner.Uid, owner.Gid)
			}
			if staged, err := filepath.Glob(filepath.Join(f.bin, ".agent-bus-bun-*")); err != nil || len(staged) != 0 {
				t.Fatalf("Bun staging remains: %v, %v", staged, err)
			}
		})
	}
}
