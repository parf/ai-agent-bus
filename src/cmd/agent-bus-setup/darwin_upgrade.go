package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type darwinUpgradeOps struct {
	protectedParents func(string) error
	daemonUID        func(string) (uint32, error)
	exchangeState    func(string, string) error
	launchd          launchdControl
	stopUserDaemon   func(context.Context) error
	startUserDaemon  func(context.Context) error
	resumeSelfJobs   func()
	loadedRunners    func() ([]darwinRunnerJob, []darwinUpgradeUser, error)
	runnerJob        func(darwinUpgradeUser) (darwinRunnerJob, error)
	runnerAccounts   func() ([]darwinUpgradeUser, error)
	runnerPlist      func(darwinLayout, string, darwinRunnerJob) (darwinPlistTarget, error)
	faces            *darwinFacesLayout
	facePortHeld     func(int) (bool, error)
	version          func(string) (string, string, error)
	space            func(string, string) error
	identity         func(string, string, string, time.Duration) (protocol.NodeIdentity, error)
	prerequisites    func() error
	out, warnings    io.Writer
}

var errDarwinUserUpgradeStop = errors.New("could not stop the user daemon")

func darwinUpgradeCommand(recovering bool) error {
	// Serialize recovery and upgrades across setup processes. Closing the
	// descriptor releases the lock even if setup is interrupted.
	lock, err := os.OpenFile(darwinInstall.upgradeLock(), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another agent-bus upgrade or recovery holds the setup lock: %w", err)
	}
	ops := darwinUpgradeOps{
		protectedParents: func(path string) error { return rootOwnedChain(path, "/", 0) },
		daemonUID:        darwinUpgradeAccountUID, exchangeState: exchangeDarwinUpgradeHome,
		launchd: daemonLaunchctl, loadedRunners: loadedDarwinUpgradeRunners, runnerJob: darwinUpgradeRunnerJob,
		runnerAccounts: darwinUpgradeAccounts, runnerPlist: darwinUpgradeRunnerPlist, faces: &darwinFaceSet, facePortHeld: darwinPortHeld,
		version: func(exe string) (string, string, error) {
			return darwinProgramVersion(darwinInstall.account, exe)
		}, space: enoughBackupSpace, identity: waitNodeIdentity, prerequisites: setupMacPrerequisites,
		out: os.Stdout, warnings: os.Stderr,
	}
	if recovering {
		return recoverDarwinUpgrade(darwinInstall, ops)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	bundle, err := checkBundle(filepath.Dir(self))
	if err != nil {
		return err
	}
	return upgradeThenDesktopRunner(func() error { return upgradeDarwinBundle(darwinInstall, bundle, ops) })
}

// upgradeThenDesktopRunner runs a system-wide upgrade, then sets up the
// verified sudo login's desktop runner if it is missing. The upgrade stands;
// a runner it could not set up is named, with its command.
func upgradeThenDesktopRunner(upgrade func() error) error {
	if err := upgrade(); err != nil {
		return err
	}
	if err := ensureDesktopRunner(); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}
	return nil
}

func darwinVersionArgs(account, exe string) []string {
	return []string{"/usr/bin/sudo", "-n", "-u", account, "-g", account, "--", exe, "--version"}
}

func darwinProgramVersion(account, exe string) (string, string, error) {
	args := darwinVersionArgs(account, exe)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return decodeProgramVersion(exe, out, err)
}

func upgradeDarwinBundle(l darwinLayout, bundle checkedBundle, ops darwinUpgradeOps) error {
	p := l.releasePaths()
	if _, err := os.Lstat(p.upgradeJournalPath()); err == nil {
		return fmt.Errorf("an interrupted upgrade is recorded; run %s first", l.recoverCommand())
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := ops.checkPaths(l); err != nil {
		return err
	}
	oldID, old, err := p.upgradePreflight(bundle.releaseID, p.validateRollbackRelease)
	if err != nil {
		return err
	}
	candidate := filepath.Join(p.root, "releases", bundle.releaseID)
	if _, err := os.Lstat(candidate); err == nil {
		if _, err := ops.protectedReleaseExe(l, bundle.releaseID); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	job, addr, tls, err := darwinInstalledUpgradeJob(l)
	if err != nil {
		return err
	}
	if tls.carried {
		if err := tls.check(); err != nil {
			return err
		}
		if err := tls.checkDaemonAccess(l.account); err != nil {
			return err
		}
	}
	if !l.self {
		ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
		err = ops.launchd(ctx, "print", l.launchdDomain()+"/"+l.label)
		cancel()
		if err != nil {
			return fmt.Errorf("refusing upgrade: launchd job %s is not loaded: %w", l.label, err)
		}
	}
	if err := ops.verifyRelease(l, addr, oldID); err != nil {
		return fmt.Errorf("refusing upgrade: the installed daemon is not serving: %w", err)
	}
	stateRoot := filepath.Dir(l.home)
	if err := ops.space(l.home, stateRoot); err != nil {
		return err
	}
	if err := darwinStateSizes(ops.out, l.home, "before stop"); err != nil {
		return err
	}
	if !l.self {
		if err := ops.prerequisites(); err != nil {
			return fmt.Errorf("upgrade prerequisites: %w", err)
		}
	}
	if _, err := p.stageBundle(bundle); err != nil {
		return fmt.Errorf("stage release: %w", err)
	}
	if _, err := ops.protectedReleaseExe(l, bundle.releaseID); err != nil {
		return err
	}
	if err := p.installCommandLinks(); err != nil {
		return err
	}
	if err := makeDarwinBackupRoot(l); err != nil {
		return err
	}
	var runners []darwinRunnerJob
	var loggedOut []darwinUpgradeUser
	if !l.self {
		runners, loggedOut, err = ops.loadedRunners()
		if err != nil {
			return err
		}
	}
	j := upgradeJournal{OldRelease: oldID, NewRelease: bundle.releaseID, UnitSHA256: bytesSHA256(job), MacLoggedOut: loggedOut}
	j.MacPlists, err = ops.plistChanges(l, j, job)
	if err != nil {
		return err
	}
	for _, runner := range runners {
		j.MacRunners = append(j.MacRunners, darwinUpgradeUser{Login: runner.u.person, UID: runner.u.uid})
	}
	if err := ops.checkPlists(l, j, darwinOriginalPlist); err != nil {
		return err
	}
	if err := p.writeUpgradeJournal(j); err != nil {
		return err
	}

	if err := switchDarwinUpgrade(l, bundle, ops, addr, runners, &j); err != nil {
		if errors.Is(err, errDarwinUserUpgradeStop) {
			return fmt.Errorf("%w; release unchanged; run %s after checking the user daemon", err, l.recoverCommand())
		}
		restored, rollbackErr := rollbackDarwinUpgrade(l, ops, j, addr)
		if rollbackErr != nil {
			return fmt.Errorf("%v; rollback failed: %w; run %s", err, rollbackErr, l.recoverCommand())
		}
		return fmt.Errorf("%v; rolled back to %s (%s)", err, old.releaseIDVersion(), darwinRestoreResult(restored))
	}
	if err := completeDarwinUpgrade(p); err != nil {
		return err
	}
	if l.self {
		ops.resumeSelfJobs()
	} else {
		ops.startRunners(runners)
	}
	fmt.Fprintf(ops.out, "upgraded agent-bus from %s to %s; state backup: %s\n", old.releaseIDVersion(), bundle.releaseIDVersion(), j.Backup)
	reportPrunedReleases(ops.out, p.pruneReleases(bundle.releaseID, ops.warnings))
	return nil
}

func switchDarwinUpgrade(l darwinLayout, bundle checkedBundle, ops darwinUpgradeOps, addr string, runners []darwinRunnerJob, j *upgradeJournal) error {
	p := l.releasePaths()
	if err := stopDarwinUpgradeJobs(l, ops, runners, *j); err != nil {
		if l.self {
			return fmt.Errorf("%w: %w", errDarwinUserUpgradeStop, err)
		}
		return fmt.Errorf("stop old release: %w", err)
	}
	if err := darwinStateSizes(ops.out, l.home, "after stop"); err != nil {
		return err
	}
	if err := ops.space(l.home, darwinBackupRoot(l)); err != nil {
		return err
	}
	backup := filepath.Join(darwinBackupRoot(l), fmt.Sprintf("%s-%d-%s", time.Now().UTC().Format("20060102T150405Z"), os.Getpid(), j.OldRelease))
	if err := ops.checkDaemonHome(l, l.home); err != nil {
		return err
	}
	if err := checkDarwinBackupRoot(filepath.Dir(backup)); err != nil {
		return err
	}
	if err := snapshotDarwinState(l.home, backup); err != nil {
		return fmt.Errorf("back up stopped daemon state: %w", err)
	}
	j.Backup = backup
	if err := p.writeUpgradeJournal(*j); err != nil {
		return err
	}
	if err := ops.checkPlists(l, *j, darwinOriginalPlist); err != nil {
		return err
	}
	if _, err := p.selectBundle(bundle.releaseID); err != nil {
		return fmt.Errorf("select new release: %w", err)
	}
	if err := ops.publishPlists(l, *j, false); err != nil {
		return err
	}
	if err := startDarwinUpgradeDaemon(l, ops, bundle.releaseID, addr); err != nil {
		return err
	}
	if err := ops.startUpgradeFaces(*j); err != nil {
		return err
	}
	return ops.checkPlists(l, *j, func(change darwinPlistChange, job []byte) bool {
		return bytes.Equal(job, change.After)
	})
}

func recoverDarwinUpgrade(l darwinLayout, ops darwinUpgradeOps) error {
	if err := ops.checkPaths(l); err != nil {
		return err
	}
	data, err := ops.readUpgradeFile(l, l.releasePaths().upgradeJournalPath(), darwinUpgradeJournalLimit)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no interrupted upgrade is recorded")
	}
	if err != nil {
		return err
	}
	j, err := decodeUpgradeJournal(data)
	if err != nil {
		return err
	}
	if l.self && (len(j.MacRunners) != 0 || len(j.MacLoggedOut) != 0 || j.LinuxOrder != "") {
		return fmt.Errorf("refusing recovery: the journal is not for a user install")
	}
	if err := ops.checkPlists(l, j, darwinKnownPlist); err != nil {
		return fmt.Errorf("refusing recovery: %w", err)
	}
	_, addr, _, err := darwinInstalledUpgradeJob(l)
	if err != nil {
		return err
	}
	restored, err := rollbackDarwinUpgrade(l, ops, j, addr)
	if err != nil {
		return fmt.Errorf("recover Mac upgrade: %w; recovery marker retained", err)
	}
	fmt.Fprintf(ops.out, "recovered interrupted upgrade; agent-bus %s serves (%s)\n", releaseVersion(j.OldRelease), darwinRestoreResult(restored))
	return nil
}

func rollbackDarwinUpgrade(l darwinLayout, ops darwinUpgradeOps, j upgradeJournal, addr string) (bool, error) {
	p := l.releasePaths()
	if err := ops.checkPaths(l); err != nil {
		return false, err
	}
	if _, err := p.validateRollbackRelease(j.OldRelease); err != nil {
		return false, fmt.Errorf("invalid rollback target: %w", err)
	}
	if _, err := ops.protectedReleaseExe(l, j.OldRelease); err != nil {
		return false, err
	}
	current, err := p.currentReleaseID()
	if err != nil {
		return false, err
	}
	if current != j.OldRelease && current != j.NewRelease {
		return false, fmt.Errorf("current release %s is outside the recorded upgrade", current)
	}
	// If the selector is already old, it has never opened new state or
	// the rollback has already published the old state. Keep its writes.
	restored := current == j.NewRelease
	if restored {
		if err := checkDarwinSnapshot(l, j.Backup); err != nil {
			return false, err
		}
		if err := ops.protectedParents(j.Backup); err != nil {
			return false, err
		}
		if err := ops.checkDaemonHome(l, j.Backup); err != nil {
			return false, err
		}
	}
	if err := ops.checkPlists(l, j, darwinKnownPlist); err != nil {
		return false, err
	}
	var runners []darwinRunnerJob
	if !l.self {
		runners, _, err = ops.loadedRunners()
		if err != nil {
			return false, err
		}
	}
	if err := stopDarwinUpgradeJobs(l, ops, runners, j); err != nil {
		return false, err
	}
	if restored {
		if err := ops.checkDaemonHome(l, l.home); err != nil {
			return false, err
		}
		if err := ops.checkDaemonHome(l, j.Backup); err != nil {
			return false, err
		}
		// New code can open the old snapshot, as on its first upgrade boot.
		// Never select the old code until that snapshot is durable.
		if err := restoreDarwinUpgradeHome(j.Backup, l.home, ops.exchangeState); err != nil {
			return false, fmt.Errorf("restore stopped daemon state: %w", err)
		}
	}
	if err := ops.publishPlists(l, j, true); err != nil {
		return false, err
	}
	if restored {
		if _, err := p.selectBundle(j.OldRelease); err != nil {
			return false, err
		}
	}
	if err := ops.checkPlists(l, j, darwinOriginalPlist); err != nil {
		return false, err
	}
	if err := startDarwinUpgradeDaemon(l, ops, j.OldRelease, addr); err != nil {
		return false, err
	}
	if err := ops.startUpgradeFaces(j); err != nil {
		return false, err
	}
	if err := completeDarwinUpgrade(p); err != nil {
		return false, err
	}
	if l.self {
		ops.resumeSelfJobs()
	} else {
		runners = ops.restoreRunnerList(runners, j.MacRunners, j.MacLoggedOut)
		ops.startRunners(runners)
	}
	return restored, nil
}

func stopDarwinUpgradeJobs(l darwinLayout, ops darwinUpgradeOps, runners []darwinRunnerJob, j upgradeJournal) error {
	if err := ops.stopUpgradeFaces(j); err != nil {
		return err
	}
	for _, runner := range runners {
		ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
		err := unloadLaunchdJob(ctx, runner.ctl, runner.target())
		cancel()
		if err != nil {
			// A logout removes the entire GUI domain and its runner.
			ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
			desktop, probeErr := runner.desktop(ctx)
			cancel()
			if desktop || probeErr != nil {
				return fmt.Errorf("stop %s's runner: %w", runner.u.person, err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	if l.self {
		return ops.stopUserDaemon(ctx)
	}
	return unloadLaunchdJob(ctx, ops.launchd, l.launchdDomain()+"/"+l.label)
}

func startDarwinUpgradeDaemon(l darwinLayout, ops darwinUpgradeOps, id, addr string) error {
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	var err error
	if l.self {
		err = ops.startUserDaemon(ctx)
	} else {
		err = bootstrapLaunchdJob(ctx, ops.launchd, l.launchdDomain(), l.plist)
	}
	cancel()
	if err != nil {
		return fmt.Errorf("start release %s: %w", id, err)
	}
	if err := ops.verifyRelease(l, addr, id); err != nil {
		return fmt.Errorf("verify release %s: %w", id, err)
	}
	return nil
}

func (ops darwinUpgradeOps) verifyRelease(l darwinLayout, addr, id string) error {
	exe, err := ops.protectedReleaseExe(l, id)
	if err != nil {
		return err
	}
	version, build, err := ops.version(exe)
	if err != nil {
		return err
	}
	if version != releaseVersion(id) || build == "" {
		return fmt.Errorf("%s reports %q (%s), want release %s with a build stamp", exe, version, build, releaseVersion(id))
	}
	_, err = ops.identity(addr, version, build, 20*time.Second)
	return err
}

func (ops darwinUpgradeOps) checkPaths(l darwinLayout) error {
	if err := l.checkSetupParents(true, ops.protectedParents); err != nil {
		return err
	}
	if l.self {
		if err := l.checkUserDaemonFile(l.releasePaths().upgradeJournalPath()); err != nil {
			return err
		}
		if err := l.checkUserDaemonPaths(); err != nil {
			return err
		}
	}
	return ops.checkDaemonHome(l, l.home)
}

func (ops darwinUpgradeOps) protectedReleaseExe(l darwinLayout, id string) (string, error) {
	return l.protectedReleaseExe(id, ops.protectedParents)
}

func protectedDarwinReleaseExe(id string, checkParents func(string) error) (string, error) {
	return darwinInstall.protectedReleaseExe(id, checkParents)
}

func (l darwinLayout) protectedReleaseExe(id string, checkParents func(string) error) (string, error) {
	return l.protectedReleaseProgram(id, "agent-busd", checkParents)
}

func (l darwinLayout) protectedReleaseProgram(id, program string, checkParents func(string) error) (string, error) {
	if id == "" || filepath.Base(id) != id || id == "." || id == ".." {
		return "", fmt.Errorf("invalid release name %q", id)
	}
	exe := filepath.Join(l.releasePaths().root, "releases", id, program)
	// The user install's release is the login's own, as the system's is
	// root's: the same checked open proves it, owned by this setup's account.
	f, err := openDarwinProtectedExecutable(exe, checkParents)
	if err != nil {
		return "", fmt.Errorf("unsafe %s executable path: %w", program, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || !info.Mode().IsRegular() ||
		info.Mode().Perm()&0o022 != 0 || info.Mode().Perm()&0o111 == 0 ||
		info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return "", fmt.Errorf("%s must be a protected setup-owned executable without setuid or setgid", exe)
	}
	if !l.self {
		if err := checkDarwinRootACL(f); err != nil {
			return "", err
		}
	}
	return exe, nil
}

func darwinUpgradeAccountUID(account string) (uint32, error) {
	u, err := darwinLookupUser(account)
	if err != nil {
		return 0, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil || uid == 0 {
		return 0, fmt.Errorf("invalid uid for the daemon account %q", account)
	}
	return uint32(uid), nil
}

func (ops darwinUpgradeOps) checkDaemonHome(l darwinLayout, home string) error {
	uid, err := ops.daemonUID(l.account)
	if err != nil {
		return err
	}
	f, err := openDarwinDirectory(home)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uid || !info.IsDir() || info.Mode().Perm() != 0o700 {
		return fmt.Errorf("%s must be a real 0700 directory owned by the daemon uid %d", home, uid)
	}
	if !l.self {
		return checkDarwinRootACL(f)
	}
	return nil
}

func restoreDarwinUpgradeHome(backup, home string, exchange func(string, string) error) error {
	parent := filepath.Dir(home)
	stage, err := stageDarwinState(backup, parent, ".mac-restore-")
	if err != nil {
		return err
	}
	private := filepath.Dir(stage)
	cleanup := true
	defer func() {
		if cleanup {
			_ = removeDarwinStateStage(private)
		}
	}()
	cleanup = false
	if err := exchange(stage, home); err != nil {
		cleanup = true
		return fmt.Errorf("atomically exchange daemon homes: %w", err)
	}
	if err := syncDarwinStage(private); err != nil {
		return err
	}
	if err := syncDarwinSetupDirectory(parent); err != nil {
		return err
	}
	cleanup = true
	return nil
}

func darwinInstalledUpgradeJob(l darwinLayout) ([]byte, string, tlsChoice, error) {
	var tls tlsChoice
	if l.self {
		job, err := l.readUserDaemonJobFor(true)
		return job.plist, job.addr, tls, err
	}
	job, err := readDarwinSetupFile(l.plist, darwinUpgradePlistLimit)
	if err != nil {
		return nil, "", tls, fmt.Errorf("read installed launchd job: %w", err)
	}
	args, err := plistDaemonArgs(job)
	if err != nil {
		return nil, "", tls, err
	}
	want := filepath.Join(l.releasePaths().root, "current", "agent-busd")
	if err := checkDarwinUpgradeJobIdentity(job, l, want); err != nil {
		return nil, "", tls, fmt.Errorf("refusing upgrade: %s is not the managed daemon job: %w", l.plist, err)
	}
	if len(args) == 0 || args[0] != want || darwinJobValue(args[1:], "db") != filepath.Join(l.home, "agent-bus.db") {
		return nil, "", tls, fmt.Errorf("refusing upgrade: %s does not start the managed current release and its database", l.plist)
	}
	addr := darwinJobValue(args[1:], "addr")
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return nil, "", tls, fmt.Errorf("installed launchd job does not name a valid --addr")
	}
	switch host {
	case "", "0.0.0.0":
		addr = net.JoinHostPort("127.0.0.1", port)
	case "::":
		addr = net.JoinHostPort("::1", port)
	}
	dir, err := daemonTLSArg(args)
	if err != nil {
		return nil, "", tls, fmt.Errorf("cannot read installed daemon TLS settings from %s: %w", l.plist, err)
	}
	tls.dir, tls.carried = dir, dir != ""
	return job, addr, tls, nil
}

func checkDarwinUpgradeJobIdentity(data []byte, l darwinLayout, exe string) error {
	var plist struct {
		Dict struct {
			Entries []struct {
				XMLName xml.Name
				Text    string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal(data, &plist); err != nil {
		return err
	}
	want := map[string]string{"Label": l.label, "UserName": l.account, "GroupName": l.account, "Program": exe}
	seen := make(map[string]bool)
	for i, entry := range plist.Dict.Entries {
		expect, checked := want[entry.Text]
		if entry.XMLName.Local != "key" || !checked {
			continue
		}
		entries := plist.Dict.Entries
		if seen[entry.Text] || i+1 == len(entries) || entries[i+1].XMLName.Local != "string" || entries[i+1].Text != expect {
			return fmt.Errorf("expected %s to name %q", entry.Text, expect)
		}
		seen[entry.Text] = true
	}
	for _, key := range []string{"Label", "UserName", "GroupName"} {
		if !seen[key] {
			return fmt.Errorf("missing %s", key)
		}
	}
	return nil
}

func darwinJobValue(args []string, key string) string {
	values := darwinJobValues(args, key)
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

func darwinJobValues(args []string, key string) []string {
	var values []string
	for i := 0; i < len(args) && strings.HasPrefix(args[i], "-") && args[i] != "--"; i++ {
		name, arg, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(args[i], "-"), "-"), "=")
		// All switches emitted by the managed daemon job take a value.
		if !inline && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
			arg = args[i]
		}
		if name == key {
			values = append(values, arg)
		}
	}
	return values
}

func readDarwinUpgradeJob(path string) ([]byte, error) {
	f, err := openDarwinSetupJob(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (ops darwinUpgradeOps) verifyDarwinUpgradeJob(l darwinLayout, j upgradeJournal) error {
	job, err := ops.readUpgradeFile(l, l.plist, darwinUpgradePlistLimit)
	if err != nil {
		return err
	}
	if !upgradeUnitMatches(j, job) {
		return fmt.Errorf("%s changed after the upgrade began", l.plist)
	}
	return nil
}

func darwinStateSizes(out io.Writer, home, phase string) error {
	root, err := os.Lstat(home)
	if err != nil {
		return err
	}
	if !root.IsDir() || root.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("daemon home %s is not a real private directory", home)
	}
	sizes := [3]int64{}
	for i, name := range []string{"agent-bus.db", "agent-bus.db-wal", "agent-bus.db-shm"} {
		path := filepath.Join(home, name)
		info, err := os.Lstat(path)
		if i > 0 && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("database file %s is not a regular file", path)
		}
		sizes[i] = info.Size()
	}
	fmt.Fprintf(out, "daemon state %s: DB %d bytes, WAL %d bytes, SHM %d bytes\n", phase, sizes[0], sizes[1], sizes[2])
	return nil
}

func darwinBackupRoot(l darwinLayout) string {
	if l.self {
		return l.home + "-upgrade-backups"
	}
	return filepath.Join(filepath.Dir(l.home), "upgrade-backups")
}

func makeDarwinBackupRoot(l darwinLayout) error {
	root := darwinBackupRoot(l)
	if l.self {
		if err := l.checkParents(root); err != nil {
			return err
		}
	}
	parent, err := openDarwinSetupDirectory(filepath.Dir(root))
	if err != nil {
		return err
	}
	defer parent.Close()
	private, err := createDarwinPrivateRoot(parent, filepath.Base(root), true)
	if err != nil {
		return err
	}
	defer private.Close()
	home, err := openDarwinDirectory(l.home)
	if err != nil {
		return err
	}
	defer home.Close()
	homeInfo, err := home.Stat()
	if err != nil {
		return err
	}
	privateInfo, err := private.Stat()
	if err != nil {
		return err
	}
	if homeInfo.Sys().(*syscall.Stat_t).Dev != privateInfo.Sys().(*syscall.Stat_t).Dev {
		return fmt.Errorf("%s must be on the daemon home's volume", root)
	}
	return nil
}

func checkDarwinBackupRoot(root string) error {
	return verifyDarwinPrivateRoot(root)
}

func checkDarwinSnapshot(l darwinLayout, path string) error {
	root := darwinBackupRoot(l)
	if filepath.Dir(path) != root || filepath.Clean(path) != path {
		return fmt.Errorf("recorded snapshot %q is outside %s", path, root)
	}
	if err := checkDarwinBackupRoot(root); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("recorded snapshot %s is not a directory", path)
	}
	return nil
}

func completeDarwinUpgrade(p releasePaths) error {
	path := p.upgradeJournalPath()
	if err := p.check(path); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("release is serving, but could not clear the recovery marker: %w", err)
	}
	return syncDir(p.root)
}

func (l darwinLayout) recoverCommand() string {
	if l.self {
		return "agent-bus-setup --user-install --recover"
	}
	return "agent-bus-setup --recover"
}

func darwinRestoreResult(restored bool) string {
	if restored {
		return "state snapshot restored"
	}
	return "existing state kept"
}
