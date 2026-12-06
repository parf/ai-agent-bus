package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/backup"
	"github.com/parf/ai-agent-bus/internal/jsonshape"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/tlsdir"
	"golang.org/x/sys/unix"
)

const (
	upgradeJournalName       = "upgrade.json"
	linuxStateBeforeSelector = "state-before-selector"
)

type upgradeJournal struct {
	OldRelease string              `json:"old_release"`
	NewRelease string              `json:"new_release"`
	Backup     string              `json:"backup,omitempty"`
	UnitSHA256 string              `json:"unit_sha256"`
	MacRunners []darwinUpgradeUser `json:"mac_runners,omitempty"`
	// MacLoggedOut are the users with no login session when the upgrade
	// began: their runners were not loaded, and rollback never starts them.
	MacLoggedOut []darwinUpgradeUser `json:"mac_logged_out,omitempty"`
	LinuxOrder   string              `json:"linux_order,omitempty"`
}

func upgradeBundle(b checkedBundle) error {
	if err := checkLinuxUpgradePaths(unitPath); err != nil {
		return err
	}
	if err := refusePendingLinuxUpgrade(); err != nil {
		return err
	}
	oldID, old, unit, addr, err := upgradePreflightWith(unitPath, b.releaseID, func(id string) (checkedBundle, error) {
		return validateLinuxRollbackRelease(id, "/")
	})
	if err != nil {
		return err
	}
	lock, err := openLinuxUpgradeLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := refusePendingLinuxUpgrade(); err != nil {
		return err
	}
	if current, err := currentReleaseID(); err != nil || current != oldID {
		return fmt.Errorf("current release changed during preflight; retry setup")
	}
	state, err := hostLinuxUpgradeState()
	if err != nil {
		return err
	}
	if err := state.preflight(exchangeDarwinEntries); err != nil {
		return err
	}
	node := tlsChoice{dir: tlsdir.Installed()}
	if err := node.keepFromJob(unitPath, unit, unitDaemonArgs); err != nil {
		return err
	}
	if err := node.check(); err != nil {
		return err
	}
	if node.dir != tlsdir.Dir {
		if err := node.checkDaemonAccess(svcAccount); err != nil {
			return err
		}
	}
	askHost, err := newSetupInstallHost(os.Geteuid(), user.Lookup, os.Getenv("PATH"))
	if err != nil {
		return err
	}
	if err := askHost.prepareLinux(linuxUpgrade, "", systemLinuxPrereqs(), bufio.NewReader(os.Stdin), linuxPrereqInteractive(os.Stdin, os.Stdout)); err != nil {
		return fmt.Errorf("upgrade %w", err)
	}
	if err := node.repairExisting(svcAccount); err != nil {
		return fmt.Errorf("TLS directory permissions: %w", err)
	}
	if err := state.checkRecordBackupPaths(); err != nil {
		return err
	}
	if err := recordBackupDirectory(); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if _, err := stageBundle(b); err != nil {
		return fmt.Errorf("stage release: %w", err)
	}
	if _, err := validateLinuxRollbackRelease(b.releaseID, "/"); err != nil {
		return fmt.Errorf("unsafe staged release: %w", err)
	}
	if err := installCommandLinks(); err != nil {
		return err
	}
	if err := enoughBackupSpace(svcHome, stateRoot); err != nil {
		return err
	}
	j := upgradeJournal{
		OldRelease: oldID, NewRelease: b.releaseID, UnitSHA256: bytesSHA256(unit),
		LinuxOrder: linuxStateBeforeSelector,
	}
	if err := writeUpgradeJournal(j); err != nil {
		return err
	}
	if err := run("systemctl", "stop", "agent-busd"); err != nil {
		if startErr := startDaemon(); startErr == nil {
			_ = os.Remove(upgradeJournalPath())
			return fmt.Errorf("stop old release: %w; old release is serving", err)
		} else {
			return fmt.Errorf("stop old release: %w; restart also failed: %v; recovery marker retained", err, startErr)
		}
	}
	backup := filepath.Join(state.backups, fmt.Sprintf("%s-%d-%s", time.Now().UTC().Format("20060102T150405Z"), os.Getpid(), oldID))
	if err := state.copyTreeAtomic(backup); err != nil {
		if startErr := startDaemon(); startErr == nil {
			_ = os.Remove(upgradeJournalPath())
			return fmt.Errorf("back up stopped daemon state: %w; old release is serving", err)
		} else {
			return fmt.Errorf("back up stopped daemon state: %w; restart also failed: %v; recovery marker retained", err, startErr)
		}
	}
	j.Backup = backup
	if err := writeUpgradeJournal(j); err != nil {
		if startErr := startDaemon(); startErr == nil {
			_ = os.Remove(upgradeJournalPath())
		}
		return err
	}
	if _, err := selectBundle(b.releaseID); err != nil {
		return rollbackUpgrade(j, addr, fmt.Errorf("select new release: %w", err))
	}
	if err := startDaemon(); err != nil {
		return rollbackUpgrade(j, addr, fmt.Errorf("start new release: %w", err))
	}
	identity, err := waitNodeIdentity(addr, b.releaseIDVersion(), "", 10*time.Second)
	if err != nil {
		return rollbackUpgrade(j, addr, fmt.Errorf("verify new release: %w", err))
	}
	if err := waitRunningRelease(b.releaseID, 10*time.Second); err != nil {
		return rollbackUpgrade(j, addr, fmt.Errorf("verify running release: %w", err))
	}
	// The web face is its own unit; it follows the release it links to.
	// The node keeps its TLS through an upgrade: the web face follows what
	// the daemon has (docs/07-setup.md#tls).
	web := filepath.Join(installRoot, "current", "web")
	faceErr := installWeb(web, node.enabled(), node.dir)
	if faceErr != nil {
		fmt.Fprintf(os.Stderr, "web: %v; the daemon upgraded and serves without it\n", faceErr)
		faceErr = fmt.Errorf("the Web Face is unavailable: %w", faceErr)
	} else if faceErr = installAdminMCP(web); faceErr != nil {
		fmt.Fprintf(os.Stderr, "admin MCP: %v; the daemon upgraded and serves without it\n", faceErr)
		faceErr = fmt.Errorf("the admin MCP is unavailable: %w", faceErr)
	}
	unitAfter, err := os.ReadFile(unitPath)
	if err != nil || bytesSHA256(unitAfter) != j.UnitSHA256 {
		if err == nil {
			err = fmt.Errorf("unit changed during upgrade")
		}
		return rollbackUpgrade(j, addr, fmt.Errorf("verify operator configuration: %w", err))
	}
	if err := os.Remove(upgradeJournalPath()); err != nil {
		return fmt.Errorf("upgrade succeeded but the recovery marker remains: %w", err)
	}
	if err := syncDir(installRoot); err != nil {
		return err
	}
	fmt.Printf("upgraded agent-bus from %s to %s; state backup: %s\n", old.releaseIDVersion(), b.releaseIDVersion(), backup)
	linuxUpgradeFinish{
		restartRunners: restartSystemRunners,
		refreshUsers:   refreshUserRunners,
		prune:          systemReleasePaths().pruneReleases,
	}.run(b.releaseID, os.Stdout, os.Stderr)
	// The node's durable Owner, as at install: the installer's own runner is
	// started only when the installer is that Owner.
	reportAskAI(os.Stdout, setupNodeAskAI(identity.Owner, askHost, faceErr, false, false))
	return nil
}

func refusePendingLinuxUpgrade() error {
	if _, err := os.Lstat(upgradeJournalPath()); err == nil {
		return fmt.Errorf("an interrupted upgrade is recorded; run agent-bus-setup --recover first")
	} else if !os.IsNotExist(err) {
		return err
	}
	return nil
}

func decodeUpgradeJournal(data []byte) (upgradeJournal, error) {
	var j upgradeJournal
	if err := jsonshape.Decode(bytes.NewReader(data), &j); err != nil {
		return j, fmt.Errorf("invalid upgrade recovery marker: %w", err)
	}
	if j.OldRelease == "" || j.NewRelease == "" || j.UnitSHA256 == "" {
		return j, fmt.Errorf("invalid upgrade recovery marker: release and unit fields are required")
	}
	return j, nil
}

func decodeLinuxUpgradeJournal(data []byte, path string) (upgradeJournal, error) {
	j, err := decodeUpgradeJournal(data)
	if err != nil {
		return j, err
	}
	if j.LinuxOrder != linuxStateBeforeSelector {
		return j, fmt.Errorf("refusing Linux recovery: %s has a missing or unknown state ordering marker. "+
			"To recover by hand under administrator supervision, keep the journal and state and verify the recorded "+
			"snapshot and matching release offline before starting the daemon", path)
	}
	return j, nil
}

func recoverUpgrade(unitFile string) error {
	lock, err := openLinuxUpgradeLock()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := checkLinuxUpgradePaths(unitFile); err != nil {
		return err
	}
	if err := checkLinuxUpgradeFilePath(upgradeJournalPath(), "/", 0, true); err != nil {
		return err
	}
	return recoverUpgradeWith(unitFile, performRollback)
}

func recoverUpgradeWith(unitFile string, rollback func(upgradeJournal, string) error) error {
	b, err := os.ReadFile(upgradeJournalPath())
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no interrupted upgrade is recorded")
		}
		return err
	}
	j, err := decodeLinuxUpgradeJournal(b, upgradeJournalPath())
	if err != nil {
		return err
	}
	unit, err := os.ReadFile(unitFile)
	if err != nil {
		return err
	}
	if !upgradeUnitMatches(j, unit) {
		return fmt.Errorf("refusing recovery: %s changed after the upgrade began", unitFile)
	}
	addr, err := unitAddress(unit)
	if err != nil {
		return err
	}
	if err := rollback(j, addr); err != nil {
		return err
	}
	fmt.Printf("recovered interrupted upgrade; restored agent-bus %s with its consistent state\n", releaseVersion(j.OldRelease))
	return nil
}

// upgradePreflight checks, before any effect, that the installed release can
// be upgraded to the incoming one and rolled back to.
func upgradePreflight(unitFile, incoming string) (string, checkedBundle, []byte, string, error) {
	return upgradePreflightWith(unitFile, incoming, validateRollbackRelease)
}

func upgradePreflightWith(unitFile, incoming string, validate func(string) (checkedBundle, error)) (string, checkedBundle, []byte, string, error) {
	oldID, old, err := upgradeReleasePreflightWith(incoming, validate)
	if err != nil {
		return "", checkedBundle{}, nil, "", err
	}
	unit, err := os.ReadFile(unitFile)
	if err != nil {
		return "", checkedBundle{}, nil, "", fmt.Errorf("read installed unit: %w", err)
	}
	wantExec := "ExecStart=" + filepath.Join(installRoot, "current", "agent-busd") + " "
	if !strings.Contains(string(unit), wantExec) {
		return "", checkedBundle{}, nil, "", fmt.Errorf("refusing upgrade: %s does not start the managed current release", unitFile)
	}
	addr, err := unitAddress(unit)
	if err != nil {
		return "", checkedBundle{}, nil, "", err
	}
	if err := run("systemctl", "is-active", "--quiet", "agent-busd"); err != nil {
		return "", checkedBundle{}, nil, "", fmt.Errorf("refusing upgrade: agent-busd is not active: %w", err)
	}
	return oldID, old, unit, addr, nil
}

func upgradeReleasePreflight(incoming string) (string, checkedBundle, error) {
	return upgradeReleasePreflightWith(incoming, validateRollbackRelease)
}

func upgradeReleasePreflightWith(incoming string, validate func(string) (checkedBundle, error)) (string, checkedBundle, error) {
	return systemReleasePaths().upgradePreflight(incoming, validate)
}

func (p releasePaths) upgradePreflight(incoming string, validate func(string) (checkedBundle, error)) (string, checkedBundle, error) {
	oldID, err := p.currentReleaseID()
	if err != nil {
		return "", checkedBundle{}, fmt.Errorf("read current release: %w", err)
	}
	if err := refuseOlderRelease(oldID, incoming); err != nil {
		return "", checkedBundle{}, err
	}
	old, err := validate(oldID)
	if err != nil {
		return "", checkedBundle{}, fmt.Errorf("current release is not a valid rollback target: %w", err)
	}
	if err := p.preflightCommandLinks(); err != nil {
		return "", checkedBundle{}, err
	}
	if oldID == incoming {
		return "", checkedBundle{}, fmt.Errorf("release %s is already current; use setup without --upgrade to repair it", oldID)
	}
	return oldID, old, nil
}

// refuseOlderRelease refuses an upgrade to a version below the installed one:
// the older daemon would open state the newer one has written. The way back
// is the rollback, which restores the state its release wrote. The same
// version from another build is another release, and is not refused here.
func refuseOlderRelease(installed, incoming string) error {
	have, err := versionNumbers(releaseVersion(installed))
	if err != nil {
		return fmt.Errorf("refusing upgrade: installed release %s: %w", installed, err)
	}
	want, err := versionNumbers(releaseVersion(incoming))
	if err != nil {
		return fmt.Errorf("refusing upgrade: this bundle %s: %w", incoming, err)
	}
	for i := range have {
		if want[i] != have[i] {
			if want[i] < have[i] {
				return fmt.Errorf("refusing upgrade: this bundle is %s, older than the installed %s; --upgrade never moves a node back",
					releaseVersion(incoming), releaseVersion(installed))
			}
			break
		}
	}
	return nil
}

// versionNumbers reads MAJOR.MINOR.PATCH, the only form a release carries.
func versionNumbers(v string) ([3]uint64, error) {
	var n [3]uint64
	parts := strings.Split(v, ".")
	if len(parts) != len(n) {
		return n, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", v)
	}
	for i, p := range parts {
		x, err := strconv.ParseUint(p, 10, 32)
		if err != nil || strconv.FormatUint(x, 10) != p {
			return n, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", v)
		}
		n[i] = x
	}
	return n, nil
}

func rollbackUpgrade(j upgradeJournal, addr string, cause error) error {
	if err := performRollback(j, addr); err != nil {
		return fmt.Errorf("%v; rollback failed: %w; run agent-bus-setup --recover", cause, err)
	}
	return fmt.Errorf("%v; rolled back to %s with its consistent state", cause, releaseVersion(j.OldRelease))
}

// Both preflight and recovery bind the installed directory to its manifest.
func validateRollbackRelease(id string) (checkedBundle, error) {
	return systemReleasePaths().validateRollbackRelease(id)
}

func (p releasePaths) validateRollbackRelease(id string) (checkedBundle, error) {
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return checkedBundle{}, fmt.Errorf("invalid rollback release name")
	}
	releases := filepath.Join(p.root, "releases")
	path := filepath.Join(releases, id)
	if err := p.check(releases, path); err != nil {
		return checkedBundle{}, err
	}
	for _, dir := range []string{releases, path} {
		info, err := os.Lstat(dir)
		if err != nil {
			return checkedBundle{}, err
		}
		if !info.IsDir() {
			return checkedBundle{}, fmt.Errorf("rollback target path %s is not a directory", dir)
		}
	}
	bundle, err := validateBundle(path, "", true)
	if err != nil {
		return checkedBundle{}, err
	}
	if bundle.releaseID != id {
		return checkedBundle{}, fmt.Errorf("rollback target name %s does not match its manifest %s", id, bundle.releaseID)
	}
	return bundle, nil
}

func performRollback(j upgradeJournal, addr string) error {
	if _, err := validateLinuxRollbackRelease(j.OldRelease, "/"); err != nil {
		return fmt.Errorf("invalid rollback target: %w", err)
	}
	state, err := hostLinuxUpgradeState()
	if err != nil {
		return err
	}
	current, err := currentReleaseID()
	if err != nil {
		return err
	}
	restore, err := linuxRollbackNeedsRestore(j, current)
	if err != nil {
		return err
	}
	if restore {
		if err := state.checkRollbackBackup(j.Backup); err != nil {
			return err
		}
		if err := state.probeExchange(exchangeDarwinEntries); err != nil {
			return fmt.Errorf("refusing recovery before stopping the daemon: %w", err)
		}
	}
	if err := run("systemctl", "stop", "agent-busd"); err != nil {
		return fmt.Errorf("could not stop agent-busd for recovery: %w", err)
	}
	if err := rollbackLinuxState(j, current, state, exchangeDarwinEntries, selectBundle); err != nil {
		return err
	}
	if err := startDaemon(); err != nil {
		return fmt.Errorf("could not start %s: %w", j.OldRelease, err)
	}
	if err := waitIdentity(addr, releaseVersion(j.OldRelease), 10*time.Second); err != nil {
		return fmt.Errorf("rollback start was not healthy: %w", err)
	}
	if err := waitRunningRelease(j.OldRelease, 10*time.Second); err != nil {
		return fmt.Errorf("rollback processes are inconsistent: %w", err)
	}
	if err := os.Remove(upgradeJournalPath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("rollback succeeded but its recovery marker remains: %w", err)
	}
	_ = syncDir(installRoot)
	return nil
}

func linuxRollbackNeedsRestore(j upgradeJournal, current string) (bool, error) {
	switch current {
	case j.OldRelease:
		// The old release was never switched away from, or recovery already
		// selected it after syncing its snapshot. Keep writes it made since.
		return false, nil
	case j.NewRelease:
		if j.Backup == "" {
			return false, fmt.Errorf("refusing recovery: no snapshot is recorded for %s", current)
		}
		return true, nil
	default:
		return false, fmt.Errorf("refusing recovery: current release %s is outside the recorded upgrade", current)
	}
}

func rollbackLinuxState(j upgradeJournal, current string, state linuxUpgradeState, exchange linuxStateExchange, selectRelease func(string) (string, error)) error {
	restore, err := linuxRollbackNeedsRestore(j, current)
	if err != nil || !restore {
		return err
	}
	// The new code can open the restored old snapshot, just as on its first
	// boot after upgrade. The old code must never see the new state.
	if err := state.restoreTreeAtomic(j.Backup, exchange); err != nil {
		return fmt.Errorf("could not restore state: %w", err)
	}
	if _, err := selectRelease(j.OldRelease); err != nil {
		return fmt.Errorf("could not select %s: %w", j.OldRelease, err)
	}
	return nil
}

func upgradeUnitMatches(j upgradeJournal, unit []byte) bool {
	return bytesSHA256(unit) == j.UnitSHA256
}

func startDaemon() error {
	// A start-broken candidate may exhaust systemd's burst limit before the
	// health deadline. Rollback is the recovery path and must not inherit the
	// failed candidate's limiter state.
	if err := run("systemctl", "reset-failed", "agent-busd"); err != nil {
		return err
	}
	return run("systemctl", "start", "agent-busd")
}

func (b checkedBundle) releaseIDVersion() string { return releaseVersion(b.releaseID) }

func releaseVersion(releaseID string) string {
	if i := strings.LastIndexByte(releaseID, '-'); i >= 0 {
		return releaseID[:i]
	}
	return releaseID
}

func unitAddress(unit []byte) (string, error) {
	for _, line := range strings.Split(string(unit), "\n") {
		if !strings.HasPrefix(line, "ExecStart=") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "ExecStart="))
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "--addr" {
				return fields[i+1], nil
			}
		}
	}
	return "", fmt.Errorf("refusing upgrade: %s has no explicit daemon --addr", unitPath)
}

func waitIdentity(addr, wantVersion string, timeout time.Duration) error {
	_, err := waitNodeIdentity(addr, wantVersion, "", timeout)
	return err
}

// waitNodeIdentity waits until the daemon at addr reports wantVersion and,
// when one is given, wantBuild as its build_info, and returns what it said.
func waitNodeIdentity(addr, wantVersion, wantBuild string, timeout time.Duration) (protocol.NodeIdentity, error) {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	var last error
	for time.Now().Before(deadline) {
		resp, err := client.Get("http://" + addr + "/identity")
		if err == nil {
			var got protocol.NodeIdentity
			err = json.NewDecoder(resp.Body).Decode(&got)
			_ = resp.Body.Close()
			if err == nil && resp.StatusCode == http.StatusOK && got.Version == wantVersion && (wantBuild == "" || got.Build == wantBuild) {
				return got, nil
			}
			if err == nil {
				err = fmt.Errorf("identity reports %q (%s), want %q (%s)", got.Version, got.Build, wantVersion, wantBuild)
			}
		}
		last = err
		time.Sleep(100 * time.Millisecond)
	}
	return protocol.NodeIdentity{}, fmt.Errorf("identity at %s was not healthy: %w", addr, last)
}

func waitRunningRelease(releaseID string, timeout time.Duration) error {
	wantRoot := filepath.Join(installRoot, "releases", releaseID)
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		mainPID, err := commandOutput("systemctl", "show", "agent-busd", "-p", "MainPID", "--value")
		if err == nil && strings.TrimSpace(mainPID) != "0" {
			cgroup, cgErr := commandOutput("systemctl", "show", "agent-busd", "-p", "ControlGroup", "--value")
			if cgErr == nil {
				pids, readErr := cgroupPIDs(filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(strings.TrimSpace(cgroup), "/")))
				if readErr == nil {
					daemons := 0
					wrong := ""
					for _, pid := range pids {
						exe, linkErr := os.Readlink(filepath.Join("/proc", pid, "exe"))
						if linkErr != nil {
							continue
						}
						switch filepath.Base(exe) {
						case "agent-busd":
							daemons++
							if exe != filepath.Join(wantRoot, "agent-busd") {
								wrong = exe
							}
						}
					}
					if wrong == "" && daemons >= 2 {
						return nil
					}
					last = fmt.Errorf("release processes: daemons=%d wrong=%q", daemons, wrong)
				} else {
					last = readErr
				}
			} else {
				last = cgErr
			}
		} else {
			last = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("unit did not run only %s components: %w", releaseVersion(releaseID), last)
}

func cgroupPIDs(root string) ([]string, error) {
	seen := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() != "cgroup.procs" {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, pid := range strings.Fields(string(b)) {
			seen[pid] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(seen))
	for pid := range seen {
		out = append(out, pid)
	}
	return out, nil
}

func commandOutput(name string, args ...string) (string, error) {
	cmd := systemCommand(name, args...)
	b, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func upgradeJournalPath() string { return systemReleasePaths().upgradeJournalPath() }

func (p releasePaths) upgradeJournalPath() string { return filepath.Join(p.root, upgradeJournalName) }

func writeUpgradeJournal(j upgradeJournal) error {
	return systemReleasePaths().writeUpgradeJournal(j)
}

func (p releasePaths) writeUpgradeJournal(j upgradeJournal) error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	journal := p.upgradeJournalPath()
	if err := p.check(p.root, journal); err != nil {
		return err
	}
	if err := os.MkdirAll(p.root, 0o755); err != nil {
		return err
	}
	tmp := journal + fmt.Sprintf(".tmp-%d", os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, journal); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(p.root)
}

func bytesSHA256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func enoughBackupSpace(source, destinationRoot string) error {
	need, err := treeBytes(source)
	if err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(destinationRoot, &fs); err != nil {
		return err
	}
	available := uint64(fs.Bavail) * uint64(fs.Bsize)
	// Keep room for the backup and a second copy used by atomic recovery.
	if available < uint64(need)*2 {
		return fmt.Errorf("not enough free space for upgrade recovery: need %d bytes, have %d", need*2, available)
	}
	return nil
}

func treeBytes(root string) (int64, error) {
	var total int64
	err := filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// Linux upgrade state has a private, setup-owned staging parent. The live
// home and each saved home belong to the daemon, but their checked parents
// own the directory entries. Never follow a link into or within these trees.
type linuxUpgradeState struct {
	top, home, backups  string
	setupUID, daemonUID uint32
	mountID             func(*os.File) (string, error)
}

func hostLinuxUpgradeState() (linuxUpgradeState, error) {
	account, err := user.Lookup(svcAccount)
	if err != nil {
		return linuxUpgradeState{}, fmt.Errorf("look up daemon account %s: %w", svcAccount, err)
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil || uid == 0 {
		return linuxUpgradeState{}, fmt.Errorf("invalid uid for daemon account %s", svcAccount)
	}
	return linuxUpgradeState{
		top: "/", home: svcHome, backups: filepath.Join(stateRoot, "backups"),
		daemonUID: uint32(uid), mountID: linuxMountID,
	}, nil
}

func openLinuxUpgradeAt(parent *os.File, name string, flags int, mode uint32) (*os.File, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return nil, fmt.Errorf("invalid Linux upgrade entry %q", name)
	}
	path := filepath.Join(parent.Name(), name)
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openLinuxUpgradeLock() (*os.File, error) {
	dir, err := openLinuxUpgradeDirectory("/", installRoot, 0)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	const flags = unix.O_NONBLOCK | unix.O_RDONLY
	lock, err := openLinuxUpgradeAt(dir, "upgrade.lock", flags|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err == nil {
		if err := lock.Chmod(0o600); err != nil {
			lock.Close()
			return nil, err
		}
	} else if errors.Is(err, os.ErrExist) {
		lock, err = openLinuxUpgradeAt(dir, "upgrade.lock", flags, 0)
	}
	if err != nil {
		return nil, err
	}
	if err := checkLinuxUpgradeFile(lock, 0, 0o077); err != nil {
		lock.Close()
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("cannot lock Linux upgrade or recovery at %s: %w", installRoot, err)
	}
	return lock, nil
}

func checkLinuxUpgradeFile(file *os.File, owner uint32, forbid os.FileMode) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != owner || st.Nlink != 1 || !info.Mode().IsRegular() || info.Mode().Perm()&forbid != 0 {
		return fmt.Errorf("%s must be a protected regular file owned by uid %d", file.Name(), owner)
	}
	return nil
}

func checkLinuxUpgradePaths(unitFile string) error {
	for _, path := range []string{installRoot, installBin, filepath.Join(installRoot, "releases"), stateRoot} {
		dir, err := openLinuxUpgradeDirectory("/", path, 0)
		if err != nil {
			return err
		}
		dir.Close()
	}
	return checkLinuxUpgradeFilePath(unitFile, "/", 0, false)
}

func checkLinuxUpgradeFilePath(path, top string, uid uint32, missingOK bool) error {
	dir, err := openLinuxUpgradeDirectory(top, filepath.Dir(path), uid)
	if err != nil {
		if missingOK && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.Close()
	file, err := openLinuxUpgradeAt(dir, filepath.Base(path), unix.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		if missingOK && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer file.Close()
	return checkLinuxUpgradeFile(file, uid, 0o022)
}

func validateLinuxRollbackRelease(id, top string) (checkedBundle, error) {
	// Validate the component before constructing a path. The shared
	// validator then binds the protected tree to the release manifest.
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return checkedBundle{}, fmt.Errorf("invalid rollback release name")
	}
	root := filepath.Join(installRoot, "releases", id)
	parents, err := openLinuxUpgradeDirectory(top, root, uint32(os.Geteuid()))
	if err != nil {
		return checkedBundle{}, err
	}
	defer parents.Close()
	bundle, err := validateRollbackRelease(id)
	if err != nil {
		return checkedBundle{}, err
	}
	for _, name := range []string{"agent-busd", "MANIFEST.sha256"} {
		file, err := openLinuxUpgradeAt(parents, name, unix.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			return checkedBundle{}, err
		}
		err = checkLinuxUpgradeFile(file, uint32(os.Geteuid()), 0o022)
		file.Close()
		if err != nil {
			return checkedBundle{}, err
		}
	}
	return bundle, nil
}

func (s linuxUpgradeState) checkRecordBackupPaths() error {
	parent, err := openLinuxUpgradeDirectory(s.top, filepath.Dir(backup.DefaultDirectory), s.setupUID)
	if err != nil {
		return err
	}
	defer parent.Close()
	records, err := s.openHome(parent, filepath.Base(backup.DefaultDirectory))
	if err == nil {
		records.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dropIn := filepath.Join(filepath.Dir(unitPath), "agent-busd.service.d", "record-backups.conf")
	return checkLinuxUpgradeFilePath(dropIn, s.top, s.setupUID, true)
}

func checkLinuxUpgradeDirectory(dir *os.File, owner uint32, forbid os.FileMode) error {
	info, err := dir.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || st.Uid != owner || info.Mode().Perm()&forbid != 0 {
		return fmt.Errorf("unsafe upgrade directory %s: require uid %d and no %04o permissions", dir.Name(), owner, forbid)
	}
	return nil
}

// POSIX ACL entries other than the owner are bounded by the mask reflected
// in the group mode bits. A writable group mask is refused even if no entry
// currently uses it.
func openLinuxUpgradeDirectory(top, path string, owner uint32) (*os.File, error) {
	rel, err := filepath.Rel(top, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return nil, fmt.Errorf("upgrade directory %s is outside %s", path, top)
	}
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW
	dir, err := os.OpenFile(top, flags, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for _, name := range parts {
		if err := checkLinuxUpgradeDirectory(dir, owner, 0o022); err != nil {
			dir.Close()
			return nil, err
		}
		if name == "." {
			return dir, nil
		}
		next, err := openLinuxUpgradeAt(dir, name, flags, 0)
		dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	if err := checkLinuxUpgradeDirectory(dir, owner, 0o022); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func (s linuxUpgradeState) openHome(parent *os.File, name string) (*os.File, error) {
	home, err := openLinuxUpgradeAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	if err := checkLinuxUpgradeDirectory(home, s.daemonUID, 0o077); err != nil {
		home.Close()
		return nil, err
	}
	return home, nil
}

func (s linuxUpgradeState) openBackups(create bool) (*os.File, error) {
	parent, err := openLinuxUpgradeDirectory(s.top, filepath.Dir(s.backups), s.setupUID)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := filepath.Base(s.backups)
	if create {
		if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create upgrade backups %s: %w", s.backups, err)
		}
	}
	dir, err := openLinuxUpgradeAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	if err := checkLinuxUpgradeDirectory(dir, s.setupUID, 0o077); err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func newLinuxStateStage(parent *os.File, owner uint32) (*os.File, error) {
	name := ".agent-bus-state-" + rand.Text()
	if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
		return nil, fmt.Errorf("create upgrade stage under %s: %w", parent.Name(), err)
	}
	dir, err := openLinuxUpgradeAt(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		_ = unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		return nil, err
	}
	if err := checkLinuxUpgradeDirectory(dir, owner, 0o077); err != nil {
		dir.Close()
		_ = unix.Unlinkat(int(parent.Fd()), name, unix.AT_REMOVEDIR)
		return nil, err
	}
	return dir, nil
}

func removeLinuxStateStage(stage, parent *os.File, mountID func(*os.File) (string, error)) error {
	defer stage.Close()
	checkMount, err := linuxMountGuard(parent, mountID)
	if err == nil {
		err = walkLinuxStateMounts(stage, checkMount, true)
	}
	if err == nil {
		err = unix.Unlinkat(int(parent.Fd()), filepath.Base(stage.Name()), unix.AT_REMOVEDIR)
	}
	if err != nil {
		return fmt.Errorf("kept upgrade stage %s: %w", stage.Name(), err)
	}
	return nil
}

type linuxStateExchange func(from int, stage string, to int, home string) error

func exchangeLinuxState(exchange linuxStateExchange, from *os.File, stage string, to *os.File, home string) error {
	if err := exchange(int(from.Fd()), stage, int(to.Fd()), home); err != nil {
		if errors.Is(err, unix.EXDEV) || errors.Is(err, unix.EINVAL) ||
			errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) {
			return fmt.Errorf("filesystem at %s does not support atomic daemon state exchange (RENAME_EXCHANGE): %w", to.Name(), err)
		}
		return fmt.Errorf("atomically exchange daemon state at %s: %w", to.Name(), err)
	}
	return nil
}

func linuxMountID(dir *os.File) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", dir.Fd()))
	if err != nil {
		return "", fmt.Errorf("check filesystem at %s: %w", dir.Name(), err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if id, ok := strings.CutPrefix(line, "mnt_id:"); ok && strings.TrimSpace(id) != "" {
			return strings.TrimSpace(id), nil
		}
	}
	return "", fmt.Errorf("no mount ID for %s", dir.Name())
}

func linuxMountGuard(parent *os.File, mountID func(*os.File) (string, error)) (func(*os.File) error, error) {
	want, err := mountID(parent)
	if err != nil {
		return nil, fmt.Errorf("verify mount ID for %s: %w", parent.Name(), err)
	}
	return func(file *os.File) error {
		got, err := mountID(file)
		if err != nil {
			return fmt.Errorf("verify mount ID for %s: %w", file.Name(), err)
		}
		if got != want {
			return fmt.Errorf("%s is on a separate mount from %s", file.Name(), parent.Name())
		}
		return nil
	}, nil
}

// Inspect the same descriptor we will traverse. A bind mount can have the
// same device number as its parent, so device comparisons alone are unsafe.
func walkLinuxStateMounts(dir *os.File, checkMount func(*os.File) error, remove bool) error {
	if err := checkMount(dir); err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		flags := unix.O_RDONLY | unix.O_NONBLOCK
		if entry.IsDir() {
			flags |= unix.O_DIRECTORY
		}
		if entry.IsDir() || entry.Type().IsRegular() {
			child, err := openLinuxUpgradeAt(dir, name, flags, 0)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if entry.IsDir() {
				err = walkLinuxStateMounts(child, checkMount, remove)
			} else {
				err = checkMount(child)
			}
			child.Close()
			if err != nil {
				return err
			}
		}
		if remove {
			flags := 0
			if entry.IsDir() {
				flags = unix.AT_REMOVEDIR
			}
			if err := unix.Unlinkat(int(dir.Fd()), name, flags); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", filepath.Join(dir.Name(), name), err)
			}
		}
	}
	return nil
}

func (s linuxUpgradeState) checkHomeMount(parent *os.File) error {
	home, err := s.openHome(parent, filepath.Base(s.home))
	if err != nil {
		return err
	}
	defer home.Close()
	checkMount, err := linuxMountGuard(parent, s.mountID)
	if err != nil {
		return err
	}
	if err := walkLinuxStateMounts(home, checkMount, false); err != nil {
		return fmt.Errorf("cannot atomically exchange daemon state: %w", err)
	}
	return nil
}

func (s linuxUpgradeState) preflight(exchange linuxStateExchange) error {
	if backups, err := s.openBackups(false); err == nil {
		backups.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := s.probeExchange(exchange); err != nil {
		return fmt.Errorf("refusing upgrade before stopping the daemon: %w", err)
	}
	return nil
}

func (s linuxUpgradeState) probeExchange(exchange linuxStateExchange) (result error) {
	parent, err := openLinuxUpgradeDirectory(s.top, filepath.Dir(s.home), s.setupUID)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := s.checkHomeMount(parent); err != nil {
		return err
	}
	from, err := newLinuxStateStage(parent, s.setupUID)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, removeLinuxStateStage(from, parent, s.mountID)) }()
	to, err := newLinuxStateStage(parent, s.setupUID)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, removeLinuxStateStage(to, parent, s.mountID)) }()
	for _, dir := range []*os.File{from, to} {
		if err := unix.Mkdirat(int(dir.Fd()), "home", 0o700); err != nil {
			return fmt.Errorf("prepare atomic exchange probe in %s: %w", dir.Name(), err)
		}
	}
	return exchangeLinuxState(exchange, from, "home", to, "home")
}

func (s linuxUpgradeState) copyTreeAtomic(destination string) (result error) {
	if filepath.Dir(destination) != s.backups {
		return fmt.Errorf("upgrade snapshot %s is outside %s", destination, s.backups)
	}
	srcParent, err := openLinuxUpgradeDirectory(s.top, filepath.Dir(s.home), s.setupUID)
	if err != nil {
		return err
	}
	defer srcParent.Close()
	source, err := s.openHome(srcParent, filepath.Base(s.home))
	if err != nil {
		return err
	}
	defer source.Close()
	checkMount, err := linuxMountGuard(srcParent, s.mountID)
	if err != nil {
		return err
	}
	parent, err := s.openBackups(true)
	if err != nil {
		return err
	}
	defer parent.Close()
	stage, err := newLinuxStateStage(parent, s.setupUID)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, removeLinuxStateStage(stage, parent, s.mountID)) }()
	if err := copyTree(source, stage, checkMount, finishLinuxStateCopy); err != nil {
		return err
	}
	if err := renameNoReplace(int(stage.Fd()), "home", int(parent.Fd()), filepath.Base(destination)); err != nil {
		return fmt.Errorf("publish upgrade snapshot %s: %w", destination, err)
	}
	return errors.Join(stage.Sync(), parent.Sync())
}

func (s linuxUpgradeState) checkRollbackBackup(path string) error {
	if filepath.Dir(path) != s.backups {
		return fmt.Errorf("upgrade snapshot %s is outside %s", path, s.backups)
	}
	backups, err := s.openBackups(false)
	if err != nil {
		return err
	}
	defer backups.Close()
	home, err := s.openHome(backups, filepath.Base(path))
	if err != nil {
		return err
	}
	return home.Close()
}

func (s linuxUpgradeState) restoreTreeAtomic(backup string, exchange linuxStateExchange) (result error) {
	if filepath.Dir(backup) != s.backups {
		return fmt.Errorf("upgrade snapshot %s is outside %s", backup, s.backups)
	}
	backups, err := s.openBackups(false)
	if err != nil {
		return err
	}
	defer backups.Close()
	source, err := s.openHome(backups, filepath.Base(backup))
	if err != nil {
		return err
	}
	defer source.Close()
	checkMount, err := linuxMountGuard(backups, s.mountID)
	if err != nil {
		return err
	}
	parent, err := openLinuxUpgradeDirectory(s.top, filepath.Dir(s.home), s.setupUID)
	if err != nil {
		return err
	}
	defer parent.Close()
	if err := s.checkHomeMount(parent); err != nil {
		return err
	}
	stage, err := newLinuxStateStage(parent, s.setupUID)
	if err != nil {
		return err
	}
	removeStage := true
	defer func() {
		if removeStage {
			result = errors.Join(result, removeLinuxStateStage(stage, parent, s.mountID))
		} else {
			stage.Close()
		}
	}()
	if err := copyTree(source, stage, checkMount, finishLinuxStateCopy); err != nil {
		return err
	}
	if err := exchangeLinuxState(exchange, stage, "home", parent, filepath.Base(s.home)); err != nil {
		return err
	}
	// An error syncing either parent leaves the exchanged-out home private
	// and recoverable. Do not remove that directory until both names are durable.
	removeStage = false
	if err := errors.Join(stage.Sync(), parent.Sync()); err != nil {
		return err
	}
	removeStage = true
	return nil
}

func copyTree(source, stage *os.File, checkMount func(*os.File) error, finish func(src, dst *os.File) error) error {
	stageFD := int(stage.Fd())
	if err := unix.Mkdirat(stageFD, "home", 0o700); err != nil {
		return fmt.Errorf("create upgrade staging home: %w", err)
	}
	home, err := openLinuxUpgradeAt(stage, "home", unix.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer home.Close()
	if err := copyLinuxStateDir(source, home, checkMount, finish); err != nil {
		return err
	}
	return stage.Sync()
}

func copyLinuxStateDir(src, dst *os.File, checkMount func(*os.File) error, finish func(src, dst *os.File) error) error {
	if err := checkMount(src); err != nil {
		return err
	}
	entries, err := src.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := copyLinuxStateEntry(src, dst, entry.Name(), checkMount, finish); err != nil {
			return fmt.Errorf("copy daemon state %s: %w", filepath.Join(src.Name(), entry.Name()), err)
		}
	}
	return finish(src, dst)
}

func copyLinuxStateEntry(src, dst *os.File, name string, checkMount func(*os.File) error, finish func(src, dst *os.File) error) error {
	srcFD, dstFD := int(src.Fd()), int(dst.Fd())
	var info unix.Stat_t
	if err := unix.Fstatat(srcFD, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	kind := info.Mode & unix.S_IFMT
	if kind == unix.S_IFLNK {
		target := make([]byte, unix.PathMax)
		n, err := unix.Readlinkat(srcFD, name, target)
		if err != nil {
			return err
		}
		if n == len(target) {
			return fmt.Errorf("symbolic link target is too long")
		}
		if err := unix.Symlinkat(string(target[:n]), dstFD, name); err != nil {
			return err
		}
		return unix.Fchownat(dstFD, name, int(info.Uid), int(info.Gid), unix.AT_SYMLINK_NOFOLLOW)
	}
	if kind != unix.S_IFDIR && kind != unix.S_IFREG {
		return fmt.Errorf("refusing special file")
	}
	flags := unix.O_RDONLY | unix.O_NONBLOCK
	if kind == unix.S_IFDIR {
		flags |= unix.O_DIRECTORY
	}
	in, err := openLinuxUpgradeAt(src, name, flags, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	var opened unix.Stat_t
	if err := unix.Fstat(int(in.Fd()), &opened); err != nil {
		return err
	}
	if opened.Mode&unix.S_IFMT != kind || opened.Dev != info.Dev || opened.Ino != info.Ino {
		return fmt.Errorf("entry changed while opening")
	}
	if kind == unix.S_IFDIR {
		if err := unix.Mkdirat(dstFD, name, 0o700); err != nil {
			return err
		}
		out, err := openLinuxUpgradeAt(dst, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		defer out.Close()
		return copyLinuxStateDir(in, out, checkMount, finish)
	}
	if err := checkMount(in); err != nil {
		return err
	}
	out, err := openLinuxUpgradeAt(dst, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return finish(in, out)
}

func finishLinuxStateCopy(src, dst *os.File) error {
	info, err := src.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("read ownership for %s", src.Name())
	}
	if err := dst.Chown(int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	if err := dst.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		mtime := unix.NsecToTimeval(info.ModTime().UnixNano())
		if err := unix.Futimes(int(dst.Fd()), []unix.Timeval{mtime, mtime}); err != nil {
			return err
		}
	}
	return dst.Sync()
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
