//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/auth"
)

// askAILease is the session's lease: the web session's idle life, so Ask AI
// lapses no later than the sign-in that opened it.
const askAILease = auth.IdleLife

func newAskAIController(ctx context.Context, start func(context.Context, askai.RuntimeChoice) (*askai.Session, error),
	jobs *askai.Jobs, choose func(askai.RuntimeChoice) (askai.RuntimeChoice, error)) *askai.Controller {
	return askai.NewController(ctx, askAILease, start, jobs, choose)
}

func (r *runner) configureAskAI() {
	if r.askAI != nil || askai.RunnerName(r.person, nameRealm(r.name)) != r.name {
		return
	}
	jobs, lease, jobsErr := askAIJobLog(r.person)
	r.askAIJobsLease = lease
	stateDir := func() (string, int, error) {
		if jobsErr != nil {
			var prerequisite *askai.Prerequisite
			if errors.As(jobsErr, &prerequisite) {
				return "", 0, prerequisite
			}
			return "", 0, &askai.Prerequisite{Hint: "The private Ask AI job history is unavailable. Check this runner's Ask AI state directory."}
		}
		account, uid, err := askAIOwner(r.person)
		if err != nil {
			return "", 0, err
		}
		state, err := askAIStateDir(account.HomeDir, uid)
		if err != nil {
			return "", 0, askAIStateUnavailable(err)
		}
		return state, uid, nil
	}
	askAIRealm = askai.RealmOf(r.name)
	r.askAI = newAskAIController(r.ctx, func(ctx context.Context, runtime askai.RuntimeChoice) (*askai.Session, error) {
		return startRunnerAskAI(ctx, r.person, runtime)
	}, jobs, func(requested askai.RuntimeChoice) (askai.RuntimeChoice, error) {
		return prepareAskAIRuntime(requested, stateDir, askai.CheckRuntimeChoice)
	})
}

// askAIStateUnavailable is the panel's answer when the state folder is refused:
// the folder's own refusal names it and its cure, which the generic hint
// alone would hide.
func askAIStateUnavailable(err error) error {
	return &askai.Prerequisite{Hint: askAIRuntimeReadError + " " + err.Error()}
}

func askAILoginUID(person string, account *user.User, realUID, effectiveUID int) (int, error) {
	uid, err := strconv.Atoi(account.Uid)
	if err != nil || uid <= 0 || uid != realUID || uid != effectiveUID || account.Username != person {
		return 0, &askai.Prerequisite{Hint: askai.RunnerLoginMismatch}
	}
	return uid, nil
}

// The bridge stays inside the login's private directory.
func checkAskAIBridgePath(path, base string) error {
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path || rel == "." ||
		rel == ".." || strings.HasPrefix(rel, "../") {
		return errors.New("Ask AI requires its bridge under " + base + ".")
	}
	return nil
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

func askAIOwner(person string) (*user.User, int, error) {
	account, err := askai.LookupLocalLogin(user.Current)
	if err != nil {
		return nil, 0, &askai.Prerequisite{Hint: err.Error()}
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

func startRunnerAskAI(ctx context.Context, person string, runtime askai.RuntimeChoice) (*askai.Session, error) {
	account, uid, err := askAIOwner(person)
	if err != nil {
		return nil, err
	}
	return askAIStartLauncher(ctx, account.HomeDir, account.Username, uid, runtime)
}

// Where a session's sockets live and what it runs under. Linux and macOS
// differ only in these.
type askAIPlace struct {
	base      string // the login's private directory, already admitted
	job       string // name pattern of the bridge's own directory
	bridge    string // name of the bridge socket in it
	maxSocket int    // longest socket path the OS binds; 0 for no check
	tmux      string
}

// askAIRealm is the runner's realm, which the session's bus name and tmux
// session carry; askAITmuxName is the tmux session of the last start.
var (
	askAIRealm    string
	askAITmuxName string
)

// askAITmuxPane is the exact target of the session: its name has dots.
func askAITmuxPane() string { return askai.TmuxTarget(askAITmuxName) }

func askAITmux(ctx context.Context, tmux, socket string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tmux, append([]string{"-f", "/dev/null", "-S", socket}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	return cmd.Output()
}

func askAITerminalAttached(ctx context.Context, tmux, socket string) bool {
	out, err := askAITmux(ctx, tmux, socket, "display-message", "-p", "-t", askAITmuxPane(), "#{session_attached}")
	if err != nil {
		// An unconfirmed terminal state cannot authorize reset or compaction.
		return true
	}
	return strings.TrimSpace(string(out)) != "0"
}

// interruptAskAITerminal presses Escape once, which stops Claude's turn and
// keeps its conversation. Claude reports nothing back.
func interruptAskAITerminal(ctx context.Context, tmux, socket string) error {
	_, err := askAITmux(ctx, tmux, socket, "send-keys", "-t", askAITmuxPane(), "Escape")
	return err
}

// compactAskAITerminal types /compact. Ctrl+S first: Claude sets aside a draft
// in its input box, such as a question that was stopped, and puts it back after
// the command, so /compact never joins other text.
func compactAskAITerminal(ctx context.Context, tmux, socket string) error {
	if _, err := askAITmux(ctx, tmux, socket, "send-keys", "-t", askAITmuxPane(), "C-s"); err != nil {
		return err
	}
	if _, err := askAITmux(ctx, tmux, socket, "send-keys", "-t", askAITmuxPane(), "-l", "/compact"); err != nil {
		return err
	}
	_, err := askAITmux(ctx, tmux, socket, "send-keys", "-t", askAITmuxPane(), "Enter")
	return err
}
