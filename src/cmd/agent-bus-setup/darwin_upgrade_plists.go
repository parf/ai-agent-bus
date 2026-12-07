package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const (
	darwinUpgradePlistLimit   = 64 << 10
	darwinUpgradeJournalLimit = 32 << 20
)

// The protected upgrade journal holds both versions. It names managed jobs
// by role or login, not by a path that recovery could write as root.
type darwinPlistChange struct {
	Label  string             `json:"label"`
	Runner *darwinUpgradeUser `json:"runner,omitempty"`
	Before []byte             `json:"before"`
	After  []byte             `json:"after"`
}

type darwinPlistTarget struct {
	path  string
	read  func() ([]byte, error)
	write func([]byte) error
}

func darwinSetupPlist(path string, check func(string) error) darwinPlistTarget {
	return darwinPlistTarget{
		path: path,
		read: func() ([]byte, error) {
			if err := check(path); err != nil {
				return nil, err
			}
			return readDarwinSetupFile(path, darwinUpgradePlistLimit)
		},
		write: func(data []byte) error {
			staged, err := stageDarwinSetupJob(path, string(data), check)
			if err != nil {
				return err
			}
			defer removeDarwinSetupJob(staged, check)
			if err := publishDarwinSetupJob(staged, path, check); err != nil {
				return err
			}
			parent, err := openDarwinManagedParent(path, check)
			if err != nil {
				return err
			}
			defer parent.Close()
			return parent.Sync()
		},
	}
}

func (ops darwinUpgradeOps) readUpgradeFile(l darwinLayout, path string, limit int64) ([]byte, error) {
	if l.self {
		return l.readUserSetupFile(path, limit)
	}
	if err := ops.protectedParents(path); err != nil {
		return nil, err
	}
	return readDarwinSetupFile(path, limit)
}

func readDarwinSetupFile(path string, limit int64) ([]byte, error) {
	f, err := openDarwinSetupJob(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readDarwinSetupBytes(f, limit)
}

func readDarwinSetupBytes(f *os.File, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s exceeds the %d-byte setup file limit", f.Name(), limit)
	}
	return b, nil
}

func (ops darwinUpgradeOps) plistChanges(l darwinLayout, old []byte) ([]darwinPlistChange, error) {
	job, err := l.renderUpgradeDaemonPlist(old)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", l.plist, err)
	}
	return []darwinPlistChange{{Label: l.label, Before: old, After: job}}, nil
}

func (l darwinLayout) renderUpgradeDaemonPlist(old []byte) ([]byte, error) {
	args, err := plistDaemonArgs(old)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, errors.New("missing daemon arguments")
	}
	addr := darwinJobValue(args[1:], "addr")
	owner, err := protocol.ParseName(darwinJobValue(args[1:], "owner"))
	if err != nil {
		return nil, fmt.Errorf("invalid installed Owner: %w", err)
	}
	tlsDir, err := daemonTLSArg(args)
	if err != nil {
		return nil, err
	}
	exe := filepath.Join(l.releasePaths().root, "current", "agent-busd")
	// Use the installed mappings, not the login running the upgrade.
	l.login = ""
	next := l.daemonArgs(exe, addr, owner.String(), tlsDir)
	for _, user := range darwinJobValues(args[1:], "user") {
		if user == "" {
			return nil, errors.New("empty installed --user")
		}
		next = append(next, "--user", user)
	}
	return []byte(l.renderDaemonJob(next)), nil
}

func (ops darwinUpgradeOps) plistTarget(l darwinLayout, j upgradeJournal, change darwinPlistChange) (darwinPlistTarget, error) {
	if change.Label != l.label || change.Runner != nil {
		return darwinPlistTarget{}, fmt.Errorf("unknown managed launchd job %q", change.Label)
	}
	if l.self {
		return l.userUpgradePlist(l.plist), nil
	}
	return darwinSetupPlist(l.plist, ops.protectedParents), nil
}

func (l darwinLayout) userUpgradePlist(path string) darwinPlistTarget {
	return darwinPlistTarget{
		path:  path,
		read:  func() ([]byte, error) { return l.readUserSetupFile(path, darwinUpgradePlistLimit) },
		write: func(data []byte) error { return l.writeUserDaemonFile(path, data) },
	}
}

// Recovery may find either version at each path. Any third version means
// someone changed the job independently and must be resolved before editing it.
func (ops darwinUpgradeOps) checkPlists(l darwinLayout, j upgradeJournal, admit func(darwinPlistChange, []byte) bool) error {
	if len(j.MacPlists) == 0 {
		return ops.verifyDarwinUpgradeJob(l, j)
	}
	daemon := j.MacPlists[0]
	if daemon.Label != l.label || daemon.Runner != nil || !upgradeUnitMatches(j, daemon.Before) {
		return errors.New("invalid original daemon job in the recovery marker")
	}
	for _, change := range j.MacPlists {
		target, err := ops.plistTarget(l, j, change)
		if err != nil {
			return err
		}
		job, err := target.read()
		if err != nil {
			return fmt.Errorf("read %s: %w", target.path, err)
		}
		if !admit(change, job) {
			return fmt.Errorf("%s changed after the upgrade began", target.path)
		}
	}
	return nil
}

func darwinOriginalPlist(change darwinPlistChange, job []byte) bool {
	return bytes.Equal(job, change.Before)
}

func darwinKnownPlist(change darwinPlistChange, job []byte) bool {
	return darwinOriginalPlist(change, job) || bytes.Equal(job, change.After)
}

func (ops darwinUpgradeOps) publishPlists(l darwinLayout, j upgradeJournal, restore bool) error {
	changes := slices.Clone(j.MacPlists)
	if restore {
		// Restore the daemon last so an interrupted rollback can still run
		// the new daemon until its companion plists have been restored.
		slices.Reverse(changes)
	}
	for _, change := range changes {
		target, err := ops.plistTarget(l, j, change)
		if err != nil {
			return err
		}
		job, err := target.read()
		if err != nil {
			return fmt.Errorf("read %s: %w", target.path, err)
		}
		want := change.After
		if restore {
			want = change.Before
		}
		if bytes.Equal(job, want) {
			continue
		}
		if !darwinKnownPlist(change, job) {
			return fmt.Errorf("%s changed after the upgrade began", target.path)
		}
		if err := target.write(want); err != nil {
			return fmt.Errorf("publish %s: %w", target.path, err)
		}
	}
	return nil
}
