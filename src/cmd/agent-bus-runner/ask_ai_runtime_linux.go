//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/askaiexec"
	"golang.org/x/sys/unix"
)

func (r *runner) configureAskAI() {
	if r.askAI != nil || askai.RunnerName(r.person, r.realm) != r.name {
		return
	}
	idle := askai.DefaultIdle
	rawIdle := os.Getenv("AGENT_BUS_ASK_AI_IDLE")
	var idleErr error
	if rawIdle != "" {
		if parsed, err := time.ParseDuration(rawIdle); err != nil || parsed <= 0 {
			idleErr = &askai.Prerequisite{Hint: "Set AGENT_BUS_ASK_AI_IDLE to a positive duration."}
		} else {
			idle = parsed
		}
	}
	jobs, lease, jobsErr := askAIJobLog(r.person)
	r.askAIJobsLease = lease
	r.askAI = askai.NewController(r.ctx, idle, func(ctx context.Context) (*askai.Session, error) {
		if idleErr != nil {
			return nil, idleErr
		}
		if jobsErr != nil {
			var prerequisite *askai.Prerequisite
			if errors.As(jobsErr, &prerequisite) {
				return nil, prerequisite
			}
			return nil, &askai.Prerequisite{Hint: "The private Ask AI job history is unavailable. Check this runner's Ask AI state directory."}
		}
		return startRunnerAskAI(ctx, r.person)
	}, jobs)
}

func askAILoginUID(person string, account *user.User, realUID, effectiveUID int) (int, error) {
	uid, err := strconv.Atoi(account.Uid)
	if err != nil || uid <= 0 || uid != realUID || uid != effectiveUID || account.Username != person {
		return 0, &askai.Prerequisite{Hint: "Ask AI requires the runner record owner and the runner's Linux login to be the same user."}
	}
	return uid, nil
}

func askAIRuntimeRoot(uid int) string {
	return filepath.Join("/run/user", strconv.Itoa(uid))
}

func checkAskAIBridgePath(path string, uid int) error {
	base := askAIRuntimeRoot(uid)
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || rel == "." ||
		rel == ".." || strings.HasPrefix(rel, "../") {
		return errors.New("Ask AI requires its bridge under /run/user/<owner UID>.")
	}
	return nil
}

func askAIPeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *unix.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return -1, err
	}
	if sockErr != nil {
		return -1, sockErr
	}
	return int(cred.Uid), nil
}

// The listener's original deadline and lifetime apply across every refusal.
func acceptAskAIBridge(listener *net.UnixListener, uid int, peerUID func(*net.UnixConn) (int, error)) (*net.UnixConn, error) {
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return nil, err
		}
		peer, err := peerUID(conn)
		if err == nil && peer == uid {
			return conn, nil
		}
		conn.Close()
		if err != nil {
			log.Printf("Ask AI bridge refused a peer whose UID could not be read: %v", err)
		} else {
			log.Printf("Ask AI bridge refused peer UID %d for runner UID %d", peer, uid)
		}
	}
}

func resolveAskAIClaude(home string) (string, error) {
	local := filepath.Join(home, ".local", "bin", "claude")
	path, err := exec.LookPath(local)
	if err != nil {
		path, err = exec.LookPath("claude")
	}
	if err == nil && filepath.IsAbs(path) {
		return resolveAskAIExecutable(path)
	}
	return "", &askai.Prerequisite{Hint: "Install Claude Code (claude) on your Linux user-account runner to use Ask AI.", Login: "Claude Code is not installed"}
}

func askAIChannelEntry() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	path, err := resolveAskAIExecutable(filepath.Join(filepath.Dir(exe), "agent-bus-ts"))
	if err != nil {
		return "", &askai.Prerequisite{Hint: "Install the compiled AgentBus package alongside this user-account runner to enable Ask AI."}
	}
	return path, nil
}

// Files loaded into the sandbox must be trusted by the runner's login. In
// particular, a group-writable binary is not a valid channel or runtime.
func resolveAskAIExecutable(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	inode, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 ||
		(inode.Uid != 0 && int(inode.Uid) != os.Geteuid()) {
		return "", errors.New("Ask AI needs an executable owned by the runner login or root and protected from other writers.")
	}
	return resolved, nil
}

func askAIOwner(person string) (*user.User, int, error) {
	account, err := user.Current()
	if err != nil {
		return nil, 0, &askai.Prerequisite{Hint: "The runner could not identify its local Linux login."}
	}
	uid, err := askAILoginUID(person, account, os.Getuid(), os.Geteuid())
	return account, uid, err
}

func askAIJobLog(person string) (*askai.Jobs, *os.File, error) {
	account, uid, err := askAIOwner(person)
	if err != nil {
		return nil, nil, err
	}
	state, err := askAIStateDir(account.HomeDir, uid)
	if err != nil {
		return nil, nil, err
	}
	// This sibling of the Claude profile is never mounted in the sandbox.
	dir := filepath.Join(state, "jobs")
	if err := makeAskAIDir(dir, uid, 0077); err != nil {
		return nil, nil, err
	}
	lease, err := holdLease(dir)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := askai.OpenJobs(dir, person)
	if err != nil {
		lease.Close()
		return nil, nil, err
	}
	return jobs, lease, nil
}

func startRunnerAskAI(ctx context.Context, person string) (*askai.Session, error) {
	account, uid, err := askAIOwner(person)
	if err != nil {
		return nil, err
	}
	return prepareRunnerAskAI(ctx, account.HomeDir, uid)
}

func prepareRunnerAskAI(ctx context.Context, home string, uid int) (*askai.Session, error) {
	selected, err := selectAskAIRuntime(home, os.Getenv("AGENT_BUS_ASK_AI_RUNTIME"))
	if err != nil {
		return nil, err
	}
	if selected.runtime != "" {
		return prepareNativeAskAI(ctx, home, uid, selected)
	}
	claude := selected.path
	profile, err := askAIProfile(home, uid)
	if err != nil {
		return nil, fmt.Errorf("provisioning dedicated Ask AI profile: %w", err)
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI's dedicated Claude profile contains an unsafe entry. Review the profile at " + profile + "."}
	}
	state := filepath.Dir(profile)
	if err := checkAskAIClaudeSinks(state, profile); err != nil {
		return nil, err
	}
	if err := checkAskAIClaudeState(profile); err != nil {
		return nil, err
	}
	// The sinks exist, runner-written, before anything runs against the profile.
	if err := provisionAskAIClaudeSinks(state, profile); err != nil {
		return nil, fmt.Errorf("provisioning the approved Ask AI plugin: %w", err)
	}
	if err := checkAskAIProfile(profile, uid); err != nil {
		return nil, err
	}
	loggedIn, err := askAIClaudeLoggedIn(ctx, claude, profile)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: err.Error()}
	}
	if !loggedIn {
		return nil, &askai.Prerequisite{
			Hint:  "Sign in to Claude Code using the dedicated Claude profile at " + profile + " on the runner host, then reopen Ask AI.",
			Login: "Sign-in required", Runtime: "Claude Code",
		}
	}
	entry, err := askAIChannelEntry()
	if err != nil {
		return nil, err
	}
	return launchRunnerAskAI(ctx, uid, askaiexec.Options{
		ClaudePath: claude, ClaudeConfigDir: profile, ChannelEntry: entry,
	})
}

func launchRunnerAskAI(ctx context.Context, uid int, opts askaiexec.Options) (*askai.Session, error) {
	base := askAIRuntimeRoot(uid)
	if resolved, err := filepath.EvalSymlinks(base); err != nil || resolved != base {
		return nil, &askai.Prerequisite{Hint: "Ask AI requires the Linux login's private runtime directory at " + base + "."}
	}
	if err := mustOwnAskAIDir(base, uid, 0077); err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI requires a private runtime directory owned by the runner login: " + base + "."}
	}
	tmuxSocket := askai.TmuxSocket(uid)
	parent := filepath.Dir(tmuxSocket)
	if err := makeAskAIDir(parent, uid, 0077); err != nil {
		return nil, err
	}
	job, err := os.MkdirTemp(parent, "channel-")
	if err != nil {
		return nil, err
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = os.RemoveAll(job)
		}
	}()
	path := filepath.Join(job, "channel.sock")
	if err := checkAskAIBridgePath(path, uid); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// Keep the bound socket linked until session teardown.
	listener.SetUnlinkOnClose(false)
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}

	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	sessionID := fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	opts.ClaudeSessionID = sessionID
	opts.BridgeSocket, opts.TmuxSocket, opts.TmuxSession = path, tmuxSocket, askai.TmuxSession
	proc, err := askaiexec.Launch(ctx, opts)
	if err != nil {
		return nil, &askai.Prerequisite{Hint: "Ask AI could not start the session in the Linux sandbox: " + err.Error()}
	}
	defer func() {
		if !handedOff {
			_ = proc.Close()
		}
	}()
	// Both process exit and runner shutdown short-circuit the startup wait.
	stopListen := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stopListen()
	go func() {
		<-proc.Done()
		_ = listener.Close()
	}()
	if err := listener.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return nil, err
	}
	conn, err := acceptAskAIBridge(listener, uid, askAIPeerUID)
	if err != nil {
		if opts.Runtime != "" {
			return nil, &askai.Prerequisite{Hint: "The selected CLI did not open its confined Ask AI channel.", Runtime: askAIRuntimeName(opts.Runtime)}
		}
		return nil, &askai.Prerequisite{Hint: "Claude did not open the approved Ask AI channel. Check the dedicated sign-in and managed Claude channel policy.", Login: "Channel unavailable", Runtime: "Claude Code"}
	}

	var stop sync.Once
	runtime := askai.Runtime{
		Stop: func() {
			stop.Do(func() {
				_ = proc.Close()
				_ = os.RemoveAll(job)
			})
		},
		Attached: func(ctx context.Context) bool { return askAITerminalAttached(ctx, tmuxSocket) },
	}
	if opts.Runtime == "" {
		runtime.Preview = askai.ClaudePreview(opts.ClaudeConfigDir, claudeHomeInside, sessionID)
		runtime.Compact = func(ctx context.Context) error { return compactAskAITerminal(ctx, tmuxSocket) }
	} else {
		runtime.Name = askAIRuntimeName(opts.Runtime)
	}
	handedOff = true
	return askai.NewSession(conn, runtime), nil
}

const askAITmuxPane = askai.TmuxSession + ":0.0"

func askAITmux(ctx context.Context, socket string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/tmux", append([]string{"-f", "/dev/null", "-S", socket}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	return cmd.Output()
}

func askAITerminalAttached(ctx context.Context, socket string) bool {
	out, err := askAITmux(ctx, socket, "display-message", "-p", "-t", askAITmuxPane, "#{session_attached}")
	if err != nil {
		// An unconfirmed terminal state cannot authorize reset or compaction.
		return true
	}
	return strings.TrimSpace(string(out)) != "0"
}

func compactAskAITerminal(ctx context.Context, socket string) error {
	if _, err := askAITmux(ctx, socket, "send-keys", "-t", askAITmuxPane, "-l", "/compact"); err != nil {
		return err
	}
	_, err := askAITmux(ctx, socket, "send-keys", "-t", askAITmuxPane, "Enter")
	return err
}
