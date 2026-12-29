package connector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
	"golang.org/x/sys/unix"
)

// Config is supplied by the entry point. Discover looks up the local bus
// as a client with a token, in this process's environment. Its error is never
// shown. Searched is: it says where Discover looks, with no value of that
// environment.
type Config struct {
	Command  []string
	Place    link.Place // of the backend; empty: the session's own, see place
	Discover func() (string, error)
	Searched string
}

// Run serves one launcher session until the runtime lets it go. Command is
// the absolute path to this installation's executable and its backend args,
// resolved once by the entry point before any upgrade can replace it.
func Run(config Config) error {
	file := os.Getenv("AGENT_BUS_SESSION_FILE")
	if file == "" && os.Getenv("AGENT_BUS_TOKEN") == "" {
		// Nothing says that somebody expects a bus here. Leave as today's face
		// does. A file that is named and cannot be read is an error, below.
		fmt.Fprintln(os.Stderr, "agent-bus: no launcher session and no token here; nothing to serve")
		return nil
	}
	place, command, err := config.place(os.Getenv("AGENT_BUS_LIGHT_RELEASE"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	evict := make(chan os.Signal, 1)
	signal.Notify(evict, syscall.SIGUSR2)
	defer signal.Stop(evict)
	out, err := runtimeOutput(os.Stdout)
	if err != nil {
		return errors.New("cannot open the runtime output")
	}
	if out != os.Stdout {
		defer out.Close()
	}
	s := session{
		file: file, runtimeID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		await: os.Getenv("AGENT_BUS_WAIT_FOR_SESSION_FILE") == "1",
		dial:  func() (net.Conn, error) { return place.Dial(command...) },
		out:   out, evict: evict, discover: config.Discover, searched: config.Searched, diagnostics: os.Stderr,
	}
	return s.run(ctx, os.Stdin)
}

var releaseName = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// place is where the session's backend is, and the command that starts it there.
// The session's launcher names a release, its own, once for all that begins in
// the session: a fork has to meet its parent in one backend, which alone keeps
// the two from reading one inbox. This program's own release says nothing: it
// may have been updated since. A launcher that names none is older than that, and
// its session's other connectors are in DefaultPlace.
//
// The backend is told the place: the program that starts then may be newer, and
// would wait somewhere else.
func (c Config) place(release string) (place link.Place, command []string, err error) {
	switch {
	case c.Place.Dir != "":
		return c.Place, c.Command, nil
	case release == "":
		place, err = link.DefaultPlace()
	case releaseName.MatchString(release):
		place, err = link.VersionPlace(release)
	default:
		return place, nil, errors.New("AGENT_BUS_LIGHT_RELEASE is not a release; restart this session")
	}
	if err != nil {
		return place, nil, errors.New("cannot locate the backend directory")
	}
	return place, append(slices.Clone(c.Command), "--dir="+place.Dir), nil
}

// Inherited stdio may be blocking. Give Go a pollable descriptor for the
// pipe so a runtime that stops reading cannot keep this process alive.
// Never change a terminal's flags.
func runtimeOutput(stdout *os.File) (*os.File, error) {
	st, err := stdout.Stat()
	if err != nil || st.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return stdout, err
	}
	fd, err := unix.FcntlInt(stdout.Fd(), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "MCP output"), nil
}

// One event loop owns the block, the handshake and all output. No tool
// arguments are kept after forwarding, even while waiting for their answer.
type session struct {
	diagnostics                 io.Writer
	discover                    func() (string, error)
	searched                    string
	cancelling                  atomic.Pointer[string]
	file, runtimeID, attachment string
	name                        string // the one last presented to a backend
	forked, notified            bool
	handed                      bool // the launcher hands messages on
	await                       bool // the launcher may still have to write file
	keepOut                     bool // it never takes the name over, whatever file says
	ignoreTakeover              atomic.Bool
	downReason                  string
	dial                        func() (net.Conn, error)
	out                         io.Writer
	evict                       <-chan os.Signal
	requests                    chan request
	startup                     *request
	block                       link.Block
	pending                     map[string]bool // by request id; true for a tool call
	initID                      string
	initialize, initialized     []byte
	greeted                     bool
}

func (s *session) run(parent context.Context, in io.Reader) error {
	if s.await { // a server starts its tools before the session has its name
		awaitFile(parent, s.file, sessionFileWait)
	}
	initial, err := readSession(s.file, s.runtimeID)
	lost := errors.Is(err, errLost)
	if err != nil && !lost {
		return err
	}
	// Another runtime under a Claude session inherits its variable.
	if s.handed = link.Handed(initial.Runtime); s.handed {
		s.runtimeID = ""
	}
	// Claude starts the moved conversation before the foreground one exits.
	// Ask before marking this connector so only the old one is told to let go.
	// attach reads the resulting session file. A copy stays on the fork path.
	if !lost && initial.Runtime == "claude" && os.Getenv("CLAUDE_JOB_DIR") != "" &&
		s.runtimeID != initial.SessionID && uuid.MatchString(s.runtimeID) {
		ctx, cancel := context.WithTimeout(parent, 2*time.Second)
		s.post(ctx, "/bind", []byte(`"`+s.runtimeID+`"`))
		cancel()
	}
	markPath, err := mark(s.file)
	if err != nil {
		return err
	}
	defer os.Remove(forkMark(s.file))
	defer os.Remove(markPath)
	s.forked = forkFile(filepath.Base(s.file))
	// The file goes on saying take-over for as long as the session lives, and a second
	// runtime in its shell reads it too: that one takes nothing from the session itself.
	if initial.TakeOver && !s.forked && s.second(initial.Name) {
		s.keepOut, initial.TakeOver = true, false
	}
	if initial.TakeOver && !s.forked && !lost { // one that lost the name asks nobody for it
		evictHolders(s.file, initial, syscall.Kill)
	}
	ctx, stop := context.WithCancel(parent)
	defer stop()
	s.name = initial.Name
	s.newAttachment()
	s.requests = make(chan request)
	s.pending = make(map[string]bool)
	if out, ok := s.out.(*os.File); ok {
		defer context.AfterFunc(ctx, func() { _ = out.SetWriteDeadline(time.Now()) })()
	}
	go s.readInput(ctx, stop, in)

	// A takeover ends the backend attachment, even mid-frame. The MCP
	// process lives on so that later tools can explain what happened.
	attached, detach := context.WithCancel(ctx)
	defer detach()
	s.ignoreTakeover.Store(initial.TakeOver && !s.forked)
	// Its own copy: fork changes s.file in the loop. A fork ignores no request to
	// let go, so what its new file says makes no difference here.
	file := s.file
	go func() {
		for {
			select {
			case <-s.evict:
				// What this session's own launcher wrote is final, for a taker too.
				if _, err := readSession(file, s.runtimeID); errors.Is(err, errLost) || !s.ignoreTakeover.Load() {
					detach()
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	err = s.loop(attached)
	if ctx.Err() == nil && attached.Err() != nil && err == nil {
		if err = s.failPending(); err == nil {
			err = s.disabled(ctx, taken(s.name))
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

const firstRetry = 100 * time.Millisecond

func (s *session) loop(ctx context.Context) error {
	var delay time.Duration
	s.downReason = unavailable
	for ctx.Err() == nil {
		// During an outage the runtime can still call tools while Dial waits on
		// another connector's start lock or the backend proves this session.
		r, err := s.connect(ctx, delay)
		if err != nil {
			return err
		}
		s.name = cmp.Or(r.name, s.name)
		if ctx.Err() != nil {
			if r.peer != nil {
				r.peer.Close()
			}
			return nil
		}
		if r.err != nil {
			if s.forked {
				return s.disabled(ctx, held(s.name))
			}
			return r.err
		}
		if r.peer != nil {
			s.ignoreTakeover.Store(false) // it has the name, and from here on can be asked for it
			s.downReason = unavailable
			started := time.Now()
			r.code, err = s.online(ctx, r.peer)
			if err != nil || ctx.Err() != nil {
				return err
			}
			if time.Since(started) >= 30*time.Second {
				s.notified = false
				delay = 0
			}
			if err = s.failPending(); err != nil {
				return err
			}
		}
		// Before initialize there is no MCP channel for a notice.
		if r.noAddress && s.initialized == nil && s.diagnostics != nil && s.downReason != r.reason() {
			_, _ = io.WriteString(s.diagnostics, "agent-bus: "+r.reason()+"\n")
		}
		s.downReason = r.reason()
		switch r.code {
		case link.CodeForked:
			if !s.fork() {
				return s.disabled(ctx, held(s.name))
			}
			s.ignoreTakeover.Store(false)
			if _, err := readSession(s.file, s.runtimeID); err != nil || publishFork(s.file) != nil {
				return s.disabled(ctx, held(s.name))
			}
			delay = 0
			continue
		case link.CodeForkFailed:
			return s.disabled(ctx, held(s.name))
		case link.CodeReplaced:
			return s.disabled(ctx, taken(s.name))
		case link.CodeLevel:
			return s.disabled(ctx, "incompatible protocol levels; restart this session and its backend")
		case link.CodeStopping:
			// Bye after a planned drain.
			if r.peer != nil {
				delay = 0
				continue
			}
		default:
			if !r.code.Retry() {
				return s.disabled(ctx, "the backend refused this session; restart it")
			}
		}
		if err := s.notice(s.downReason); err != nil {
			return err
		}
		delay = min(5*time.Second, max(firstRetry, delay*2))
	}
	return nil
}

func (s *session) disabled(ctx context.Context, reason string) error {
	if s.startup != nil {
		if err := s.reject(s.startup.id(), false, reason); err != nil {
			return err
		}
		s.startup = nil
	}
	s.notified = false
	if err := s.notice(reason); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case q := <-s.requests:
			if err := s.refuseInput(q, reason); err != nil {
				return err
			}
		}
	}
}
