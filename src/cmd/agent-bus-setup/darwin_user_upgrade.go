package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

func darwinUserUpgradeCommand(l darwinLayout, service darwinUserServiceOps, process darwinUserProcessOps, uid int, recovering bool) error {
	lock, err := l.lockUserDaemon(false)
	if err != nil {
		return err
	}
	defer lock.Close()
	ops, err := l.userUpgradeOps(service, process, uid)
	if err != nil {
		return err
	}
	if recovering {
		return recoverDarwinUpgrade(l, ops)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bundle, err := checkBundle(filepath.Dir(self))
	if err != nil {
		return err
	}
	if err := upgradeDarwinBundle(l, bundle, ops); err != nil {
		return err
	}
	if err := l.dropDarwinSandboxKeys(service.out); err != nil {
		return err
	}
	// An install from before the block gets it here; one that has a PATH line keeps it alone.
	if err := ensureZshenvPath(l.loginHome(), service.out); err != nil {
		fmt.Fprintf(service.out, "warning: ~/.local/bin is not on PATH for ssh commands: %v\n", err)
	}
	l.prepareAskAI(uid)
	return nil
}

// prepareAskAI refreshes Ask AI's folder for the login after an upgrade, as
// at install: the guides and Claude's first-run answers. A failure waits for
// the first Start, which does the same.
func (l darwinLayout) prepareAskAI(uid int) {
	home, err := darwinUserHome(uid)
	if err == nil {
		err = askai.PrepareWorkDir(home, filepath.Join(l.releasePaths().root, "current"))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: Ask AI is set up at its next Start instead: %v\n", err)
	}
}

func (l darwinLayout) userUpgradeOps(service darwinUserServiceOps, process darwinUserProcessOps, uid int) (darwinUpgradeOps, error) {
	job, err := l.readUserDaemonJobFor(true)
	if err != nil {
		return darwinUpgradeOps{}, fmt.Errorf("read installed user job: %w", err)
	}
	return darwinUpgradeOps{
		protectedParents: l.checkParents,
		daemonUID:        func(string) (uint32, error) { return uint32(uid), nil },
		exchangeState:    exchangeDarwinUpgradeHome,
		version:          service.version,
		space:            enoughBackupSpace,
		out:              service.out,
		warnings:         service.out,
		stopUserDaemon: func(ctx context.Context) error {
			if err := l.stopSelfJobs(ctx, service.launchd, false); err != nil {
				return err
			}
			return l.stopUserService(ctx, service, process)
		},
		resumeSelfJobs: func() { l.restartInstalledSelfJobs(service) },
		startUserDaemon: func(ctx context.Context) error {
			job, err := l.readUserDaemonJobFor(true)
			if err != nil {
				return err
			}
			if err := service.port(job.addr); err != nil {
				return darwinUserPortError(job.addr, err)
			}
			return l.launchUserDaemon(ctx, service, job)
		},
		identity: func(_ string, version, build string, timeout time.Duration) (protocol.NodeIdentity, error) {
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var last error
			for ctx.Err() == nil {
				id, err := service.identity(ctx, l.userDaemonSocket())
				if err == nil {
					return id, matchDarwinUserIdentity(id, version, build, job.owner)
				}
				last = err
				launchdRetry(ctx, 100*time.Millisecond)
			}
			return protocol.NodeIdentity{}, fmt.Errorf("user daemon did not become ready on %s: %w", l.userDaemonSocket(), last)
		},
	}, nil
}

func (l darwinLayout) stopUserService(ctx context.Context, service darwinUserServiceOps, process darwinUserProcessOps) error {
	domain := l.launchdDomain()
	var unloaded bool
	switch err := service.launchd(ctx, "print", domain); {
	case errors.Is(err, errLaunchdNoDomain):
	case err != nil:
		return err
	default:
		target := domain + "/" + l.label
		err := service.launchd(ctx, "print", target)
		if err == nil {
			if err := unloadLaunchdJob(ctx, service.launchd, target); err != nil {
				return err
			}
			unloaded = true
		} else if !errors.Is(err, errLaunchdAbsent) {
			return err
		}
	}
	if _, err := os.Lstat(l.detachedRecordPath()); errors.Is(err, os.ErrNotExist) && unloaded {
		for ctx.Err() == nil {
			_, probeErr := service.identity(ctx, l.userDaemonSocket())
			if userDaemonNotServing(probeErr) {
				return nil
			}
			launchdRetry(ctx, 100*time.Millisecond)
		}
		return fmt.Errorf("launchd removed %s but %s still answers", l.label, l.userDaemonSocket())
	}
	return l.stopDetachedUserDaemon(ctx, service, process)
}

func (l darwinLayout) uninstallUserDaemon(service darwinUserServiceOps, process darwinUserProcessOps, purge bool) error {
	p := l.releasePaths()
	lock, err := l.lockUserDaemon(true)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := os.Lstat(p.upgradeJournalPath()); err == nil {
		return fmt.Errorf("an interrupted upgrade is recorded; run %s first", l.recoverCommand())
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := l.readUserDaemonJob(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	paths := []string{filepath.Join(p.root, "releases")}
	if purge {
		paths = append(paths, l.home, darwinBackupRoot(l))
	}
	for _, path := range append(paths, l.plist, filepath.Join(p.root, "current"), p.bin) {
		if err := l.checkParents(path); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	if err := l.stopSelfJobs(ctx, service.launchd, true); err != nil {
		return err
	}
	if err := l.stopUserService(ctx, service, process); err != nil {
		return err
	}
	if err := os.Remove(l.plist); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := p.removeOwnCommandLinks(); err != nil {
		return err
	}
	current := filepath.Join(p.root, "current")
	if _, err := p.currentReleaseID(); err == nil {
		if err := os.Remove(current); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if purge {
		home := l.loginHome()
		run, err := filepath.Rel(home, l.run)
		if err != nil {
			return err
		}
		// Removing the runtime tree also removes Ask AI's work directory.
		for _, relative := range []string{askai.StateDirRelative, run} {
			if err := removeRunnerHomeTree(home, relative); err != nil {
				return err
			}
		}
	}
	for _, path := range paths {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	if err := os.Remove(l.upgradeLock()); err != nil {
		return err
	}
	if err := os.Remove(p.root); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
		return err
	}
	if err := removeZshenvPath(l.loginHome(), service.out); err != nil {
		fmt.Fprintf(service.out, "warning: agent-bus's PATH block stays in ~/.zshenv: %v\n", err)
	}
	if purge {
		fmt.Fprintln(service.out, "AgentBus user install and its data removed.")
	} else {
		fmt.Fprintf(service.out, "AgentBus user install removed. Data remains in %s.\n", l.home)
	}
	return nil
}

func (p releasePaths) removeOwnCommandLinks() error {
	links := p.commandLinks()
	// UI.3 adds this optional link to the same current selector.
	links["tmux"] = filepath.Join(p.root, "current", "tools", "tmux")
	for name, want := range links {
		path := filepath.Join(p.bin, name)
		target, err := os.Readlink(path)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.EINVAL) {
			continue
		}
		if err != nil {
			return err
		}
		if target == want {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// darwinUserHome is the login's home; tests give a temporary one.
var darwinUserHome = func(uid int) (string, error) {
	account, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return "", err
	}
	return account.HomeDir, nil
}

// dropDarwinSandboxKeys removes the sandbox key from every entry of the user
// runner's agents.json: macOS has no managed sandbox, and the runner refuses
// the key by name there. Every other key stays as written.
func (l darwinLayout) dropDarwinSandboxKeys(out io.Writer) error {
	path := filepath.Join(l.selfRunnerState(), "agents.json")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := l.checkUserDaemonFile(path); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	entries := map[string]map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var dropped []string
	for key, entry := range entries {
		if _, ok := entry["sandbox"]; ok {
			delete(entry, "sandbox")
			dropped = append(dropped, key)
		}
	}
	if len(dropped) == 0 {
		return nil
	}
	slices.Sort(dropped)
	data, err = json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	if err := l.writeUserDaemonFile(path, append(data, '\n')); err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed the sandbox setting from %s (%s): macOS has no managed sandbox.\n", path, strings.Join(dropped, ", "))
	return nil
}
