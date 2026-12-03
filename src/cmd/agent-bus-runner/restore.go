package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/backup"
	"github.com/parf/ai-agent-bus/internal/display"
)

// restore puts a runner backup back (docs/runner/operations.md#restoring-a-backup):
// runner/ only, into an empty directory, after the whole archive is decrypted
// and checked. The packages are named for the host to reinstall; nothing is
// fetched.

// restoreMain runs `agent-bus-runner restore <archive> --key=<file> --host=<directory>`.
func restoreMain(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	key := fs.String("key", "", "the private ssh key the backup was encrypted to")
	host := fs.String("host", "", "the empty directory runner/ comes back into")
	var flags, archives []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			archives = append(archives, args[i])
			continue
		}
		flags = append(flags, args[i])
		if !strings.Contains(args[i], "=") && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	if err := display.ParseFlags(fs, flags); err != nil || fs.NArg() != 0 || len(archives) != 1 || *key == "" || *host == "" {
		fmt.Fprintln(stderr, "usage: agent-bus-runner restore <archive> --key=<file> --host=<directory>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	report, err := restore(ctx, archives[0], *key, *host, runtime.GOOS, homebrewAgeDirs)
	if err != nil {
		fmt.Fprintf(stderr, "agent-bus-runner restore: %v; nothing was written\n", err)
		return 1
	}
	fmt.Fprint(stdout, report)
	return 0
}

// restore decrypts and checks archive, then writes its runner/ into host, and
// answers what the host must still do by hand.
func restore(ctx context.Context, archive, key, host, goos string, ageDirs []string) (string, error) {
	cipher, err := readArchive(archive)
	if err != nil {
		return "", err
	}
	executable, err := runnerAge(goos, ageDirs, os.Geteuid())
	if err != nil {
		return "", err
	}
	plain, err := backup.DecryptWithAge(ctx, executable, cipher, key)
	if err != nil {
		return "", fmt.Errorf("%s does not open with %s: %v", archive, key, err)
	}
	manifest, files, err := backup.Unpack(plain)
	if err != nil {
		return "", err
	}
	if manifest.Info.Kind != backup.KindRunner {
		return "", fmt.Errorf("%s is a record backup, not a runner backup: import it with agent-bus-admin import", archive)
	}
	sidecar, err := os.ReadFile(archive + ".info")
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := backup.CheckSidecar(cipher, manifest, sidecar); err != nil {
		return "", err
	}
	packages, err := restoredPackages(files[packagesFile])
	if err != nil {
		return "", err
	}
	host, err = filepath.Abs(host)
	if err != nil {
		return "", err
	}
	owner, err := emptyTarget(host)
	if err != nil {
		return "", err
	}
	count, err := writeRestore(host, files, owner)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "restored %d files of %s's runner/ from %s into %s\n", count, manifest.Info.Host, manifest.Info.When.Format(time.RFC3339), host)
	for _, p := range packages {
		switch {
		case p.Bundled:
			fmt.Fprintf(&b, "bundled %s: comes with agent-bus at %s\n", p.Name, p.Dir)
		case p.Link != "":
			fmt.Fprintf(&b, "reinstall %s: it was %s, a link to %s\n", p.Name, p.Dir, p.Link)
		default:
			fmt.Fprintf(&b, "reinstall %s: it was %s\n", p.Name, p.Dir)
		}
	}
	b.WriteString("re-provision host git access under runner/.deploy/: it is not in the backup\n")
	b.WriteString("work/ is not in the backup: each agent's data comes back from its own backup\n")
	return b.String(), nil
}

func readArchive(name string) ([]byte, error) {
	fi, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > backup.MaxBytes {
		return nil, fmt.Errorf("%s is not a runner backup archive", name)
	}
	return os.ReadFile(name)
}

func restoredPackages(list []byte) ([]backupPackage, error) {
	var packages []backupPackage
	d := json.NewDecoder(bytes.NewReader(list))
	d.DisallowUnknownFields()
	if list == nil || d.Decode(&packages) != nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("the backup's package list is missing or malformed")
	}
	for _, p := range packages {
		if !segment.MatchString(p.Name) || p.Dir == "" {
			return nil, errors.New("the backup's package list is malformed")
		}
	}
	sort.Slice(packages, func(i, j int) bool { return packages[i].Name < packages[j].Name })
	return packages, nil
}

// emptyTarget refuses a host directory that holds anything, and answers who
// should own what is written: as root, the owner of the existing directory.
func emptyTarget(host string) (*syscall.Stat_t, error) {
	fi, err := os.Lstat(host)
	if os.IsNotExist(err) {
		if os.Geteuid() == 0 {
			return nil, fmt.Errorf("%s does not exist: as root, restore into an empty directory the runner's account owns", host)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", host)
	}
	entries, err := os.ReadDir(host)
	if err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("%s is not empty (it holds %s): restore takes an empty directory and never writes over a runner's files", host, entries[0].Name())
	}
	if os.Geteuid() != 0 {
		return nil, nil
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, fmt.Errorf("cannot read the owner of %s", host)
	}
	return st, nil
}

// writeRestore writes every file below runner/ into a temporary directory in
// host, then moves each top entry into place; a failure removes all of it.
func writeRestore(host string, files map[string][]byte, owner *syscall.Stat_t) (int, error) {
	var names []string
	for name := range files {
		if name == packagesFile {
			continue
		}
		rel, ok := strings.CutPrefix(name, hostPrefix)
		top, _, _ := strings.Cut(rel, "/")
		if !ok || rel == "" || path.Clean(rel) != rel || slices.Contains(notBackedUp, top) {
			return 0, fmt.Errorf("the backup holds %s, which a restore does not write", name)
		}
		names = append(names, rel)
	}
	sort.Strings(names)
	created := false
	if _, err := os.Lstat(host); os.IsNotExist(err) {
		if err := os.Mkdir(host, 0o700); err != nil {
			return 0, err
		}
		created = true
	}
	temp, err := os.MkdirTemp(host, ".restore-")
	if err != nil {
		return 0, err
	}
	var moved []string
	fail := func(err error) (int, error) {
		os.RemoveAll(temp)
		for _, m := range moved {
			os.RemoveAll(filepath.Join(host, m))
		}
		if created {
			os.Remove(host)
		}
		return 0, err
	}
	for _, rel := range names {
		dst := filepath.Join(temp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return fail(err)
		}
		if err := writeNew(dst, files[hostPrefix+rel]); err != nil {
			return fail(err)
		}
	}
	if owner != nil {
		err := filepath.Walk(temp, func(p string, _ os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(p, int(owner.Uid), int(owner.Gid))
		})
		if err != nil {
			return fail(err)
		}
	}
	tops, err := os.ReadDir(temp)
	if err != nil {
		return fail(err)
	}
	for _, top := range tops {
		if err := os.Rename(filepath.Join(temp, top.Name()), filepath.Join(host, top.Name())); err != nil {
			return fail(err)
		}
		moved = append(moved, top.Name())
	}
	if err := os.Remove(temp); err != nil {
		return fail(err)
	}
	return len(names), nil
}

func writeNew(name string, body []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
