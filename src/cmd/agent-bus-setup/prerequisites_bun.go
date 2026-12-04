package main

import (
	"archive/zip"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const pinnedBunVersion = "1.4.5"
const bunStagePrefix = ".agent-bus-bun-"

const (
	bunDownloadLimit = 80 << 20
	bunBinaryLimit   = 256 << 20
	bunLockWait      = 30 * time.Second
)

type bunAsset struct {
	url, sha, entry string
}

func linuxBunAsset(goarch string) (bunAsset, error) {
	var platform, sha string
	switch goarch {
	case "amd64":
		platform, sha = "linux-x64", "94559b3b528995a49452f9f2404cec74f2efd7d06e0a000a8cd214b02c3666eb"
	case "arm64":
		platform, sha = "linux-aarch64", "18656a3bf0ea5641f5796ae4213b75255579a70a0fded2f337933785568cdf84"
	default:
		return bunAsset{}, fmt.Errorf("no pinned Linux Bun %s archive for %s", pinnedBunVersion, goarch)
	}
	// See the tagged release's SHASUMS256.txt, matched to its asset digests.
	name := "bun-" + platform
	base := "https://github.com/oven-sh/bun/releases/download/bun-v" + pinnedBunVersion + "/"
	return bunAsset{url: base + name + ".zip", sha: sha, entry: name + "/bun"}, nil
}

func downloadLinuxBun(address string) (io.ReadCloser, error) {
	roots, err := bunDownloadRoots()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
		TLSClientConfig:     &tls.Config{RootCAs: roots},
	}
	return fetchLinuxBun(address, transport)
}

func fetchLinuxBun(address string, transport http.RoundTripper) (io.ReadCloser, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil {
		return nil, errors.New("Bun download requires the upstream GitHub HTTPS release URL")
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.User != nil {
				return errors.New("refusing unsafe Bun download redirect")
			}
			// GitHub releases redirect to these asset hosts. The pinned SHA-256
			// still has to match before setup unpacks the archive.
			switch req.URL.Host {
			case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
				return nil
			}
			return fmt.Errorf("refusing Bun download redirect to %s", req.URL.Hostname())
		},
	}
	resp, err := client.Get(u.String())
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("Bun release download returned %s", resp.Status)
	}
	if resp.ContentLength > bunDownloadLimit {
		resp.Body.Close()
		return nil, fmt.Errorf("Bun release download exceeds %d MiB", bunDownloadLimit>>20)
	}
	return resp.Body, nil
}

// Use the distribution's CA bundle without consulting the invoking user's
// SSL_CERT_FILE or SSL_CERT_DIR. The HTTP transport also leaves Proxy unset.
func bunDownloadRoots() (*x509.CertPool, error) {
	for _, path := range []string{
		"/etc/ssl/certs/ca-certificates.crt",                // Debian, Ubuntu, Arch
		"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // Fedora, RHEL, AlmaLinux
	} {
		pem, err := os.ReadFile(path)
		if err == nil {
			roots := x509.NewCertPool()
			if roots.AppendCertsFromPEM(pem) {
				return roots, nil
			}
		}
	}
	return nil, errors.New("Bun download needs the system CA bundle; install ca-certificates")
}

func (h linuxPrereqHost) installLinuxBun(asset bunAsset, dst string) error {
	parent := filepath.Dir(dst)
	if err := h.checkDir(parent, h.uid); err != nil {
		return err
	}
	// Serialize cleanup and publication with other Bun installs. Keep the
	// private lock file in place so waiters and later installs use one inode.
	if err := h.checkDir(filepath.Dir(h.bunLock), h.uid); err != nil {
		return err
	}
	guard, err := acquireBunLock(h.bunLock, h.uid, bunLockWait)
	if err != nil {
		return err
	}
	defer guard.Close()
	if err := removeStaleBunStages(parent, h.uid); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, bunStagePrefix)
	if err != nil {
		return fmt.Errorf("stage Bun beside %s: %w", dst, err)
	}
	defer os.RemoveAll(stage)

	src, err := h.download(asset.url)
	if err != nil {
		return fmt.Errorf("download Bun %s: %w", pinnedBunVersion, err)
	}
	defer src.Close()
	archive, err := os.OpenFile(filepath.Join(stage, "release.zip"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer archive.Close()
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(archive, digest), io.LimitReader(src, bunDownloadLimit+1))
	if err != nil {
		return fmt.Errorf("read the Bun archive: %w", err)
	}
	if size > bunDownloadLimit {
		return fmt.Errorf("Bun archive exceeds %d MiB", bunDownloadLimit>>20)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != asset.sha {
		return fmt.Errorf("Bun archive SHA-256 mismatch: expected %s, got %s", asset.sha, got)
	}
	contents, err := zip.NewReader(archive, size)
	if err != nil {
		return fmt.Errorf("unpack verified Bun archive: %w", err)
	}
	stagedBin := filepath.Join(stage, "bun")
	if err := unpackLinuxBun(contents, asset.entry, stagedBin, h.uid, h.gid); err != nil {
		return err
	}
	// Publish in one step after verification and fsync. An executable that
	// appeared while this ran is never overwritten.
	if err := os.Link(stagedBin, dst); err != nil {
		return fmt.Errorf("install Bun at %s: %w", dst, err)
	}
	return nil
}

func acquireBunLock(path string, owner int, wait time.Duration) (*os.File, error) {
	const flags = os.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK
	file, err := os.OpenFile(path, flags|os.O_CREATE|os.O_EXCL, 0o600)
	created := err == nil
	if errors.Is(err, os.ErrExist) {
		file, err = os.OpenFile(path, flags, 0)
	}
	if err != nil {
		return nil, fmt.Errorf("open Bun install lock %s: %w", path, err)
	}
	if created {
		if err := file.Chmod(0o600); err != nil {
			file.Close()
			return nil, fmt.Errorf("set Bun install lock mode %s: %w", path, err)
		}
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("check Bun install lock %s: %w", path, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || int(stat.Uid) != owner || stat.Nlink != 1 {
		file.Close()
		return nil, fmt.Errorf("Bun install lock %s must be a private 0600 regular file owned by uid %d with one link", path, owner)
	}

	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EINTR) {
			file.Close()
			return nil, fmt.Errorf("acquire Bun install lock %s: %w", path, err)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			file.Close()
			return nil, fmt.Errorf("timed out waiting for Bun install lock %s", path)
		}
		time.Sleep(min(100*time.Millisecond, remaining))
	}
}

func removeStaleBunStages(parent string, owner int) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), bunStagePrefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != owner || info.Mode().Perm()&0o077 != 0 {
			continue
		}
		path := filepath.Join(parent, entry.Name())
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove stale Bun stage %s: %w", path, err)
		}
	}
	return nil
}

func unpackLinuxBun(contents *zip.Reader, name, path string, uid, gid int) error {
	var chosen *zip.File
	for _, candidate := range contents.File {
		if candidate.Name == name {
			if chosen != nil {
				return fmt.Errorf("Bun archive repeats %s", name)
			}
			chosen = candidate
		}
	}
	if chosen == nil || !chosen.Mode().IsRegular() || chosen.UncompressedSize64 == 0 || chosen.UncompressedSize64 > bunBinaryLimit {
		return fmt.Errorf("Bun archive needs one regular %s within %d MiB", name, bunBinaryLimit>>20)
	}
	src, err := chosen.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer dst.Close()
	size, err := io.Copy(dst, io.LimitReader(src, bunBinaryLimit+1))
	if err != nil {
		return err
	}
	if size > bunBinaryLimit {
		return fmt.Errorf("Bun binary exceeds %d MiB", bunBinaryLimit>>20)
	}
	if err := dst.Chown(uid, gid); err != nil {
		return err
	}
	if err := dst.Chmod(0o755); err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	return dst.Close()
}
