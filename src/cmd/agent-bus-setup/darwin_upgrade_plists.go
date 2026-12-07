package main

import (
	"bytes"
	"encoding/xml"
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

func (ops darwinUpgradeOps) plistChanges(l darwinLayout, j upgradeJournal, old []byte) ([]darwinPlistChange, error) {
	job, err := l.renderUpgradeDaemonPlist(old)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", l.plist, err)
	}
	changes := []darwinPlistChange{{Label: l.label, Before: old, After: job}}
	add := func(change darwinPlistChange, render func([]byte) ([]byte, error)) error {
		target, err := ops.plistTarget(l, j, change)
		if err != nil {
			return err
		}
		change.Before, err = target.read()
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", target.path, err)
		}
		change.After, err = render(change.Before)
		if err != nil {
			return fmt.Errorf("render %s: %w", target.path, err)
		}
		changes = append(changes, change)
		return nil
	}
	if l.self {
		for _, job := range l.selfJobs() {
			if err := add(darwinPlistChange{Label: job.label}, func(old []byte) ([]byte, error) {
				if err := checkDarwinPlistLabel(old, job.label); err != nil {
					return nil, err
				}
				return []byte(job.plist()), nil
			}); err != nil {
				return nil, err
			}
		}
		return changes, nil
	}
	if ops.faces != nil {
		for _, face := range ops.faces.faces {
			if err := add(darwinPlistChange{Label: face.label}, func(old []byte) ([]byte, error) {
				return ops.faces.renderUpgradeFace(l, j.OldRelease, face, old)
			}); err != nil {
				return nil, err
			}
		}
	}
	if ops.runnerAccounts != nil {
		users, err := ops.runnerAccounts()
		if err != nil {
			return nil, err
		}
		seen := make(map[int]bool)
		for _, who := range users {
			if seen[who.UID] {
				continue
			}
			seen[who.UID] = true
			if err := add(darwinPlistChange{Label: darwinRunnerLabel, Runner: &who}, func(old []byte) ([]byte, error) {
				if err := checkDarwinPlistLabel(old, darwinRunnerLabel); err != nil {
					return nil, err
				}
				runner, err := ops.runnerJob(who)
				if err != nil {
					return nil, err
				}
				return []byte(runner.plist(filepath.Join(l.releasePaths().bin, "agent-bus-setup"))), nil
			}); err != nil {
				return nil, err
			}
		}
	}
	return changes, nil
}

func checkDarwinPlistLabel(job []byte, want string) error {
	var plist struct {
		Dict darwinPlistEntry `xml:"dict"`
	}
	if err := xml.Unmarshal(job, &plist); err != nil {
		return err
	}
	label, err := darwinPlistEntryNamed(plist.Dict, "Label", "string")
	if err != nil {
		return err
	}
	if label.Text != want {
		return fmt.Errorf("expected launchd label %s, found %q", want, label.Text)
	}
	return nil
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
	if change.Runner != nil {
		if l.self || change.Label != darwinRunnerLabel || ops.runnerPlist == nil {
			return darwinPlistTarget{}, fmt.Errorf("invalid user-account runner job for %s", change.Runner.Login)
		}
		runner, err := ops.runnerJob(*change.Runner)
		if err != nil {
			return darwinPlistTarget{}, err
		}
		return ops.runnerPlist(l, j.NewRelease, runner)
	}
	if change.Label == l.label {
		if l.self {
			return l.userUpgradePlist(l.plist), nil
		}
		return darwinSetupPlist(l.plist, ops.protectedParents), nil
	}
	if l.self {
		for _, job := range l.selfJobs() {
			if change.Label == job.label {
				return l.userUpgradePlist(l.selfJobPath(job.label)), nil
			}
		}
	} else if face, ok := ops.upgradeFace(change.Label); ok {
		return darwinSetupPlist(ops.faces.plist(face), ops.protectedParents), nil
	}
	return darwinPlistTarget{}, fmt.Errorf("unknown managed launchd job %q", change.Label)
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
	seen := make(map[string]bool)
	var size int
	for _, change := range j.MacPlists {
		if len(change.Before) == 0 || len(change.After) == 0 ||
			len(change.Before) > darwinUpgradePlistLimit || len(change.After) > darwinUpgradePlistLimit {
			return fmt.Errorf("invalid plist length for %s", change.Label)
		}
		size += len(change.Before) + len(change.After)
		if size > darwinUpgradeJournalLimit/2 {
			return errors.New("the managed plists exceed the upgrade recovery limit")
		}
		target, err := ops.plistTarget(l, j, change)
		if err != nil {
			return err
		}
		if seen[target.path] {
			return fmt.Errorf("duplicate recovery entry for %s", target.path)
		}
		seen[target.path] = true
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
