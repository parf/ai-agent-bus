package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"golang.org/x/sys/unix"
)

const (
	darwinSelfRunnerLabel = "org.agent-bus.self-runner"
	darwinSelfWebLabel    = "org.agent-bus.self-web"
	darwinSelfWebAddress  = "127.0.0.1:6781"
	darwinSelfRunnerFlag  = "--user-install-runner"
)

type darwinSelfJob struct {
	label string
	dir   string
	log   string
	args  []string
	env   [][2]string
}

func (l darwinLayout) selfJobPath(label string) string {
	return filepath.Join(filepath.Dir(l.plist), label+".plist")
}

func (l darwinLayout) selfJobs() [2]darwinSelfJob {
	current := filepath.Join(l.releasePaths().root, "current")
	return [2]darwinSelfJob{
		{label: darwinSelfRunnerLabel, dir: current, log: filepath.Join(l.home, "logs", "runner.log"),
			args: []string{filepath.Join(current, "agent-bus-setup"), darwinSelfRunnerFlag}},
		{label: darwinSelfWebLabel, dir: filepath.Join(current, "web"), log: filepath.Join(l.home, "logs", "web.log"),
			args: []string{filepath.Join(current, "agent-bus-ts"), "web"},
			env: [][2]string{
				{"HOME", l.home}, {"XDG_RUNTIME_DIR", filepath.Dir(l.run)},
				{"AGENT_BUS_WEB_ADDR", darwinSelfWebAddress}, {"AGENT_BUS_ADDR", filepath.Join(l.run, "bus.sock")},
				{"BUN_RUNTIME_TRANSPILER_CACHE_PATH", "0"},
			}},
	}
}

func (j darwinSelfJob) plist() string {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n" +
		"<plist version=\"1.0\">\n<dict>\n")
	str := func(k, v string) {
		fmt.Fprintf(&b, "<key>%s</key><string>%s</string>\n", k, html.EscapeString(v))
	}
	str("Label", j.label)
	str("LimitLoadToSessionType", "Aqua")
	str("WorkingDirectory", j.dir)
	str("StandardErrorPath", j.log)
	b.WriteString("<key>ProgramArguments</key><array>\n")
	for _, arg := range j.args {
		fmt.Fprintf(&b, "<string>%s</string>\n", html.EscapeString(arg))
	}
	b.WriteString("</array>\n")
	if len(j.env) != 0 {
		b.WriteString("<key>EnvironmentVariables</key><dict>\n")
		for _, kv := range j.env {
			str(kv[0], kv[1])
		}
		b.WriteString("</dict>\n")
	}
	b.WriteString("<key>Umask</key><integer>63</integer>\n<key>RunAtLoad</key><true/>\n" +
		"<key>KeepAlive</key><true/>\n<key>ThrottleInterval</key><integer>60</integer>\n</dict>\n</plist>\n")
	return b.String()
}

func (l darwinLayout) checkSelfWebPort(ops darwinUserServiceOps) error {
	err := ops.port(darwinSelfWebAddress)
	if errors.Is(err, syscall.EADDRINUSE) {
		return errors.New("port 6781 is in use; free 127.0.0.1:6781 and run agent-bus-setup --user-install start")
	}
	if err != nil {
		return fmt.Errorf("check user Web Face address %s: %w", darwinSelfWebAddress, err)
	}
	return nil
}

// Exact job labels are reserved by this user install. An existing plist
// grants no authority over another launchd domain or a listener on the port.
func (l darwinLayout) syncSelfJobs(ops darwinUserServiceOps, replace bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	domain := l.launchdDomain()
	err := ops.launchd(ctx, "print", domain)
	hasGUI := err == nil
	if err != nil && !errors.Is(err, errLaunchdNoDomain) {
		return err
	}
	jobs := l.selfJobs()
	var loaded [2]bool
	for i, job := range jobs {
		for _, path := range []string{job.dir, job.args[0]} {
			if err := l.checkParents(path); err != nil {
				return err
			}
		}
		for _, path := range []string{job.log, l.selfJobPath(job.label)} {
			if err := l.checkUserDaemonFile(path); err != nil {
				return err
			}
		}
		if !hasGUI {
			continue
		}
		if err := ops.launchd(ctx, "print", domain+"/"+job.label); err == nil {
			loaded[i] = true
		} else if !errors.Is(err, errLaunchdAbsent) {
			return err
		}
	}
	if loaded[1] {
		if err := unloadLaunchdJob(ctx, ops.launchd, domain+"/"+darwinSelfWebLabel); err != nil {
			return err
		}
		loaded[1] = false
	}
	if err := l.checkSelfWebPort(ops); err != nil {
		return err
	}
	for i, job := range jobs {
		if loaded[i] && !replace {
			continue
		}
		path := l.selfJobPath(job.label)
		if err := l.writeUserDaemonFile(path, []byte(job.plist())); err != nil {
			return err
		}
		if !hasGUI {
			continue
		}
		if loaded[i] {
			if err := unloadLaunchdJob(ctx, ops.launchd, domain+"/"+job.label); err != nil {
				return err
			}
		}
		if err := bootstrapLaunchdJob(ctx, ops.launchd, domain, path); err != nil {
			return err
		}
	}
	if !hasGUI {
		fmt.Fprintln(ops.out, "The user runner and Web Face start at the next desktop login or with agent-bus-setup --user-install start in that session.")
	} else {
		fmt.Fprintln(ops.out, "The user runner and Web Face are loaded. Open http://"+darwinSelfWebAddress+".")
	}
	return nil
}

func (l darwinLayout) stopSelfJobs(ctx context.Context, ctl launchdControl, remove bool) error {
	for _, job := range l.selfJobs() {
		path := l.selfJobPath(job.label)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := l.checkUserDaemonFile(path); err != nil {
			return err
		}
		target := l.launchdDomain() + "/" + job.label
		if err := ctl(ctx, "print", target); err == nil {
			if err := unloadLaunchdJob(ctx, ctl, target); err != nil {
				return err
			}
		} else if !errors.Is(err, errLaunchdAbsent) {
			return err
		}
		if remove {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// Upgrade already published the managed plists. Only reload the companions
// that are installed, using the same bytes after an upgrade or a rollback.
func (l darwinLayout) restartInstalledSelfJobs(ops darwinUserServiceOps) {
	ctx, cancel := context.WithTimeout(context.Background(), launchdTimeout)
	defer cancel()
	domain := l.launchdDomain()
	if err := ops.launchd(ctx, "print", domain); err != nil {
		if !errors.Is(err, errLaunchdNoDomain) {
			fmt.Fprintf(ops.out, "Could not inspect the user launchd domain: %v\n", err)
		}
		return
	}
	for _, job := range l.selfJobs() {
		err := l.startInstalledSelfJob(ctx, ops, job.label)
		if err != nil {
			fmt.Fprintf(ops.out, "Could not restart %s: %v\n", job.label, err)
		}
	}
}

func (l darwinLayout) startInstalledSelfJob(ctx context.Context, ops darwinUserServiceOps, label string) error {
	path := l.selfJobPath(label)
	if _, err := l.readUserSetupFile(path, darwinUpgradePlistLimit); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	domain := l.launchdDomain()
	if err := ops.launchd(ctx, "print", domain+"/"+label); !errors.Is(err, errLaunchdAbsent) {
		return err
	}
	if label == darwinSelfWebLabel {
		if err := l.checkSelfWebPort(ops); err != nil {
			return err
		}
	}
	return bootstrapLaunchdJob(ctx, ops.launchd, domain, path)
}

// User mode has no privileged setup helper. launchd runs this entry point as
// the login, on this install's sockets, even when setup ran before GUI login.
func runDarwinSelfRunner() error {
	if runtime.GOOS != "darwin" || os.Geteuid() == 0 || len(os.Args) != 2 {
		return errors.New("the user install runner starts as the macOS login without sudo")
	}
	u, err := user.Current()
	if err != nil {
		return err
	}
	uid := os.Geteuid()
	l, err := darwinUserLayout(filepath.Clean(u.HomeDir), uid, u.Username)
	if err != nil {
		return err
	}
	if err := l.checkSocketPaths(); err != nil {
		return err
	}
	socket := l.userDaemonSocket()
	shared := filepath.Join(l.run, "bus.sock")
	for _, path := range []string{socket, shared} {
		if err := l.checkParents(path); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(uid) {
			return fmt.Errorf("%s is not a socket owned by the login", path)
		}
	}
	if _, err := api.AccountSocket([]api.SocketDir{{Path: l.run}}, l.login, uid); err != nil {
		return err
	}
	token, err := l.selfRunnerToken(newOwnerClientAt(socket), uid)
	if err != nil {
		return err
	}
	args, env, err := l.selfRunnerCommand(u.HomeDir, token)
	if err != nil {
		return err
	}
	return syscall.Exec(args[0], args, env)
}

type selfRunnerBus interface {
	realmBus
	lookup(string) (map[string]any, bool, error)
	callAs(token, method, path string, body any) (int, []byte, error)
}

func (l darwinLayout) selfRunnerToken(bus selfRunnerBus, uid int) (string, error) {
	if !selfRunnerCaller(l.login, bus.call) {
		return "", fmt.Errorf("the user install's own account socket must answer as %s to start their runner", l.login)
	}
	realm, err := automaticRealm(bus, l.login, "-user")
	if err != nil {
		return "", err
	}
	name, err := protocol.ParseName(runnerName("#runner/"+l.login+"-user", realm))
	if err != nil {
		return "", err
	}
	record, exists, err := bus.lookup(name.String())
	if err != nil {
		return "", err
	}
	if exists && (record["kind"] != "agent" || record["owner"] != l.login) {
		return "", fmt.Errorf("%s is not %s's runner agent", name, l.login)
	}
	for _, dir := range []string{l.selfRunnerState(), l.selfRunnerAgents()} {
		if err := l.privateDir(dir); err != nil {
			return "", err
		}
	}
	if !exists {
		code, _, err := bus.call("POST", "/register", map[string]any{
			"name": name.String(), "kind": "agent", "allow": []string{"@owner"},
			"descr": l.login + "'s user-account runner: " + runnerCalls,
		})
		if err != nil || code != http.StatusOK {
			return "", fmt.Errorf("create %s: daemon answered %d (%v)", name, code, err)
		}
	}
	path := filepath.Join(l.selfRunnerState(), "runner.env")
	if err := l.checkUserDaemonFile(path); err != nil {
		return "", err
	}
	if token := readSelfRunnerToken(path, uid); token != "" &&
		selfRunnerCaller(name.String(), func(method, path string, body any) (int, []byte, error) {
			return bus.callAs(token, method, path, body)
		}) {
		return token, nil
	}
	code, body, err := bus.call("POST", "/token", map[string]any{"name": name.String()})
	var issued struct{ Token string }
	if err != nil || code != http.StatusOK || json.Unmarshal(body, &issued) != nil {
		return "", fmt.Errorf("cannot get the runner credential for %s (HTTP %d)", name, code)
	}
	line := []byte("AGENT_BUS_TOKEN=" + issued.Token + "\n")
	if len(line) > 4096 || parseEnvToken(line) == "" {
		return "", fmt.Errorf("invalid runner credential for %s", name)
	}
	if err := l.writeUserDaemonFile(path, line); err != nil {
		return "", err
	}
	return issued.Token, nil
}

func selfRunnerCaller(want string, call func(string, string, any) (int, []byte, error)) bool {
	code, body, err := call("GET", "/status", nil)
	var status struct{ You string }
	return err == nil && code == http.StatusOK && json.Unmarshal(body, &status) == nil && status.You == want
}

func readSelfRunnerToken(path string, uid int) string {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || fullMode(info.Mode()) != 0o600 {
		return ""
	}
	stat := info.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(uid) || stat.Nlink != 1 {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return ""
	}
	return parseEnvToken(data)
}

func (l darwinLayout) selfRunnerState() string  { return filepath.Join(l.home, "runner") }
func (l darwinLayout) selfRunnerAgents() string { return filepath.Join(l.home, "agent.d") }

func (l darwinLayout) selfRunnerCommand(home, token string) ([]string, []string, error) {
	exe := filepath.Join(l.releasePaths().root, "current", "agent-bus-runner")
	if err := l.checkParents(exe); err != nil {
		return nil, nil, err
	}
	args := []string{exe, "--host", l.selfRunnerState(), "--agents", l.selfRunnerAgents(),
		"--bundled", filepath.Join(filepath.Dir(exe), "agents")}
	env := []string{
		"HOME=" + home, "USER=" + l.login, "LOGNAME=" + l.login,
		"PATH=" + strings.Join([]string{l.bin, darwinRunnerPATH}, ":"),
		"XDG_RUNTIME_DIR=" + filepath.Dir(l.run),
		"AGENT_BUS_USER_INSTALL=1",
		"AGENT_BUS_ADDR=" + filepath.Join(l.run, "bus.sock"), "AGENT_BUS_TOKEN=" + token,
	}
	return args, env, nil
}
