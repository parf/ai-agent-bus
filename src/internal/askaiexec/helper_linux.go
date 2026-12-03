package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/sandbox"
	"golang.org/x/sys/unix"
)

const (
	// Channel selector: https://code.claude.com/docs/en/mcp#push-messages-with-channels
	claudeChannel = "plugin:agent-bus@agent-bus-local"
	// Tool selection and permission: https://code.claude.com/docs/en/cli-reference#cli-flags
	claudeBuiltInTools = "WebSearch,WebFetch,Read,Glob,Grep"
	claudeAllowedTools = claudeBuiltInTools + ",mcp__plugin_agent-bus_agent-bus__reply,mcp__plugin_agent-bus_agent-bus__propose"
)

// MaybeRunHelper must be called first in runner main, before initializing
// any runner connection or reading its configuration. The confined arm
// forwards loopback HTTP to the outside egress Unix socket and starts Claude.
func MaybeRunHelper() bool {
	if len(os.Args) < 2 {
		return false
	}
	switch os.Args[1] {
	case hostHelperArg:
		if len(os.Args) < 6 || os.Args[3] != "--" {
			fmt.Fprintln(os.Stderr, "invalid Ask AI host helper arguments")
			return true
		}
		work := os.Args[2]
		if err := runHostHelper(work, os.Args[4:]); err != nil {
			writeStartup(work, err.Error())
			fmt.Fprintln(os.Stderr, err)
		}
	case sandboxHelperArg:
		if len(os.Args) != 4 || !claudeSessionID.MatchString(os.Args[3]) {
			fmt.Fprintln(os.Stderr, "invalid Ask AI sandbox helper arguments")
			return true
		}
		work := os.Args[2]
		if err := runSandboxHelper(work, os.Args[3]); err != nil {
			writeStartup(work, err.Error())
			fmt.Fprintln(os.Stderr, err)
		}
	case nativeHelperArg:
		if len(os.Args) != 4 || (Runtime(os.Args[3]) != Codex && Runtime(os.Args[3]) != OpenCode) {
			fmt.Fprintln(os.Stderr, "invalid Ask AI native helper arguments")
			return true
		}
		work := os.Args[2]
		if err := runAskAIHelper(work, Runtime(os.Args[3]), ""); err != nil {
			writeStartup(work, err.Error())
			fmt.Fprintln(os.Stderr, err)
		}
	default:
		return false
	}
	return true
}

func runHostHelper(work string, args []string) error {
	filter, err := sandbox.Filter()
	if err != nil {
		return fmt.Errorf("Ask AI syscall confinement: %w", err)
	}
	fd, err := os.CreateTemp(work, ".seccomp-")
	if err != nil {
		return fmt.Errorf("opening Ask AI syscall filter: %w", err)
	}
	defer fd.Close()
	if err := os.Remove(fd.Name()); err != nil {
		return fmt.Errorf("unlinking the Ask AI syscall filter: %w", err)
	}
	if _, err := fd.Write(filter); err != nil {
		return fmt.Errorf("writing Ask AI syscall filter: %w", err)
	}
	if _, err := fd.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewinding Ask AI syscall filter: %w", err)
	}

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.ExtraFiles = []*os.File{fd}
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Bubblewrap could not run the confined Ask AI process: %w", err)
	}
	if _, err := os.Stat(filepath.Join(work, "startup")); errors.Is(err, fs.ErrNotExist) {
		return errors.New("Bubblewrap exited before the Ask AI sandbox became ready")
	}
	return nil
}

func runSandboxHelper(work, id string) error {
	return runAskAIHelper(work, "", id)
}

func runAskAIHelper(work string, runtime Runtime, id string) error {
	if err := verifyHostSockets(); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("starting the Ask AI loopback egress forwarder: %w", err)
	}
	defer listener.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	go forwardEgress(ctx, listener)
	proxy := "http://" + listener.Addr().String()
	argv := []string{claudeInside, "--session-id", id, "--channels", claudeChannel,
		"--tools", claudeBuiltInTools, "--allowedTools", claudeAllowedTools}
	noProxy := ""
	label := "Claude"
	if runtime != "" {
		argv = []string{channelInside, "ask-ai-native", string(runtime)}
		noProxy = "127.0.0.1"
		label = string(runtime)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = "/home/ask-ai"
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy, "NO_PROXY="+noProxy,
		"http_proxy="+proxy, "https_proxy="+proxy, "no_proxy="+noProxy)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s inside the Ask AI sandbox: %w", label, err)
	}
	if err := writeStartup(work, "ready"); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return fmt.Errorf("recording Ask AI sandbox readiness: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		fmt.Fprintf(os.Stderr, "%s exited: %v\n", label, err)
	}
	return nil
}

func writeStartup(work, message string) error {
	target := filepath.Join(work, "startup")
	file, err := os.CreateTemp(work, ".startup-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := fmt.Fprintln(file, message)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	// First result wins. A later process exit must not replace readiness or
	// hide an earlier, more specific refusal from the confined helper.
	if err := os.Link(file.Name(), target); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

func verifyHostSockets() error {
	sockets, err := visibleSockets()
	if err != nil {
		return fmt.Errorf("verifying the Ask AI socket boundary: %w", err)
	}
	for _, path := range sockets {
		if path != bridgeInside && path != egressInside {
			return fmt.Errorf("unexpected Unix socket visible inside Ask AI: %s", path)
		}
	}
	if len(sockets) != 2 {
		return errors.New("Ask AI requires exactly the bridge and egress Unix sockets")
	}
	return nil
}

func visibleSockets() ([]string, error) {
	var sockets []string
	err := walkVisible(func(path string, entry fs.DirEntry) error {
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		// readdir reports the placeholder type for a file bind mount.
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSocket != 0 {
			sockets = append(sockets, path)
		}
		return nil
	})
	return sockets, err
}

// Procfs describes this PID namespace. Other mounts are walked as the
// runtime user. A directory we cannot traverse cannot expose a socket.
func walkVisible(visit func(string, fs.DirEntry) error) error {
	return filepath.WalkDir("/", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() && errors.Is(err, fs.ErrPermission) &&
				errors.Is(unix.Access(path, unix.X_OK), fs.ErrPermission) {
				return filepath.SkipDir
			}
			return err
		}
		if path == "/proc" {
			return filepath.SkipDir
		}
		return visit(path, entry)
	})
}

func forwardEgress(ctx context.Context, listener net.Listener) {
	slots := make(chan struct{}, 64)
	for {
		local, err := listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				defer local.Close()
				proxy, err := (&net.Dialer{Timeout: proxyWait}).DialContext(ctx, "unix", egressInside)
				if err != nil {
					return
				}
				defer proxy.Close()
				stop := context.AfterFunc(ctx, func() { local.Close(); proxy.Close() })
				defer stop()
				relay(local, local, proxy)
			}()
		default:
			local.Close()
		}
	}
}
