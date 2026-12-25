// Package runtimeserver runs the server that a runtime keeps beside its terminal
// program: it starts it, finds out where it listens, and ends it.
package runtimeserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	startWait = 10 * time.Second        // for the server to say where it listens
	endWait   = 1500 * time.Millisecond // from TERM to KILL
	lookEvery = 50 * time.Millisecond
	logMost   = 1 << 20 // of the log, read for the address
)

// Options is one runtime's server.
type Options struct {
	Name    string   // for messages: "App Server"
	Command []string // the program and its arguments; the server picks its own port
	Env     []string
	Dir     string
	Log     string // the file its output goes to, made here; it must not exist
	Prefix  string // what stands before the address in the line that names it
	Scheme  string // of that address
	// Socket is the path of the Unix socket that Command makes the server listen on,
	// instead of a port that it names in a line. Its folder is the person's alone.
	Socket string
}

// socketMost is how long a socket's path can be here: 107 bytes, on a Mac 103.
const socketMost = len(syscall.RawSockaddrUnix{}.Path) - 1

// Server is a running one. It has a process group of its own, so that Ctrl-C in
// the terminal does not reach it.
type Server struct {
	URL string // on this machine alone

	at   netip.AddrPort
	o    Options
	cmd  *exec.Cmd
	done chan struct{}
}

// Start runs the server and returns once it listens. When it fails, nothing of
// the server is left but its log, which the error names.
func Start(ctx context.Context, o Options) (*Server, error) {
	if len(o.Socket) > socketMost {
		return nil, fmt.Errorf("the path of the %s's socket is longer than the %d characters that this system allows; set TMPDIR to a shorter folder: %s", o.Name, socketMost, o.Socket)
	}
	log, err := os.OpenFile(o.Log, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	s := &Server{o: o, done: make(chan struct{}), cmd: exec.Command(o.Command[0], o.Command[1:]...)}
	s.cmd.Env, s.cmd.Dir, s.cmd.Stdout, s.cmd.Stderr = append([]string{}, o.Env...), o.Dir, log, log // never this program's own by default
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		s.cmd.Wait() // its error is in the state
		// What it started may outlive it. The group's number is free for
		// others once it is empty, so nothing signals it later.
		syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		// They end a moment later. One that nobody reaps stays in the group.
		for range 100 {
			if syscall.Kill(-s.cmd.Process.Pid, 0) != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		close(s.done)
	}()
	ctx, cancel := context.WithTimeoutCause(ctx, startWait, fmt.Errorf("the %s did not say in time where it listens", o.Name))
	defer cancel()
	for {
		if err := s.find(); err != nil {
			return nil, s.Failed(err)
		} else if s.URL != "" {
			return s, nil
		}
		select {
		case <-s.done:
			return nil, s.Failed(fmt.Errorf("the %s ended while it was starting", o.Name))
		case <-ctx.Done():
			return nil, s.Failed(context.Cause(ctx))
		case <-time.After(lookEvery):
		}
	}
}

// find sets where the server listens, once it has said so and the kernel agrees.
func (s *Server) find() error {
	if s.o.Socket != "" {
		// Not by the file: that is there a moment before anybody listens.
		if c, err := net.DialTimeout("unix", s.o.Socket, lookEvery); err == nil {
			c.Close()
			s.URL = "unix://" + s.o.Socket
		}
		return nil
	}
	text, err := readUpTo(s.o.Log, logMost)
	if err != nil {
		return err
	}
	address, at, err := s.o.address(text)
	if err != nil || address == "" {
		return err
	}
	ours, err := listens(at, s.cmd.Process.Pid)
	if ours {
		s.URL, s.at = address, at
	}
	return err
}

// Check says whether the server still runs and its address is still its own. Ask
// right before a password goes there.
func (s *Server) Check() error {
	select {
	case <-s.done:
		return fmt.Errorf("the %s has ended", s.o.Name)
	default:
	}
	if s.o.Socket != "" {
		return nil // nobody else can put one there
	}
	ours, err := listens(s.at, s.cmd.Process.Pid)
	if err == nil && !ours {
		err = fmt.Errorf("the %s listens no more", s.o.Name)
	}
	return err
}

// Done is closed when the server has ended.
func (s *Server) Done() <-chan struct{} { return s.done }

// Stop ends the server and everything in its group, and waits for that.
func (s *Server) Stop() {
	select {
	case <-s.done:
		return
	default:
	}
	syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(endWait):
		syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.done
	}
}

// Failed ends a server that the start cannot use, and puts its log beside its
// folder, which goes with the start. The error is err and where the log is.
func (s *Server) Failed(err error) error {
	s.Stop()
	if errors.Is(err, context.Canceled) {
		return err // the person stopped it
	}
	kept := filepath.Dir(s.o.Log) + "-" + filepath.Base(s.o.Log)
	if moved := os.Rename(s.o.Log, kept); moved != nil {
		return errors.Join(err, moved)
	}
	return fmt.Errorf("%w; its log: %s", err, kept)
}

// address finds the one line that names the address. A line without its end is
// still being written. An address elsewhere than on this machine is an error.
func (o Options) address(output string) (address string, at netip.AddrPort, err error) {
	lines := strings.Split(output, "\n")
	for _, line := range lines[:len(lines)-1] {
		rest, ok := strings.CutPrefix(strings.TrimLeft(line, " \t"), o.Prefix+" ")
		if !ok {
			continue
		}
		if address != "" {
			return "", at, fmt.Errorf("the %s named more than one address", o.Name)
		}
		address = strings.TrimRight(rest, " \t\r")
		u, err := url.Parse(address)
		if err == nil {
			at, err = netip.ParseAddrPort(u.Host)
		}
		if err != nil || address != o.Scheme+"://"+at.String() || at.Port() == 0 ||
			at.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) && at.Addr() != netip.IPv6Loopback() {
			return "", at, fmt.Errorf("the %s named an address that is not one on this machine", o.Name)
		}
	}
	return address, at, nil
}
