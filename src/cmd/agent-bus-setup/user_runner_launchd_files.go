package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func darwinAsUserArgv(u userRunner, exe string, args ...string) []string {
	argv := []string{tool("sudo"), "-n", "-u", u.person, "--", tool("env"), "-i"}
	argv = append(argv, helperEnv(u)...)
	return append(append(argv, "LC_ALL=C", exe), args...)
}

func darwinCallUser(u userRunner, self, op string, stdin []byte, args ...string) ([]byte, error) {
	argv := darwinAsUserArgv(u, self, append([]string{helperFlag, op}, args...)...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/"
	cmd.Env = helperEnv(u)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s as %s: %w: %s", op, u.person, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// userHelper already checked that it runs as the person. Never read their
// token or write their plist from the privileged setup process.
func platformUserHelper(home, op string) error {
	if runtime.GOOS == "darwin" {
		switch op {
		case "launchd-observe":
			u := userRunner{home: home}
			seen := userSeen{State: kindOf(u.state()), Agents: kindOf(u.agents())}
			if seen.State == "dir" {
				seen.Token = privateDarwinRunnerToken(u.state())
			}
			return json.NewEncoder(os.Stdout).Encode(seen)
		case "launchd-read-plist":
			data, err := readDarwinRunnerPlist(home)
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(data)
			return err
		case "launchd-write":
			data, err := io.ReadAll(io.LimitReader(os.Stdin, darwinUpgradePlistLimit+1))
			if err != nil {
				return err
			}
			if len(data) == 0 || len(data) > darwinUpgradePlistLimit {
				return fmt.Errorf("helper: invalid LaunchAgent definition size")
			}
			return writeDarwinRunnerPlist(home, data)
		case "launchd-remove":
			return removeDarwinRunnerPlist(home)
		case "launchd-run":
			exe := filepath.Join(installBin, "agent-bus-runner")
			args, env, err := darwinRunnerCommand(home, exe, darwinInstall.run)
			if err != nil {
				return err
			}
			return syscall.Exec(exe, args, env)
		}
	}
	return fmt.Errorf("helper: unknown operation %q", op)
}

// Read and write the plist as the login, even during a system upgrade.
// The staged setup helper remains usable while current points at either release.
func darwinUpgradeRunnerPlist(l darwinLayout, release string, job darwinRunnerJob) (darwinPlistTarget, error) {
	self, err := l.protectedReleaseProgram(release, "agent-bus-setup", l.checkParents)
	if err != nil {
		return darwinPlistTarget{}, err
	}
	return darwinPlistTarget{
		path: job.path(),
		read: func() ([]byte, error) {
			data, err := darwinCallUser(job.u, self, "launchd-read-plist", nil)
			if err == nil && len(data) == 0 {
				return nil, os.ErrNotExist
			}
			return data, err
		},
		write: func(data []byte) error {
			_, err := darwinCallUser(job.u, self, "launchd-write", data)
			return err
		},
	}, nil
}

func readDarwinRunnerPlist(home string) ([]byte, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(darwinRunnerPlist, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || owner.Nlink != 1 || int(owner.Uid) != os.Geteuid() ||
		info.Mode().Perm()&0o022 != 0 || info.Size() == 0 {
		return nil, fmt.Errorf("%s must be a nonempty, protected plist owned by the login", f.Name())
	}
	return readDarwinSetupBytes(f, darwinUpgradePlistLimit)
}

func writeDarwinRunnerPlist(home string, data []byte) error {
	root, err := os.OpenRoot(home)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Dir(darwinRunnerPlist)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".runner-"+rand.Text()+".new")
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := root.Rename(tmp, darwinRunnerPlist); err != nil {
		return err
	}
	parent, err := root.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func removeDarwinRunnerPlist(home string) error {
	root, err := os.OpenRoot(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(darwinRunnerPlist); errors.Is(err, os.ErrNotExist) {
		return nil
	} else {
		return err
	}
}

func privateDarwinRunnerToken(state string) string {
	path := filepath.Join(state, "runner.env")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fullMode(fi.Mode()) != 0o600 || fi.Size() > 4096 {
		return ""
	}
	owner, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != os.Geteuid() {
		return ""
	}
	return envToken(path)
}

// launchd has no EnvironmentFile. Read the runner's credential at launch and
// set it only in the runner's environment, keeping it out of the plist and argv.
func darwinRunnerCommand(home, exe, socketDir string) ([]string, []string, error) {
	u := userRunner{home: home}
	fi, err := os.Lstat(u.state())
	if err != nil || !fi.IsDir() || fullMode(fi.Mode()) != 0o700 {
		return nil, nil, fmt.Errorf("the runner needs a private state directory at %s (0700); run setup again", u.state())
	}
	token := privateDarwinRunnerToken(u.state())
	if token == "" {
		return nil, nil, fmt.Errorf("the runner needs a valid private token in %s; run setup again", filepath.Join(u.state(), "runner.env"))
	}
	args := []string{exe, "--agents", u.agents(), "--host", u.state()}
	env := []string{"HOME=" + home, "PATH=" + darwinRunnerPATH,
		"AGENT_BUS_ADDR=" + filepath.Join(socketDir, "bus.sock"), "AGENT_BUS_TOKEN=" + token}
	for _, key := range []string{"LANG", "LC_ALL", "LOGNAME", "USER", "SHELL", "TMPDIR", "SSH_AUTH_SOCK"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return args, env, nil
}
