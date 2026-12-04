package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
			stale := filepath.Join(f.bin, bunStagePrefix+"123")
			if err := os.Mkdir(stale, 0o700); err != nil {
				t.Fatal(err)
			}
			host.download = func(url string) (io.ReadCloser, error) {
				info, err := os.Lstat(host.bunLock)
				if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
					t.Fatalf("private Bun lock missing at download: %v, %v", info, err)
				}
				if _, err := os.Lstat(stale); !os.IsNotExist(err) {
					t.Fatalf("stale Bun stage still exists at download: %v", err)
				}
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
			if staged, err := filepath.Glob(filepath.Join(f.bin, bunStagePrefix+"*")); err != nil || len(staged) != 0 {
				t.Fatalf("Bun staging remains: %v, %v", staged, err)
			}
		})
	}
}

type bunFixtureTransport struct {
	host  string
	tls   http.RoundTripper
	calls []string
}

func (t *bunFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.calls = append(t.calls, req.URL.Host)
	local := req.Clone(req.Context())
	local.URL.Host = t.host
	return t.tls.RoundTrip(local)
}

func TestLinuxBunDownloadPolicy(t *testing.T) {
	const (
		source = "github.com"
		cdn    = "release-assets.githubusercontent.com"
		object = "objects.githubusercontent.com"
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			http.Redirect(w, r, "https://"+cdn+"/asset", http.StatusFound)
		case "/asset":
			http.Redirect(w, r, "https://"+object+"/bun.zip", http.StatusFound)
		case "/foreign":
			http.Redirect(w, r, "https://"+cdn+".example/bun.zip", http.StatusFound)
		case "/downgrade":
			http.Redirect(w, r, "http://"+cdn+"/bun.zip", http.StatusFound)
		case "/oversize":
			w.Header().Set("Content-Length", strconv.Itoa(bunDownloadLimit+1))
			w.WriteHeader(http.StatusOK)
		default:
			fmt.Fprint(w, "bun fixture")
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, address, refusal string
		calls                  []string
	}{
		{"GitHub asset redirects", "https://" + source + "/release", "", []string{source, cdn, object}},
		{"plain HTTP start", "http://" + source + "/bun.zip", "requires the upstream GitHub HTTPS release URL", nil},
		{"foreign start", "https://" + cdn + "/bun.zip", "requires the upstream GitHub HTTPS release URL", nil},
		{"foreign redirect", "https://" + source + "/foreign", "refusing Bun download redirect to " + cdn + ".example", []string{source}},
		{"HTTP redirect", "https://" + source + "/downgrade", "refusing unsafe Bun download redirect", []string{source}},
		{"oversize", "https://" + source + "/oversize", "Bun release download exceeds 80 MiB", []string{source}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &bunFixtureTransport{
				host: strings.TrimPrefix(server.URL, "https://"),
				tls:  server.Client().Transport,
			}
			body, err := fetchLinuxBun(tc.address, transport)
			if body != nil {
				defer body.Close()
			}
			if !slices.Equal(transport.calls, tc.calls) {
				t.Fatalf("Bun download visited %v, want %v", transport.calls, tc.calls)
			}
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("Bun download got %v, want %q", err, tc.refusal)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(body)
			if err != nil || string(data) != "bun fixture" {
				t.Fatalf("Bun download body %q, %v", data, err)
			}
		})
	}
}

func TestLinuxBunStageCleanupKeepsForeignAndNonStagePaths(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, bunStagePrefix+"123")
	unrelated := filepath.Join(root, "unrelated")
	link := filepath.Join(root, bunStagePrefix+"456")
	file := filepath.Join(root, bunStagePrefix+"789")
	openDir := filepath.Join(root, bunStagePrefix+"999")
	for _, dir := range []string{stage, unrelated, openDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(openDir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unrelated, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := removeStaleBunStages(root, os.Geteuid()+1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("cleaned up a stage owned by another uid: %v", err)
	}
	if err := removeStaleBunStages(root, os.Geteuid()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stage); !os.IsNotExist(err) {
		t.Fatalf("owned stale stage remains: %v", err)
	}
	for _, path := range []string{unrelated, link, file, openDir} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("Bun cleanup touched %s: %v", path, err)
		}
	}
}

func TestLinuxBunLockCreatesMode0600UnderRestrictedUmask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bun-install.lock")
	// Umask is process-wide. Keep the change around the open only and run
	// this test sequentially.
	previous := syscall.Umask(0o277)
	lock, err := acquireBunLock(path, os.Geteuid(), 0)
	syscall.Umask(previous)
	if err != nil {
		t.Fatalf("could not acquire a new Bun lock under umask 0277: %v", err)
	}
	defer lock.Close()

	info, err := lock.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("Bun lock mode %#o under umask 0277, want 0600", mode)
	}
}

func TestLinuxBunHeldLockHasBoundedRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bun-install.lock")
	holder, err := acquireBunLock(path, os.Geteuid(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	refused := make(chan error, 1)
	go func() {
		lock, err := acquireBunLock(path, os.Geteuid(), 20*time.Millisecond)
		if lock != nil {
			lock.Close()
		}
		refused <- err
	}()
	select {
	case err := <-refused:
		if err == nil || !strings.Contains(err.Error(), "timed out waiting for Bun install lock "+path) {
			t.Fatalf("a held Bun install lock must give a named timeout: %v", err)
		}
	case <-time.After(time.Second):
		holder.Close()
		<-refused
		t.Fatal("a held Bun install lock blocked beyond the refusal deadline")
	}
}

func TestLinuxBunLockRefusesUnsafeFiles(t *testing.T) {
	root := t.TempDir()
	private := filepath.Join(root, "private")
	if err := os.WriteFile(private, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(private, link); err != nil {
		t.Fatal(err)
	}
	readable := filepath.Join(root, "readable")
	if err := os.WriteFile(readable, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readable, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path   string
		owner  int
		reason string
	}{
		{link, os.Geteuid(), "open Bun install lock"},
		{readable, os.Geteuid(), "private 0600 regular file"},
		{private, os.Geteuid() + 1, "private 0600 regular file"},
	} {
		t.Run(filepath.Base(tc.path), func(t *testing.T) {
			lock, err := acquireBunLock(tc.path, tc.owner, 0)
			if lock != nil {
				lock.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("unsafe Bun lock accepted or misdiagnosed at %s: %v", tc.path, err)
			}
		})
	}
}
