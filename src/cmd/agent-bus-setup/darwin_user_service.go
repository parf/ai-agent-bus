package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/authkeys"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"golang.org/x/sys/unix"
)

const darwinUserDefaultAddress = "127.0.0.1:6768"

type darwinUserServiceOps struct {
	launchd  launchdControl
	port     func(string) error
	version  func(string) (string, string, error)
	identity func(context.Context, string) (protocol.NodeIdentity, error)
	spawn    func(darwinLayout, []string) error
	admin    func(context.Context, []string, []string, []byte) error
	isAdmin  func(context.Context, string, string) (bool, error)
	process  darwinUserProcessOps
	out      io.Writer
}

func hostDarwinUserService() darwinUserServiceOps {
	return darwinUserServiceOps{
		launchd: daemonLaunchctl, port: availableDarwinUserPort, version: programVersion,
		identity: probeDarwinUserDaemon, spawn: spawnDarwinUserDaemon,
		admin: runDarwinUserAdmin, isAdmin: darwinUserIsAdministrator, process: hostDarwinUserProcess(), out: os.Stdout,
	}
}

func darwinUserAddress(addr string) (string, error) {
	if addr == "" {
		return darwinUserDefaultAddress, nil
	}
	host, port, err := net.SplitHostPort(addr)
	n, numErr := strconv.Atoi(port)
	if err != nil || numErr != nil || n <= 1024 || n > 65535 {
		return "", fmt.Errorf("user install requires a loopback --addr with a port above 1024, got %q", addr)
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost":
		host = "127.0.0.1"
	case "::1":
	default:
		return "", fmt.Errorf("user install requires a loopback --addr (127.0.0.1, ::1 or localhost), got %q", addr)
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}

func availableDarwinUserPort(addr string) error {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return l.Close()
}

func darwinUserPortError(addr string, err error) error {
	if errors.Is(err, syscall.EADDRINUSE) {
		_, port, _ := net.SplitHostPort(addr)
		return fmt.Errorf("port %s is in use; choose another with --addr 127.0.0.1:<port>", port)
	}
	return fmt.Errorf("check user daemon address %s: %w", addr, err)
}

// Allow an occupied address only when it belongs to this installed job.
func (l darwinLayout) checkUserInstallPort(ops darwinUserServiceOps, addr string, owner protocol.Name) (bool, error) {
	err := ops.port(addr)
	if err == nil {
		return false, nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		job, readErr := l.readUserDaemonJob()
		if readErr == nil && job.addr == addr && job.owner == owner.String() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			identity, probeErr := ops.identity(ctx, l.userDaemonSocket())
			if probeErr == nil && identity.Owner == job.owner {
				return true, nil
			}
		}
	}
	return false, darwinUserPortError(addr, err)
}

func (l darwinLayout) installUserDaemon(ops darwinUserServiceOps, current, addr string, owner protocol.Name, key []byte, alreadyServing bool, uid int) error {
	exe := filepath.Join(current, "agent-busd")
	if err := l.checkUserDaemonPaths(); err != nil {
		return err
	}
	if len(key) != 0 {
		if err := l.writeUserDaemonFile(l.pendingUserKey(), key); err != nil {
			return err
		}
	}
	if err := l.writeUserDaemonFile(l.plist, []byte(l.launchdJob(exe, addr, owner.String(), ""))); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	domain := l.launchdDomain()
	if err := ops.launchd(ctx, "print", domain); err != nil {
		if errors.Is(err, errLaunchdNoDomain) {
			fmt.Fprintln(ops.out, "The daemon starts at the next desktop login or with agent-bus-setup --user-install start.")
			return nil
		}
		return err
	}
	target := domain + "/" + l.label
	if alreadyServing {
		// A daemon started over SSH is not owned by launchd. Leave it serving.
		if err := ops.launchd(ctx, "print", target); errors.Is(err, errLaunchdAbsent) {
			return l.finishUserDaemonStart(ops, exe, owner.String(), uid)
		} else if err != nil {
			return err
		}
	}
	if err := unloadLaunchdJob(ctx, ops.launchd, target); err != nil {
		return err
	}
	if err := bootstrapLaunchdJob(ctx, ops.launchd, domain, l.plist); err != nil {
		return err
	}
	return l.finishUserDaemonStart(ops, exe, owner.String(), uid)
}

type darwinUserDaemonJob struct {
	args        []string
	addr, owner string
	plist       []byte
}

func (l darwinLayout) readUserSetupFile(path string, limit int64) ([]byte, error) {
	if err := l.checkUserDaemonFile(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || st.Nlink != 1 || int(st.Uid) != os.Geteuid() || info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("%s must be a user-owned regular file with one link", path)
	}
	return readDarwinSetupBytes(f, limit)
}

func (l darwinLayout) readUserDaemonJob() (darwinUserDaemonJob, error) {
	return l.readUserDaemonJobFor(false)
}

func (l darwinLayout) readUserDaemonJobFor(upgrade bool) (darwinUserDaemonJob, error) {
	data, err := l.readUserSetupFile(l.plist, darwinUpgradePlistLimit)
	if err != nil {
		return darwinUserDaemonJob{}, err
	}
	args, err := plistDaemonArgs(data)
	if err != nil || len(args) == 0 {
		return darwinUserDaemonJob{}, fmt.Errorf("invalid launch agent arguments in %s", l.plist)
	}
	exe := filepath.Join(l.releasePaths().root, "current", "agent-busd")
	addr, addrErr := darwinUserAddress(darwinJobValue(args[1:], "addr"))
	owner, ownerErr := protocol.ParseName(darwinJobValue(args[1:], "owner"))
	want := l.launchdJob(exe, addr, owner.String(), "")
	if upgrade && args[0] == exe && darwinJobValue(args[1:], "db") == filepath.Join(l.home, "agent-bus.db") &&
		darwinJobValue(args[1:], "socket") == filepath.Join(l.run, "bus.sock") &&
		darwinJobValue(args[1:], "log-dir") == filepath.Join(l.home, "logs") {
		// The previous release can generate different arguments. Validate
		// the managed launchd directives independently of that argument list.
		want = l.renderDaemonJob(args)
	}
	previous := strings.Replace(want, darwinUserLaunchdThrottle, "", 1)
	if addrErr != nil || ownerErr != nil || (string(data) != want && string(data) != previous) {
		return darwinUserDaemonJob{}, fmt.Errorf("%s does not match this user install's daemon job", l.plist)
	}
	if err := l.checkParents(exe); err != nil {
		return darwinUserDaemonJob{}, err
	}
	return darwinUserDaemonJob{args: args, addr: addr, owner: owner.String(), plist: data}, nil
}

func (l darwinLayout) startUserDaemon(ops darwinUserServiceOps, uid int, companions func(darwinUserServiceOps, bool) error) error {
	lock, err := l.lockUserDaemon(false)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := os.Lstat(l.releasePaths().upgradeJournalPath()); err == nil {
		return fmt.Errorf("an interrupted upgrade is recorded; run %s first", l.recoverCommand())
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	job, err := l.readUserDaemonJob()
	if err != nil {
		return fmt.Errorf("read installed user job: %w", err)
	}
	if err := l.checkUserDaemonPaths(); err != nil {
		return err
	}
	finish := func(err error) error {
		if err != nil || companions == nil {
			return err
		}
		return companions(ops, false)
	}
	exe := job.args[0]
	version, build, err := ops.version(exe)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	identity, err := ops.identity(ctx, l.userDaemonSocket())
	if err == nil {
		if err := matchDarwinUserIdentity(identity, version, build, job.owner); err != nil {
			return err
		}
		handedOver, err := l.handoverDetachedUserDaemon(ctx, ops, job)
		if err != nil {
			return err
		}
		if handedOver {
			return finish(l.waitAndEnrolUser(ops, exe, job.owner, version, build, uid))
		}
		return finish(l.enrolPendingUser(ops, exe, job.owner, uid))
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("check for an existing user daemon: %w", err)
	}
	if err := ops.port(job.addr); err != nil {
		return darwinUserPortError(job.addr, err)
	}
	if err := l.launchUserDaemon(ctx, ops, job); err != nil {
		return err
	}
	return finish(l.waitAndEnrolUser(ops, exe, job.owner, version, build, uid))
}

func (l darwinLayout) handoverDetachedUserDaemon(ctx context.Context, ops darwinUserServiceOps, job darwinUserDaemonJob) (bool, error) {
	identity, err := l.readDetachedUserDaemon()
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := ops.launchd(ctx, "print", l.launchdDomain()); errors.Is(err, errLaunchdNoDomain) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	actual, err := ops.process.inspect(identity.PID)
	if errors.Is(err, os.ErrNotExist) || err == nil && actual != identity {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := l.stopUserService(ctx, ops, ops.process); err != nil {
		return false, err
	}
	if err := ops.port(job.addr); err != nil {
		return false, darwinUserPortError(job.addr, err)
	}
	return true, l.launchUserDaemon(ctx, ops, job)
}

func (l darwinLayout) launchUserDaemon(ctx context.Context, ops darwinUserServiceOps, job darwinUserDaemonJob) error {
	domain := l.launchdDomain()
	switch err := ops.launchd(ctx, "print", domain); {
	case errors.Is(err, errLaunchdNoDomain):
		return ops.spawn(l, job.args)
	case err != nil:
		return err
	}
	target := domain + "/" + l.label
	switch err := ops.launchd(ctx, "print", target); {
	case errors.Is(err, errLaunchdNoDomain):
		return ops.spawn(l, job.args)
	case errors.Is(err, errLaunchdAbsent):
		return bootstrapLaunchdJob(ctx, ops.launchd, domain, l.plist)
	case err != nil:
		return err
	default:
		return ops.launchd(ctx, "kickstart", target)
	}
}

func (l darwinLayout) finishUserDaemonStart(ops darwinUserServiceOps, exe, owner string, uid int) error {
	version, build, err := ops.version(exe)
	if err != nil {
		return err
	}
	return l.waitAndEnrolUser(ops, exe, owner, version, build, uid)
}

func (l darwinLayout) waitAndEnrolUser(ops darwinUserServiceOps, exe, owner, version, build string, uid int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var err error
	for ctx.Err() == nil {
		var identity protocol.NodeIdentity
		identity, err = ops.identity(ctx, l.userDaemonSocket())
		if err == nil {
			if err := matchDarwinUserIdentity(identity, version, build, owner); err != nil {
				return err
			}
			if err := l.enrolPendingUser(ops, exe, owner, uid); err != nil {
				return err
			}
			fmt.Fprintf(ops.out, "agent-busd %s is serving on %s\n", version, l.userDaemonSocket())
			return nil
		}
		launchdRetry(ctx, 100*time.Millisecond)
	}
	return fmt.Errorf("user daemon did not become ready on %s: %w", l.userDaemonSocket(), err)
}

func matchDarwinUserIdentity(identity protocol.NodeIdentity, version, build, owner string) error {
	if identity.Version != version || identity.Build != build || identity.Owner != owner {
		return fmt.Errorf("the user socket answers as %s on %s (%s), want %s on %s (%s)", identity.Owner, identity.Version, identity.Build, owner, version, build)
	}
	return nil
}

func probeDarwinUserDaemon(ctx context.Context, socket string) (protocol.NodeIdentity, error) {
	var id protocol.NodeIdentity
	info, err := os.Lstat(socket)
	if err != nil {
		return id, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || info.Mode()&os.ModeSocket == 0 || stat.Uid != uint32(os.Geteuid()) {
		return id, fmt.Errorf("%s is not a socket owned by the login", socket)
	}
	client, base := api.Dial(socket)
	client.Timeout = 500 * time.Millisecond
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/identity", nil)
	if err != nil {
		return id, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return id, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return id, fmt.Errorf("user daemon identity answered HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&id)
	return id, err
}

func (l darwinLayout) userDaemonSocket() string { return api.UserSocket(l.run, l.login) }

func (l darwinLayout) checkUserDaemonPaths() error {
	db := filepath.Join(l.home, "agent-bus.db")
	for _, path := range []string{l.home, l.run, filepath.Join(l.run, "bus.sock"), l.userDaemonSocket()} {
		if err := l.checkParents(path); err != nil {
			return err
		}
	}
	for _, path := range []string{db, db + "-wal", db + "-shm", filepath.Join(l.home, "logs", "stderr.log")} {
		if err := l.checkUserDaemonFile(path); err != nil {
			return err
		}
	}
	return nil
}

func (l darwinLayout) checkUserDaemonFile(path string) error {
	if err := l.checkParents(path); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return fmt.Errorf("%s must be a regular file with one link", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l darwinLayout) lockUserDaemon(installing bool) (*os.File, error) {
	path := l.upgradeLock()
	if err := l.checkUserDaemonFile(path); err != nil {
		return nil, err
	}
	if installing {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		f.Close()
		return nil, fmt.Errorf("%s must be a regular lock file with one link", path)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock user daemon setup at %s: %w", path, err)
	}
	return f, nil
}

func (l darwinLayout) writeUserDaemonFile(path string, data []byte) error {
	if err := l.checkUserDaemonFile(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(err, closeErr); err != nil {
		return err
	}
	if err := l.checkUserDaemonFile(path); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDir(dir)
}

func readDarwinUserKey(home, path string, uid uint32) ([]byte, error) {
	if path != "" {
		return readDarwinInstallerKey(path, uid)
	}
	for _, file := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
		key, err := readDarwinInstallerKey(filepath.Join(home, ".ssh", file), uid)
		if !errors.Is(err, os.ErrNotExist) {
			return key, err
		}
	}
	return nil, nil
}

func (l darwinLayout) pendingUserKey() string { return filepath.Join(l.home, ".first-user.pub") }

func (l darwinLayout) enrolPendingUser(ops darwinUserServiceOps, exe, owner string, uid int) error {
	marker := l.pendingUserKey()
	if err := l.checkParents(marker); err != nil {
		return err
	}
	key, err := readDarwinInstallerKey(marker, uint32(uid))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	keysPath := filepath.Join(l.home, ".ssh", "authorized_keys")
	for _, path := range []string{keysPath, keysPath + ".lock", keysPath + ".new"} {
		if err := l.checkUserDaemonFile(path); err != nil {
			return err
		}
	}
	lines, err := authkeys.Read(keysPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, line := range lines {
		if authkeys.MatchesPublicKey(line, owner, "agent-bus-admin", string(key)) {
			admin, err := ops.isAdmin(ctx, l.userDaemonSocket(), owner)
			if err != nil {
				return fmt.Errorf("check first user's Administrators membership: %w", err)
			}
			if admin {
				return os.Remove(marker)
			}
			break
		}
	}
	admin := filepath.Join(filepath.Dir(exe), "agent-bus-admin")
	if err := l.checkParents(admin); err != nil {
		return err
	}
	argv := []string{admin, "user", "add", owner, "-", "--admin"}
	env := []string{systemPath, "LC_ALL=C", "HOME=" + l.home, "AGENT_BUS_HOME=" + l.home, "AGENT_BUS_ADDR=" + l.userDaemonSocket()}
	if err := ops.admin(ctx, argv, env, key); err != nil {
		return fmt.Errorf("enrol first user: %w", err)
	}
	return os.Remove(marker)
}

func darwinUserIsAdministrator(ctx context.Context, socket, owner string) (bool, error) {
	client, base := api.Dial(socket)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/groups", nil)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("user daemon group list answered HTTP %d", resp.StatusCode)
	}
	var groups map[string][]string
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&groups); err != nil {
		return false, err
	}
	for _, name := range groups[core.AdministratorsGroup] {
		if name == owner {
			return true, nil
		}
	}
	return false, nil
}

func runDarwinUserAdmin(ctx context.Context, argv, env []string, key []byte) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(key), os.Stdout, os.Stderr
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

func spawnDarwinUserDaemon(l darwinLayout, args []string) error {
	logPath := filepath.Join(l.home, "logs", "stderr.log")
	stderr, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	defer stderr.Close()
	if info, err := stderr.Stat(); err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return fmt.Errorf("%s must be a regular log with one link", logPath)
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer null.Close()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = l.home
	cmd.Env = []string{systemPath, "LC_ALL=C", "HOME=" + l.home}
	cmd.Stdin, cmd.Stderr = null, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	oldUmask := unix.Umask(0o077)
	err = cmd.Start()
	unix.Umask(oldUmask)
	if err != nil {
		return fmt.Errorf("start the detached user daemon: %w", err)
	}
	if err := l.recordDetachedUserDaemon(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Process.Release()
		return err
	}
	return cmd.Process.Release()
}
