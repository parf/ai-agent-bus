package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
)

const (
	bridgeKey    = "AGENT_BUS_ASK_AI_BRIDGE"
	adminURL     = "http://127.0.0.1:6782/mcp"
	adminServer  = "agent-bus-ask-ai-admin"
	clientServer = "agent-bus-ask-ai-client"
	adminKey     = "AGENT_BUS_ADMIN_TOKEN"
)

// askAILockWait bounds how long an Ask AI start waits for its own name lock:
// the launcher before frees it as it dies, a moment after the stop.
var askAILockWait = 5 * time.Second

// tellBridge gives the panel a start's refusal over the safe bridge: the
// session the runner made for this start ends with it, and the reason is the
// person's text alone.
func tellBridge(text string) {
	conn, err := net.Dial("unix", os.Getenv(bridgeKey))
	if err != nil {
		return
	}
	defer conn.Close()
	_ = json.NewEncoder(conn).Encode(askai.Packet{Kind: "unavailable", Text: text})
}

// Asked distinguishes a start the runner made from a nested shell.
func Asked() bool {
	return os.Getenv(bridgeKey) != "" && os.Getenv("ASK_AI_CLI") != "" && os.Getenv("AGENT_BUS_SESSION_FILE") == ""
}

func checkedPath(key string) (string, error) {
	path := os.Getenv(key)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("Ask AI needs an absolute %s", key)
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("Ask AI needs an executable %s", key)
	}
	return path, nil
}

// askStart builds the runner's checked start. ctx ends a wait for the name
// lock with the person's stop. The runner has checked every executable, the
// login socket and the name. Never discover another bus, interpreter or
// runtime on PATH.
func askStart(ctx context.Context, kind string, warn func(string)) (*Claim, AskConfig, error) {
	var a AskConfig
	fail := func(err error) (*Claim, AskConfig, error) { return nil, a, err }
	addr, name := os.Getenv("AGENT_BUS_ADDR"), os.Getenv("AGENT_BUS_NAME")
	if !filepath.IsAbs(os.Getenv(bridgeKey)) || !filepath.IsAbs(addr) || !strings.HasPrefix(name, "#bus/ask-ai-") || os.Getenv("AGENT_BUS_TOKEN") != "" || os.Getenv("AGENT_BUS_SESSION_FILE") != "" {
		return fail(errors.New("Ask AI needs the runner's bridge, account socket and bus name"))
	}
	key := strings.ToUpper(kind)
	bin, err := checkedPath(key + "_BIN")
	if err != nil {
		return fail(err)
	}
	a.Program = []string{bin}
	if _, ok := os.LookupEnv(key + "_INTERPRETER"); ok {
		interp, err := checkedPath(key + "_INTERPRETER")
		if err != nil {
			return fail(err)
		}
		a.Program = []string{interp, bin}
	}
	cli, err := checkedPath("ASK_AI_CLI")
	if err != nil {
		return fail(err)
	}
	mcp, err := checkedPath("ASK_AI_MCP")
	if err != nil {
		return fail(err)
	}
	entry := os.Getenv("ASK_AI_MCP_ENTRY")
	if entry != "mcp" && !filepath.IsAbs(entry) {
		return fail(errors.New("Ask AI needs the runner's person MCP"))
	}
	home, err := Home()
	if err != nil {
		return fail(err)
	}
	c, err := NewClaim(kind, addr, home)
	if err != nil {
		return fail(err)
	}
	lose := func(err error) (*Claim, AskConfig, error) {
		c.Owner.Close()
		return fail(err)
	}
	// The session's one name: the start before may still be dying and hold
	// its lock for a moment. Wait for that lock, a few seconds at most; past
	// the wait, the panel hears the claim's own refusal over the bridge.
	until := time.Now().Add(askAILockWait)
	for {
		ok, err := c.Locks.Lock(nameLock(name))
		if err != nil {
			return lose(err)
		}
		if ok {
			break
		}
		if !until.After(time.Now()) {
			err := errors.New(launchedRefusal)
			tellBridge(err.Error())
			return lose(err)
		}
		select {
		case <-ctx.Done():
			return lose(ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
	c.AskAI, c.Explicit, c.Warn = true, name, warn
	a.Dir, a.Warn = c.Cwd, warn
	a.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "AGENT_BUS_") || strings.HasPrefix(v, "ASK_AI_") || strings.HasPrefix(v, "AB_TAB_TITLE=")
	})
	a.Env = append(a.Env, "PATH="+filepath.Dir(cli)+":"+os.Getenv("PATH"))
	if os.Getenv("ASK_AI_NO_SYSTEM_ADMIN_MCP") == "1" {
		a.Env = append(a.Env, "AGENT_BUS_ADDR="+addr)
	}
	a.ServerEnv = slices.Concat(a.Env, loopbackDirect(a.Env))
	a.client = personCommand(mcp, entry)
	return c, a, nil
}

// Only these fixed values may appear on a command line. In particular the
// runtime's environment may contain provider keys and server passwords.
func personCommand(program, entry string) []string {
	cmd := []string{"/usr/bin/env", "-i"}
	for _, key := range []string{"HOME", "PATH", "USER", "LOGNAME", "XDG_RUNTIME_DIR", "AGENT_BUS_ADDR", "AGENT_BUS_ASK_AI_POSTS"} {
		if v := os.Getenv(key); v != "" {
			cmd = append(cmd, key+"="+v)
		}
	}
	return append(cmd, "LANG=C.UTF-8", "AGENT_BUS_MCP_PERSON=1", program, entry)
}

// Check the listener before asking the person's own account socket for a
// token. A user install never sends its credential to the system admin MCP.
func (a *AskConfig) admin(ctx context.Context, c *Claim) {
	if os.Getenv("ASK_AI_NO_SYSTEM_ADMIN_MCP") == "1" {
		return
	}
	if !adminListener(ctx) {
		a.Warn("Ask AI has no admin MCP: listener not verified")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	who, err := c.Owner.Who(ctx)
	if err == nil && who != "" {
		if token, err := c.Owner.Token(ctx, who); err == nil && len(strings.Fields(token)) == 1 && strings.TrimSpace(token) == token {
			a.ServerEnv = append(a.ServerEnv, adminKey+"="+token)
			a.hasAdmin = true
			return
		}
	}
	a.Warn("Ask AI has no admin MCP: the bus gave no token for you")
}

func adminListener(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		// The Mac installation trusts loopback. Detect the service without a token.
		req, _ := http.NewRequestWithContext(ctx, "POST", adminURL, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		res, err := new(http.Transport).RoundTrip(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode == 401 && strings.EqualFold(strings.TrimSpace(res.Header.Get("WWW-Authenticate")), "Bearer")
	case "linux":
		out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "-p", "User", "--value", "agent-bus-admin-mcp.service").Output()
		if err != nil {
			return false
		}
		u, err := user.Lookup(strings.TrimSpace(string(out)))
		if err != nil {
			return false
		}
		tcp, err := os.ReadFile("/proc/net/tcp")
		return err == nil && adminOwned(string(tcp), u.Uid)
	}
	return false
}

func adminOwned(tcp, uid string) bool {
	found := false
	for line := range strings.SplitSeq(tcp, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" || f[1] != "0100007F:1A7E" && f[1] != "00000000:1A7E" {
			continue
		}
		if len(f) < 8 || f[7] != uid {
			return false
		}
		found = true
	}
	return found
}

func encoded(v any) string { b, _ := json.Marshal(v); return string(b) }

func (a *AskConfig) nativeTools() {
	const opts = `,enabled=true,tool_timeout_sec=330,default_tools_approval_mode="approve"}`
	a.CodexArgs = []string{"-c", "mcp_servers." + clientServer + "={command=" + encoded(a.client[0]) + ",args=" + encoded(a.client[1:]) + opts}
	a.OpenCodeMCP = map[string]any{clientServer: map[string]any{"type": "local", "command": a.client, "environment": map[string]string{}}}
	if a.hasAdmin {
		a.CodexArgs = append(a.CodexArgs, "-c", "mcp_servers."+adminServer+"={url="+encoded(adminURL)+",bearer_token_env_var="+encoded(adminKey)+opts, "-c", "shell_environment_policy.set."+adminKey+`=""`)
		a.OpenCodeMCP[adminServer] = map[string]any{"type": "remote", "url": adminURL, "headers": map[string]string{"Authorization": "Bearer {env:" + adminKey + "}"}}
	}
}

// Only an explicit signed-out answer warrants a prompt. If the probe fails
// or times out, let the runtime handle its own authentication.
func (a AskConfig) signInRequired(ctx context.Context, kind string) bool {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	args := []string{"login", "status"}
	if kind == "opencode" {
		args = []string{"auth", "list", "--format", "json"}
	}
	cmd := exec.CommandContext(ctx, a.Program[0], slices.Concat(a.Program[1:], args)...)
	cmd.Env, cmd.Dir, cmd.WaitDelay = a.Env, a.Dir, 200*time.Millisecond
	if kind == "codex" {
		out, err := cmd.CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		return ctx.Err() == nil && ok && exit.ExitCode() == 1 && strings.TrimSpace(string(out)) == "Not logged in"
	}
	out, err := cmd.Output()
	var rows []struct{ Connections []struct{ Type string } }
	if err != nil || json.Unmarshal(out, &rows) != nil || rows == nil {
		return false
	}
	for _, row := range rows {
		if row.Connections == nil {
			return false
		}
		for _, c := range row.Connections {
			if c.Type == "" || c.Type == "credential" {
				return false
			}
		}
	}
	return true
}
