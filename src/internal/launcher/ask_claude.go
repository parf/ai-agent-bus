package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/parf/ai-agent-bus/internal/capabilities"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

// AskClaude uses the ordinary session claim and plugin. The plugin's
// connector serves only the runner bridge, never an agent inbox.
func AskClaude(args []string) int {
	f := NewForeground()
	defer f.Close()
	c, a, err := askStart(f.ctx, "claude", f.Warn)
	if err != nil {
		f.Fail(err.Error())
		return 1
	}
	defer c.Owner.Close()
	start, err := NewAskAIStart(args, nil, false, c.Explicit)
	if err != nil {
		f.Fail(err.Error())
		c.Locks.Close()
		return 1
	}
	home, _ := Home()
	own := os.Getenv("CLAUDE_CONFIG_DIR")
	dir := ConfigHome(own, home)
	cli := os.Getenv("ASK_AI_CLI")
	runtime := &Claude{program: a.Program, env: a.Env, home: dir, person: home, cwd: c.Cwd, account: Account{ConfigDir: own}, start: start, transcripts: ProjectDir(dir, c.Cwd)}
	c.Start = start
	c.Ready = runtime.Ready(cli, f.Warn)
	a.admin(f.ctx, c)
	runtime.more = append(a.ServerEnv, "AGENT_BUS_FACE=light", bridgeKey+"="+os.Getenv(bridgeKey))
	if docs := filepath.Join(filepath.Dir(cli), "../docs"); existsFile(filepath.Join(docs, "00-overview.md")) {
		runtime.more = append(runtime.more, "AGENT_BUS_ASK_AI_DOCS="+docs)
	}
	runtime.askFlags, runtime.settings, err = a.claudeFlags(filepath.Join(filepath.Dir(c.Bindings.dir), "ask-ai"))
	if err != nil {
		f.Fail(err.Error())
		c.Locks.Close()
		return 1
	}
	return f.Run(c, "", runtime)
}

func existsFile(file string) bool { _, err := os.Stat(file); return err == nil }

const personCLI = "env -u AGENT_BUS_TOKEN -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_NAME agent-bus"

func (a AskConfig) claudeFlags(dir string) ([]string, string, error) {
	list, err := capabilities.Load()
	if err != nil {
		return nil, "", err
	}
	allow := []string{"mcp__plugin_agent-bus_agent-bus__reply"}
	for _, c := range list.Capabilities {
		if c.AIOffered() {
			allow = append(allow, "mcp__"+adminServer+"__"+strings.ReplaceAll(c.ID, ".", "_"))
		}
	}
	var deny []string
	for _, tool := range mcp.Names() {
		full := "mcp__" + clientServer + "__" + tool
		if slices.Contains([]string{"ab_receipt", "ab_rename", "ab_tab_title", "ab_reset"}, tool) {
			deny = append(deny, full)
		} else {
			allow = append(allow, full)
		}
	}
	allow = append(allow, "mcp__"+clientServer+"__post_to_panel")
	for _, verb := range strings.Fields("status ls help logs holders may-send register ack done unsubscribe group lock try-lock extend config call send reply publish schedule kv bigfile release manage unregister stop token secret enrol consume run cli") {
		allow = append(allow, "Bash("+personCLI+" "+verb+":*)")
	}
	deny = append(deny, "Bash(agent-bus --addr:*)", "Bash(agent-bus --addr=*)")
	servers := map[string]any{clientServer: map[string]any{"type": "stdio", "command": a.client[0], "args": a.client[1:]}}
	if a.hasAdmin {
		servers[adminServer] = map[string]any{"type": "http", "url": adminURL, "headers": map[string]string{"Authorization": "Bearer ${" + adminKey + "}"}}
	}
	flags := []string{"--allowedTools", strings.Join(allow, ","), "--disallowedTools", strings.Join(deny, ","), "--no-chrome", "--mcp-config", encoded(map[string]any{"mcpServers": servers}), "--channels", "plugin:agent-bus@agent-bus-local"}
	settings := encoded(map[string]any{"permissions": map[string]any{"defaultMode": "auto", "allow": allow, "deny": deny}, "skipAutoPermissionPrompt": true})
	file := filepath.Join(dir, "settings.json")
	if err := privateSettings(dir, file, settings); err != nil {
		a.Warn("Ask AI starts without its settings file: " + err.Error())
		file = settings // inline, so terminal hooks can still merge their settings
	}
	flags = append(flags, "--settings", file)
	return flags, file, nil
}

func privateSettings(dir, file, settings string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || !ok || int(owner.Uid) != os.Getuid() || st.Mode().Perm()&0077 != 0 {
		return errors.New("Ask AI settings require a private directory owned by this account")
	}
	return writeState(file, []byte(settings+"\n"))
}
