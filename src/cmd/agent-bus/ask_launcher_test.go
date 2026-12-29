package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher/asktest"
)

// A stand-in Claude starts the installed plugin command, performs its
// handshake, refuses a stale reply id, then answers the panel question.
func TestAskAIClaudeLauncher(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	b := asktest.Start(t, "claude", py)
	cli := filepath.Join(b.Home, "agent-bus")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	write := func(file, text string) string {
		t.Helper()
		path := filepath.Join(b.Home, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	write("agent-bus", `#!/bin/sh
test "$1" = connector || exit 13
export AB_SESSION_FILE_ARGS=connector
exec "$TEST_EXE" -test.run=^TestSessionFileMainFixture$
`)
	data, _ := json.Marshal(map[string]any{"agent-bus-local": map[string]any{"source": map[string]string{"path": root}}})
	write(".claude/plugins/known_marketplaces.json", string(data))
	write(".claude/plugins/installed_plugins.json", `{"plugins":{"agent-bus@agent-bus-local":[{}]}}`)
	script := write("standin.py", `import sys, os, json, subprocess
args = sys.argv
assert 'fixture' not in ' '.join(args)
assert '--no-chrome' in args and args[args.index('--permission-mode')+1]=='auto'
assert os.environ['AGENT_BUS_TOKEN']=='fixture' and 'ASK_AI_CLI' not in os.environ
assert 'AGENT_BUS_RESET_PROOF' not in os.environ
assert 'AGENT_BUS_ADMIN_TOKEN' not in os.environ
assert 'AGENT_BUS_MCP_PERSON=1' in args[args.index('--mcp-config')+1]
settings=json.load(open(args[args.index('--settings')+1]))
assert settings['skipAutoPermissionPrompt']
assert 'Bash(agent-bus --addr=*)' in settings['permissions']['deny']
assert 'mcp__plugin_agent-bus_agent-bus__reply' in settings['permissions']['allow']
server=json.load(open(os.environ['MANIFEST']))['mcpServers']['agent-bus']
p=subprocess.Popen([server['command']]+server['args'],env={**os.environ,**server['env']},stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
def send(method,id=None,params={}):
    q=dict(jsonrpc="2.0",method=method,params=params)
    if id: q['id']=id
    print(json.dumps(q),file=p.stdin,flush=True)
    if id: return json.loads(p.stdout.readline())['result']
hello=send('initialize',1,{'protocolVersion':'2025-11-25'})
assert 'claude/channel' in hello['capabilities']['experimental']
assert 'reply_id' in hello['instructions'] and 'post_to_panel' in hello['instructions']
send('notifications/initialized')
assert [t['name'] for t in send('tools/list',2)['tools']]==['reply']
event=json.loads(p.stdout.readline())['params']
assert event['content']=='question'
def reply(i,key):
    return send('tools/call',i,dict(name='reply',arguments=dict(reply_id=key,text='answer')))
assert reply(3,'stale')['isError']
assert not reply(4,event['meta']['reply_id']).get('isError')
p.stdin.close()
assert p.wait(timeout=5)==0
`)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSessionFileMainFixture$")
	cmd.Dir = b.Home
	cmd.Env = append(b.Env, "CLAUDE_INTERPRETER="+py, "CLAUDE_BIN="+script, "TEST_EXE="+exe, "ASK_AI_CLI="+cli, "MANIFEST="+filepath.Join(root, "plugin/.claude-plugin/plugin.json"), "AB_SESSION_FILE_FIXTURE=1", "AB_SESSION_FILE_ARGS="+strings.Join([]string{"launcher", "claude", "--session-id", "01234567-1234-1234-1234-0123456789ab"}, "\x1f"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	b.Exchange(t, "", "question", "answer")
}
