package runtimeserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test's own program stands in for the server; its first argument says how.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "stand-in" {
		standIn(os.Args[2], os.Args[3:])
		return
	}
	os.Exit(m.Run())
}

func standIn(kind string, args []string) {
	child := func(kind string) *exec.Cmd {
		c := exec.Command(os.Args[0], "stand-in", kind)
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Start(); err != nil {
			panic(err)
		}
		return c
	}
	told := make(chan os.Signal, 1) // the test, once the start is over
	signal.Notify(told, syscall.SIGUSR1)
	switch kind {
	case "ends":
		fmt.Println("no such setting")
		os.Exit(3)
	case "silent":
	case "elsewhere": // the port of somebody else
		fmt.Printf("server on http://127.0.0.1:%s\n", args[0])
	case "script": // the server is what it starts
		child("listens")
	case "leaves": // and ends before it
		c := child("silent")
		fmt.Println("pid", c.Process.Pid)
		listen("127.0.0.1:0")
		<-told
		os.Exit(0)
	case "slow": // says nothing yet, and has started something
		fmt.Println("pid", child("silent").Process.Pid)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
		listen("127.0.0.1:0")
	case "environment":
		fmt.Printf("%q\n", os.Environ())
		listen("127.0.0.1:0")
	case "socket": // its file is there before it listens
		fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
		if err == nil {
			err = syscall.Bind(fd, &syscall.SockaddrUnix{Name: args[0]})
		}
		time.Sleep(300 * time.Millisecond)
		if err = errors.Join(err, syscall.Listen(fd, 8)); err != nil {
			panic(err)
		}
	case "closes":
		l := listen("127.0.0.1:0")
		<-told
		l.Close()
	default:
		listen("127.0.0.1:0")
	}
	time.Sleep(time.Minute)
}

func listen(at string) net.Listener {
	l, err := net.Listen("tcp", at)
	if err != nil {
		panic(err)
	}
	fmt.Printf("starting\n  server on http://%s\n", l.Addr())
	return l
}

func options(t *testing.T, kind string, args ...string) Options {
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return Options{Name: "Test Server", Command: append([]string{os.Args[0], "stand-in", kind}, args...),
		Log: filepath.Join(dir, "server.log"), Prefix: "server on", Scheme: "http"}
}

func start(t *testing.T, kind string) *Server {
	t.Helper()
	s, err := Start(t.Context(), options(t, kind))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	return s
}

func gone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func TestServerRunsUntilItIsStopped(t *testing.T) {
	for _, kind := range []string{"listens", "script", "stubborn"} {
		t.Run(kind, func(t *testing.T) {
			s := start(t, kind)
			c, err := net.Dial("tcp", strings.TrimPrefix(s.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			c.Close()
			if err := s.Check(); err != nil {
				t.Fatal(err)
			}
			if group, err := syscall.Getpgid(s.cmd.Process.Pid); err != nil || group != s.cmd.Process.Pid {
				s.cmd.Process.Kill() // Stop could not end it
				t.Fatalf("its group is %d: Ctrl-C would reach it (%v)", group, err)
			}
			var both sync.WaitGroup
			both.Go(s.Stop)
			both.Go(s.Stop)
			both.Wait()
			if err := syscall.Kill(-s.cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("a stopped server's group is still there: %v", err)
			}
			s.Stop() // changes nothing
			if err := s.Check(); err == nil {
				t.Fatal("a stopped server may still get a password")
			}
			if c, err := net.Dial("tcp", strings.TrimPrefix(s.URL, "http://")); err == nil {
				c.Close()
				t.Fatal("it still listens")
			}
		})
	}
}

func TestServerOnASocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "rs-") // t.TempDir may be too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "s")
	o := options(t, "socket", socket)
	o.Socket = socket
	s, err := Start(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if c, err := net.Dial("unix", socket); err != nil || s.URL != "unix://"+socket || s.Check() != nil {
		t.Fatalf("at %s: %v, %v", s.URL, err, s.Check())
	} else {
		c.Close()
	}
	s.Stop()
	if s.Check() == nil {
		t.Error("it is still said to run")
	}
	o = options(t, "socket", socket)
	o.Socket = filepath.Join(dir, strings.Repeat("x", socketMost-len(dir)))
	if s, err := Start(t.Context(), o); err == nil || !strings.Contains(err.Error(), "set TMPDIR to a shorter folder") {
		if err == nil {
			s.Stop()
		}
		t.Errorf("a path too long by one: %v", err)
	}
	if _, err := os.Stat(o.Log); err == nil {
		t.Error("the server was started all the same")
	}
}

func TestServerThatEndsTakesItsGroupAlong(t *testing.T) {
	s := start(t, "leaves")
	s.cmd.Process.Signal(syscall.SIGUSR1)
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("its end went unnoticed")
	}
	endsToo(t, s.o.Log)
}

// endsToo waits for the end of the process that the log names.
func endsToo(t *testing.T, log string) {
	t.Helper()
	text, _ := os.ReadFile(log)
	_, rest, _ := strings.Cut(string(text), "pid ")
	if rest == "" {
		t.Fatalf("no process in %q", text)
	}
	pid, err := strconv.Atoi(strings.Fields(rest)[0])
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); !gone(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("process %d outlived its server", pid)
		}
	}
}

func TestServerThatCannotBeUsed(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, port, _ := net.SplitHostPort(other.Addr().String())
	for _, tc := range []struct{ kind, want string }{
		{"ends", "the Test Server ended while it was starting"},
		{"elsewhere", "port " + port + " is held by another process"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			o := options(t, tc.kind, port)
			s, err := Start(t.Context(), o)
			if err == nil {
				s.Stop()
				t.Fatal("it was taken")
			}
			kept := filepath.Dir(o.Log) + "-server.log"
			if !strings.HasPrefix(err.Error(), tc.want) || !strings.HasSuffix(err.Error(), kept) {
				t.Fatalf("%q, want %q and %s", err, tc.want, kept)
			}
			if _, err := os.Stat(kept); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStartThatIsStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o := options(t, "slow")
	go func() {
		for ctx.Err() == nil {
			if text, _ := os.ReadFile(o.Log); strings.Contains(string(text), "\n") {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	began := time.Now()
	if _, err := Start(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Fatalf("it took %s", took)
	}
	endsToo(t, o.Log)
}

func TestCheckNoticesAClosedPort(t *testing.T) {
	s := start(t, "closes")
	s.cmd.Process.Signal(syscall.SIGUSR1)
	for end := time.Now().Add(5 * time.Second); s.Check() == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a password may still go to a port that nobody has")
		}
	}
}

// A caller that forgets the environment must not hand over this program's.
func TestServerGetsOnlyTheGivenEnvironment(t *testing.T) {
	t.Setenv("A_SECRET_OF_OURS", "x")
	s := start(t, "environment")
	f, err := os.Open(s.o.Log)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, _ := f.Stat(); info.Mode().Perm() != 0o600 {
		t.Fatalf("the log is %v", info.Mode())
	}
	if text, _ := io.ReadAll(f); strings.Contains(string(text), "A_SECRET_OF_OURS") {
		t.Fatalf("the server has it: %s", text)
	}
}

func TestAddress(t *testing.T) {
	o := Options{Name: "Test Server", Prefix: "server on", Scheme: "http"}
	for _, tc := range []struct{ output, address, fault string }{
		{"starting\nserver on http://127.0.0.1:4096\n", "http://127.0.0.1:4096", ""},
		{"\t server on http://[::1]:4096 \r\n", "http://[::1]:4096", ""},
		{"server on http://127.0.0.1:40", "", ""}, // still being written
		{"a server on http://127.0.0.1:4096\n", "", ""},
		{"server on http://0.0.0.0:4096\n", "", "not one on this machine"},
		{"server on http://192.0.2.1:4096\n", "", "not one on this machine"},
		{"server on http://localhost:4096\n", "", "not one on this machine"},
		{"server on ws://127.0.0.1:4096\n", "", "not one on this machine"},
		{"server on http://127.0.0.1:0\n", "", "not one on this machine"},
		{"server on http://127.0.0.1:70000\n", "", "not one on this machine"},
		{"server on http://me@127.0.0.1:4096\n", "", "not one on this machine"},
		{"server on http://127.0.0.1:4096/x\n", "", "not one on this machine"},
		{"server on http://127.0.0.1:1\nserver on http://127.0.0.1:2\n", "", "more than one"},
	} {
		address, _, err := o.address(tc.output)
		if address != tc.address || (err == nil) != (tc.fault == "") || err != nil && !strings.Contains(err.Error(), tc.fault) {
			t.Errorf("%q: %q, %v; want %q, %q", tc.output, address, err, tc.address, tc.fault)
		}
	}
}
