package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/backup"
	"github.com/parf/ai-agent-bus/internal/version"
)

// The runner's backup (docs/runner/operations.md#backing-up-the-runner) is
// runner/, its --host directory, encrypted with age to its Owner's enrolled
// ssh-ed25519 keys, and written to runner/backups/. Nothing is written until
// it is encrypted, and no answer carries anything but the public sidecar.

// backupsDir holds the runner's backups, under runner/ and never inside one.
const backupsDir = "backups"

// notBackedUp are runner/'s own directories the backup leaves out: the agents'
// data, the host's git access, the merged overrides a reload rebuilds, and the
// backups themselves.
var notBackedUp = []string{"work", ".deploy", ".merged", backupsDir}

// Inside the archive: runner/ under its own name, beside the list of packages
// the restored host reinstalls.
const (
	hostPrefix   = "runner/"
	packagesFile = "packages.json"
)

// backupPackage is one installed package a restore names to reinstall.
type backupPackage struct {
	Name    string `json:"name"`
	Dir     string `json:"dir"`
	Link    string `json:"link,omitempty"` // a linked checkout's target
	Bundled bool   `json:"bundled,omitempty"`
}

var homebrewAgeDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// backup answers the backup call: the archive's public sidecar, then where it
// was written.
func (r *runner) backup(ctx context.Context) (string, error) {
	return r.backupForPlatform(ctx, runtime.GOOS, homebrewAgeDirs)
}

func (r *runner) backupForPlatform(ctx context.Context, goos string, ageDirs []string) (string, error) {
	executable, err := runnerAge(goos, ageDirs)
	if err != nil {
		return "", fmt.Errorf("backup %w; the runner never writes an unencrypted backup", err)
	}
	packages, err := r.backupPackages()
	if err != nil {
		return "", err
	}
	var keys api.RunnerBackupKeys
	if err := r.bus.postContext(ctx, "/runner/backup-keys", struct{}{}, &keys); err != nil {
		return "", fmt.Errorf("no backup keys from the daemon: %v", err)
	}
	path, sidecar, err := writeBackup(ctx, executable, r.host, r.name, packages, keys.Recipients, time.Now())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\nwritten runner/%s/%s and its .info", sidecar, backupsDir, filepath.Base(path)), nil
}

func runnerAge(goos string, ageDirs []string) (string, error) {
	candidates := []string{"age"}
	hint := "install age (src/INSTALL.md)"
	if goos == "darwin" {
		for _, dir := range ageDirs {
			candidates = append(candidates, filepath.Join(dir, "age"))
		}
		hint = "run brew install age (src/INSTALL.md)"
	}
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		if goos != "darwin" {
			return path, nil
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", fmt.Errorf("needs the age command: %s", hint)
}

// backupPackages is every installed package, once, by name and directory.
func (r *runner) backupPackages() ([]backupPackage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loadErr != "" {
		return nil, errors.New("nothing is loaded, so a backup would name no package: " + r.loadErr)
	}
	seen := map[string]bool{}
	var out []backupPackage
	for _, in := range r.installed {
		if in.Dir == "" || seen[in.Dir] {
			continue
		}
		seen[in.Dir] = true
		root := in.Source
		if root == "" {
			root = r.agents
		}
		p := backupPackage{Name: in.Dir, Dir: filepath.Join(root, in.Dir), Bundled: in.Bundled}
		if in.Path != "" && in.Path != p.Dir {
			p.Link = in.Path
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// writeBackup encrypts host's files and packages to recipients, writes the
// archive and its sidecar exclusively under host/backups, and answers both.
func writeBackup(ctx context.Context, executable, host, who string, packages []backupPackage, recipients []string, now time.Time) (string, []byte, error) {
	files, err := hostFiles(host)
	if err != nil {
		return "", nil, err
	}
	list, err := json.MarshalIndent(packages, "", "  ")
	if err != nil {
		return "", nil, err
	}
	files[packagesFile] = list
	var fingerprints, names []string
	for _, key := range recipients {
		fp, err := backup.Fingerprint(key)
		if err != nil {
			return "", nil, err
		}
		fingerprints = append(fingerprints, fp)
	}
	for _, p := range packages {
		names = append(names, p.Name)
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", nil, errors.New("cannot read the host's name")
	}
	var exclude []string
	for _, d := range notBackedUp {
		exclude = append(exclude, hostPrefix+d+"/")
	}
	info := backup.Info{Kind: backup.KindRunner, Host: hostname, Version: version.String, When: now.UTC(), Who: who, Exclude: exclude, Names: names, Recipients: fingerprints}
	packed, err := backup.Pack(info, files)
	if err != nil {
		return "", nil, err
	}
	cipher, err := backup.EncryptWithAge(ctx, executable, packed, recipients)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(host, backupsDir)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		return "", nil, fmt.Errorf("runner/%s is not a directory; the runner writes backups only into its own", backupsDir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	sidecar, err := backup.SidecarBytes(info, cipher)
	if err != nil {
		return "", nil, err
	}
	path := backup.Path(dir, info)
	if err := backup.WriteFiles(path, cipher, sidecar); err != nil {
		return "", nil, err
	}
	return path, sidecar, nil
}

// hostFiles is every file under host the backup takes, named by its path
// below runner/. A link or a special file stops it: a backup that quietly
// skipped one would restore a host that is not the one backed up.
func hostFiles(host string) (map[string][]byte, error) {
	files := map[string][]byte{}
	var total int64
	err := filepath.WalkDir(host, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(host, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !strings.Contains(rel, "/") && slices.Contains(notBackedUp, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch t := d.Type(); {
		case t.IsDir():
			return nil
		case t&fs.ModeSymlink != 0:
			return fmt.Errorf("runner/%s is a symbolic link; the backup takes none", rel)
		case !t.IsRegular():
			return fmt.Errorf("runner/%s is not a regular file; the backup takes none", rel)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if total += fi.Size(); total > backup.MaxBytes {
			return errors.New("runner/ holds more than 256 MiB outside work/: too much to back up")
		}
		if len(files) >= backup.MaxFiles {
			return fmt.Errorf("runner/ holds more than %d files outside work/: too many to back up", backup.MaxFiles)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[hostPrefix+rel] = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}
