package askaiexec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/sandbox"
)

const (
	bridgeInside     = "/run/ask-ai/channel.sock"
	egressInside     = "/run/ask-ai/egress.sock"
	profileInside    = "/home/ask-ai/.claude"
	runtimeInside    = "/run/ask-ai/runtime"
	claudeInside     = "/opt/ask-ai/claude"
	channelInside    = "/opt/ask-ai/agent-bus-mcp"
	helperInside     = "/opt/ask-ai/runner"
	hostHelperArg    = "--agent-bus-ask-ai-host-helper"
	sandboxHelperArg = "--agent-bus-ask-ai-sandbox-helper"
	startupWait      = 12 * time.Second
)

var claudeSessionID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var sessionName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var tmuxID = regexp.MustCompile(`^\$[0-9]+$`)

// Launch starts a detached, confined tmux session. Cancel ctx to stop the
// session. The supplied tmux socket is reserved for Ask AI, outside Claude.
func Launch(ctx context.Context, opts Options) (*Process, error) {
	return launch(ctx, opts, publicEgress(), managedSettingsPath, readManagedMetadata)
}

func launch(ctx context.Context, opts Options, policy egressPolicy, managedPath string,
	readManaged func(string) (managedMetadata, error)) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var managed ports.Overlay
	var err error
	if opts.Runtime == "" {
		managed, err = managedSettingsMount(managedPath, readManaged)
		if err != nil {
			return nil, err
		}
	}
	opts, err = checkOptions(opts)
	if err != nil {
		return nil, err
	}
	tmux, err := trustedTool("tmux")
	if err != nil {
		return nil, err
	}
	bwrap, err := trustedTool("bwrap")
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locating the Ask AI helper executable: %w", err)
	}

	stage, err := os.MkdirTemp(filepath.Dir(opts.TmuxSocket), ".ask-ai-")
	if err != nil {
		return nil, fmt.Errorf("creating private Ask AI runtime: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cleanup := func() error {
		cancel()
		return os.RemoveAll(stage)
	}
	handedOff := false
	defer func() {
		if !handedOff {
			cleanup()
		}
	}()

	work := filepath.Join(stage, "w")
	if err := os.Mkdir(work, 0700); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", filepath.Join(stage, "e"))
	if err != nil {
		return nil, fmt.Errorf("creating Ask AI egress socket: %w", err)
	}
	go serveEgress(ctx, listener, policy)

	if opts.Runtime != "" {
		if err := writeNativePolicy(stage, opts); err != nil {
			return nil, err
		}
	}
	wrapped, err := sandboxCommand(opts, bwrap, self, work, listener.Addr().String(), managed)
	if err != nil {
		return nil, err
	}
	connection := tmuxSession{program: tmux, socket: opts.TmuxSocket, work: work}
	start, stop := context.WithTimeout(ctx, startupWait)
	defer stop()
	argv := []string{"new-session", "-d", "-P", "-F", "#{session_id}", "-s", opts.TmuxSession,
		self, hostHelperArg, work, "--"}
	out, err := connection.run(start, append(argv, wrapped...)...)
	if err != nil {
		return nil, fmt.Errorf("starting the detached Ask AI tmux session: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	connection.id = strings.TrimSpace(string(out))
	if !tmuxID.MatchString(connection.id) {
		return nil, errors.New("tmux did not return a valid Ask AI session ID")
	}
	if err := connection.waitReady(start); err != nil {
		connection.close()
		return nil, err
	}

	process := &Process{done: make(chan struct{}), cancel: cancel}
	go func() {
		connection.wait(ctx)
		killErr := connection.close()
		listener.Close()
		process.finish(errors.Join(killErr, cleanup()))
	}()
	handedOff = true
	return process, nil
}

type tmuxSession struct {
	program string
	socket  string
	work    string
	id      string
}

// Pass the program and its arguments as separate argv to tmux. tmux uses
// direct execution for multiple arguments, without evaluating a shell line.
func (s tmuxSession) run(ctx context.Context, args ...string) ([]byte, error) {
	argv := append([]string{"-f", "/dev/null", "-S", s.socket}, args...)
	cmd := exec.CommandContext(ctx, s.program, argv...)
	cmd.Dir = s.work
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + s.work, "TERM=xterm-256color", "LANG=C.UTF-8"}
	return cmd.CombinedOutput()
}

func (s tmuxSession) waitReady(ctx context.Context) error {
	deadline := time.NewTicker(25 * time.Millisecond)
	defer deadline.Stop()
	for {
		data, err := os.ReadFile(filepath.Join(s.work, "startup"))
		if err == nil {
			switch string(data) {
			case "ready\n":
				return nil
			default:
				return fmt.Errorf("Ask AI sandbox startup refused: %s", strings.TrimSpace(string(data)))
			}
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("reading Ask AI sandbox readiness: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Ask AI sandbox did not become ready: %w", ctx.Err())
		case <-deadline.C:
		}
	}
}

func (s tmuxSession) wait(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			check, cancel := context.WithTimeout(ctx, time.Second)
			_, err := s.run(check, "has-session", "-t", s.id)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (s tmuxSession) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := s.run(ctx, "kill-session", "-t", s.id)
	if err == nil || strings.Contains(string(out), "can't find session") ||
		strings.Contains(string(out), "no server running") || strings.Contains(string(out), "failed to connect to server") {
		return nil
	}
	return fmt.Errorf("stopping Ask AI tmux session %s: %w (%s)", s.id, err, strings.TrimSpace(string(out)))
}

func trustedTool(name string) (string, error) {
	// The command search is independent of the runner's session environment.
	for _, dir := range []string{"/usr/bin", "/bin"} {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("Ask AI requires %s in /usr/bin or /bin", name)
}

func checkOptions(opts Options) (Options, error) {
	runtime, executable, profilePath, ordinary, err := runtimePaths(&opts)
	if err != nil {
		return Options{}, err
	}
	if opts.Runtime == "" && !claudeSessionID.MatchString(opts.ClaudeSessionID) {
		return Options{}, errors.New("invalid Ask AI Claude session ID")
	}
	if !sessionName.MatchString(opts.TmuxSession) {
		return Options{}, errors.New("invalid Ask AI tmux session name")
	}
	for _, value := range []struct{ label, path string }{
		{runtime + " executable", *executable}, {runtime + " profile", profilePath},
		{"bridge socket", opts.BridgeSocket}, {"tmux socket", opts.TmuxSocket}, {"channel entry", opts.ChannelEntry},
	} {
		if !filepath.IsAbs(value.path) || filepath.Clean(value.path) != value.path || strings.ContainsAny(value.path, "\r\n\x00") {
			return Options{}, fmt.Errorf("Ask AI %s requires an absolute, clean path", value.label)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Options{}, fmt.Errorf("reading the runner's User home for profile isolation: %w", err)
	}
	profile, err := filepath.EvalSymlinks(profilePath)
	if err != nil {
		return Options{}, fmt.Errorf("reading the dedicated %s profile: %w", runtime, err)
	}
	canonicalHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		// Services may use a non-existent HOME. Only include existing aliases.
		canonicalHome = filepath.Clean(home)
	}
	for _, avoid := range []string{home, canonicalHome, opts.BridgeSocket, opts.TmuxSocket} {
		if within(profile, avoid) {
			return Options{}, fmt.Errorf("Ask AI requires a dedicated %s profile separate from the User home and host sockets", runtime)
		}
	}
	for _, dir := range ordinary {
		path := filepath.Join(canonicalHome, dir)
		if within(profile, path) || within(path, profile) {
			return Options{}, fmt.Errorf("Ask AI cannot mount its ordinary %s profile", runtime)
		}
	}
	if profile != profilePath {
		return Options{}, fmt.Errorf("Ask AI %s profile path must not traverse symlinks", runtime)
	}
	if err := userDirectory(runtime+" profile", profile, 0077); err != nil {
		return Options{}, err
	}
	if err := userDirectory("tmux socket directory", filepath.Dir(opts.TmuxSocket), 0022); err != nil {
		return Options{}, err
	}
	if opts.TmuxSocket == opts.BridgeSocket {
		return Options{}, errors.New("Ask AI tmux and bridge sockets must differ")
	}
	info, err := os.Lstat(opts.BridgeSocket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return Options{}, errors.New("Ask AI bridge path must name an existing Unix socket")
	}
	for _, path := range []*string{executable, &opts.ChannelEntry} {
		resolved, err := filepath.EvalSymlinks(*path)
		if err != nil {
			return Options{}, fmt.Errorf("resolving Ask AI executable %s: %w", *path, err)
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return Options{}, fmt.Errorf("Ask AI executable is not an executable regular file: %s", *path)
		}
		*path = resolved
	}
	return opts, nil
}

func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimRight(dir, "/")+"/")
}

func userDirectory(label, path string, deny fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("reading Ask AI %s: %w", label, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&deny != 0 || !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("Ask AI %s must be a real private directory owned by the runner user: %s", label, path)
	}
	return nil
}

func sandboxCommand(opts Options, bwrap, self, work, egress string, managed ports.Overlay) ([]string, error) {
	overlay := []ports.Overlay{
		{Src: opts.BridgeSocket, Dst: bridgeInside}, {Src: egress, Dst: egressInside},
		{Src: opts.ChannelEntry, Dst: channelInside}, {Src: self, Dst: helperInside},
	}
	if opts.Runtime == "" {
		overlay = append(overlay, ports.Overlay{Src: opts.ClaudePath, Dst: claudeInside})
	} else {
		overlay = append(overlay, ports.Overlay{Src: opts.NativePath, Dst: "/opt/ask-ai/" + string(opts.Runtime)},
			ports.Overlay{Src: filepath.Join(filepath.Dir(work), "knowledge.md"), Dst: nativeGuide})
	}
	if managed.Src != "" {
		overlay = append(overlay, managed)
	}
	// Programs, dynamic libraries, terminal data and TLS roots. The stock
	// runner's whole /usr would also expose /usr/local and local data.
	for _, path := range []string{"/usr/bin", "/usr/lib", "/usr/lib64", "/usr/share/terminfo", "/usr/share/ca-certificates",
		"/usr/share/pki", "/etc/ssl/certs", "/etc/pki/ca-trust/extracted", "/etc/pki/tls/certs"} {
		if _, err := os.Stat(path); err == nil {
			overlay = append(overlay, ports.Overlay{Src: path, Dst: path})
		}
	}
	child := []string{helperInside, sandboxHelperArg, work, opts.ClaudeSessionID}
	if opts.Runtime != "" {
		child = []string{helperInside, nativeHelperArg, work, string(opts.Runtime)}
	}
	args := (sandbox.Bwrap{}).Wrap(ports.Job{
		Argv: child, Work: work, Over: overlay, Seccomp: true,
	})
	args[0] = bwrap
	mount := slices.Index(args, "/usr")
	if mount < 1 || mount+1 >= len(args) || args[mount-1] != "--ro-bind" || args[mount+1] != "/usr" {
		return nil, errors.New("Ask AI could not narrow the shared Bubblewrap /usr mount")
	}
	args = slices.Delete(args, mount-1, mount+2)
	end := slices.Index(args, "--")
	if end < 0 {
		return nil, errors.New("Ask AI could not locate the shared Bubblewrap command boundary")
	}
	sinks, err := SinkBinds(opts.Runtime, opts.ClaudeConfigDir, profileInside)
	if opts.Runtime != "" {
		sinks, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	env := append(append([]string{
		"--unshare-user", "--disable-userns", "--clearenv",
		"--bind", opts.ClaudeConfigDir, profileInside,
	}, sinks...),
		"--perms", "0700", "--dir", runtimeInside,
		"--setenv", "PATH", "/usr/bin:/bin",
		"--setenv", "HOME", "/home/ask-ai",
		"--setenv", "XDG_RUNTIME_DIR", runtimeInside,
		"--setenv", "CLAUDE_CONFIG_DIR", profileInside,
		"--setenv", "AGENT_BUS_ASK_AI_BRIDGE", bridgeInside,
		// T-72 requires the legacy handshake for Claude channels.
		// https://code.claude.com/docs/en/env-vars#variables
		"--setenv", "MCP_PROTOCOL_NEGOTIATION", "legacy",
		"--setenv", "TERM", "xterm-256color",
		"--setenv", "LANG", "C.UTF-8",
		// https://code.claude.com/docs/en/env-vars#variables
		"--setenv", "DISABLE_TELEMETRY", "1",
		"--setenv", "DISABLE_AUTOUPDATER", "1",
		"--setenv", "DISABLE_ERROR_REPORTING", "1",
		"--setenv", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1",
		"--setenv", "ENABLE_CLAUDEAI_MCP_SERVERS", "false",
	)
	if opts.Runtime != "" {
		if env, err = nativeSandboxEnv(opts, work); err != nil {
			return nil, err
		}
	}
	return slices.Insert(args, end, env...), nil
}
