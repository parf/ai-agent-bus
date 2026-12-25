package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/api"
	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/sandbox"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// The source agent, client and dependency must all be outside /usr: its
// blanket system-program bind otherwise conceals a missing checkout read.
func TestGitBundledBunAnswersWithTheDefaultSandbox(t *testing.T) {
	checkoutBunAgent(t, "slack")
}

func TestGitBundledTelegramAnswersWithTheDefaultSandbox(t *testing.T) {
	checkoutBunAgent(t, "telegram")
}

func TestGitBundledNCTalkAnswersWithTheDefaultSandbox(t *testing.T) {
	checkoutBunAgent(t, "nc-talk")
}

func checkoutBunAgent(t *testing.T, agent string) {
	t.Helper()
	if err := sandbox.ProbeBwrap(); err != nil {
		reason := fmt.Sprintf("SKIP %s: checkout Bun proof requires bubblewrap: %v", t.Name(), err)
		fmt.Fprintln(os.Stderr, reason)
		t.Skip(reason)
	}
	root := checkoutProofRoot(t)
	if strings.HasPrefix(root, "/usr/") {
		t.Fatal("checkout Bun proof must be outside /usr")
	}
	src := filepath.Join(root, "src")
	writeFile(t, filepath.Join(root, ".git"), "gitdir: fixture\n")
	writeFile(t, filepath.Join(src, "go.mod"), "module fixture\n")
	for _, path := range []string{"agents/slack", "agents/telegram", "agents/nc-talk", "agents/shared", "clients/typescript/src", "internal/version"} {
		if err := os.CopyFS(filepath.Join(src, path), os.DirFS(filepath.Join("..", "..", path))); err != nil {
			t.Fatal(err)
		}
	}
	// The pack's marker file sits beside the agents (src/agents/VERSION); each agent reports the version in its own agent.json.
	if err := os.MkdirAll(filepath.Join(src, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join("..", "..", "agents", "VERSION")); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(filepath.Join(src, "agents", "VERSION"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	// Copy the actual runtime dependency, never a link back into /usr and
	// never a precompiled bundle that could hide the client's import graph.
	dependency := filepath.Join("..", "..", "clients", "typescript", "node_modules", "lossless-json")
	if err := os.CopyFS(filepath.Join(src, "clients", "typescript", "node_modules", "lossless-json"), os.DirFS(dependency)); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "runner")
	writeFile(t, filepath.Join(host, "agents.json"), fmt.Sprintf(`{%q:{"enabled":true}}`, agent))
	r := &runner{ctx: context.Background(), host: host, agents: filepath.Join(host, "agent.d"), bundled: filepath.Join(src, "agents"), say: io.Discard}
	list, err := loadSources(r.sources(), host)
	if err != nil {
		t.Fatal(err)
	}
	var in installed
	for _, candidate := range list {
		if candidate.Key == agent {
			in = candidate
		}
	}
	if in.Key != agent || in.Refused != "" || !in.enabled() || in.Agent.Serves != "itself" {
		t.Fatalf("enabled source %s: %+v", agent, in)
	}
	box, why := r.sandboxFor(in)
	if why != "" || box.Name() != "bwrap" {
		t.Fatalf("default sandbox: %v %s", box, why)
	}

	// The provider lives INSIDE the child's isolated network namespace. The
	// bus uses a bound Unix socket; there is no shared network or host route.
	const provider = "http://127.0.0.1:34567"
	b := core.New()
	if err := b.EstablishDaemon("owner@h", nil); err != nil {
		t.Fatal(err)
	}
	if err := b.Persistence(memory.NewState()); err != nil {
		t.Fatal(err)
	}
	const name = "#fixture@h"
	if _, err := b.Register(protocol.Record{Name: name, Kind: protocol.KindAgent, Owner: "owner@h", Allow: []string{"@owner"}}); err != nil {
		t.Fatal(err)
	}
	secret := "SLACK_BOT_TOKEN=fixture\nSLACK_APP_TOKEN=fixture-app\nSLACK_API_URL=" + provider + "\n"
	expected := "checkout_fixture on local_fixture (" + provider + ")"
	if agent == "telegram" {
		secret = "TELEGRAM_BOT_TOKEN=fixture\nTELEGRAM_API_URL=" + provider + "\n"
		expected = "@checkout_fixture (id 123)"
	}
	config := `{}`
	if agent == "nc-talk" {
		secret = "TALK_USER=checkout_fixture\nTALK_APP_PASSWORD=fixture\n"
		config = `{"server":"` + provider + `"}`
		expected = "checkout_fixture (Fixture) on " + provider + ": Nextcloud 35.0.4, Talk 25.0.10"
	}
	if _, err := b.SetSecret(name, "owner@h", secret); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Configure(name, "owner@h", []byte(config)); err != nil {
		t.Fatal(err)
	}
	tokens, err := auth.Load(memory.NewTokens())
	if err != nil {
		t.Fatal(err)
	}
	server := api.New(b, tokens, "owner@h")
	t.Cleanup(server.Close)
	token, err := tokens.Issue(name)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(shortSocketDir(t), "bus.sock")
	listener, err := listenTestUnix(t, socket)
	if err != nil {
		t.Fatal(err)
	}
	bus := &http.Server{Handler: server.Handler(), ConnContext: api.ConnContext}
	go bus.Serve(listener)
	t.Cleanup(func() { bus.Close() })
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	r.addr = socket
	work := filepath.Join(host, "work", agent)
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	bootstrap := filepath.Join(work, "provider-and-agent.ts")
	writeFile(t, bootstrap, fmt.Sprintf(`
const originalFetch = globalThis.fetch;
globalThis.fetch = (input, ...rest) => {
  const url = new URL(input instanceof Request ? input.url : String(input));
  if (url.hostname !== "127.0.0.1" || url.port !== "34567") {
    console.error("non-local provider attempted: refused by J54 fixture");
    process.exit(70);
  }
  return originalFetch(input, ...rest);
};
const fake = Bun.serve({hostname:"127.0.0.1", port:34567, async fetch(request) {
  const path = new URL(request.url).pathname;
  if (path === "/auth.test") return Response.json({ok:true,user:"checkout_fixture",user_id:"U1",team:"local_fixture",team_id:"T1",url:"http://127.0.0.1:34567"});
  if (path === "/users.list") return Response.json({ok:true,members:[]});
  if (path === "/conversations.list") return Response.json({ok:true,channels:[]});
  if (path === "/apps.connections.open") return Response.json({ok:false,error:"fixture_socket_disabled"});
  if (path === "/botfixture/getMe") return Response.json({ok:true,result:{id:123,username:"checkout_fixture"}});
  if (path === "/botfixture/getUpdates") {
    await Bun.sleep(100);
    return Response.json({ok:true,result:[]});
  }
  if (path === "/ocs/v2.php/cloud/user") return Response.json({ocs:{data:{id:"checkout_fixture",displayname:"Fixture"}}});
  if (path === "/ocs/v2.php/cloud/capabilities") return Response.json({ocs:{data:{version:{string:"35.0.4"},capabilities:{spreed:{version:"25.0.10"}}}}});
  if (path === "/ocs/v2.php/apps/spreed/api/v4/room") return Response.json({ocs:{data:[]}}, {headers:{"X-Nextcloud-Talk-Modified-Before":"1700000000"}});
  console.error("unexpected local provider request"); process.exit(71);
}});
process.on("SIGTERM", () => fake.stop(true));
await import(%q);
`, filepath.Join(src, "agents", agent, agent+".ts")))
	// Only the fixture bootstrap changes the command: it imports the actual
	// bundled source, with its unmodified imports and bus serve loop.
	s := &served{in: in, name: name, bus: &client{http: &http.Client{Transport: transport}, base: "http://unix", token: token}, dir: r.codeDir(in), work: work, cmd: "bun " + bootstrap, box: box, net: false, jail: &jail{}}
	k := &keeper{r: r, s: s, token: token}
	cmd, _, err := k.command()
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "bun-output")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		k.signalOne(cmd, s.jail, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			k.signalOne(cmd, s.jail, syscall.SIGKILL)
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Error("sandboxed Bun process was not reaped")
			}
		}
	})
	sent, err := b.Send(protocol.Envelope{From: "owner@h", To: name, Body: "whoami", Topic: "checkout", Tag: "bun"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var answer protocol.Envelope
	answers, acks := 0, 0
	for {
		message, err := b.ConsumeAs(ctx, "owner@h", "owner@h", "checkout", "bun", true, false)
		if err != nil {
			diagnostic, _ := os.ReadFile(logPath)
			t.Fatalf("real checkout Bun must answer through its sandbox: %v; output: %s", err, diagnostic)
		}
		if message.Receipt == "ack" {
			acks++
			continue
		}
		answers++
		answer = message
		break
	}
	if answers != 1 || acks != 1 || answer.From != name || answer.Re != sent.ID || !strings.Contains(answer.Body, expected) {
		t.Fatalf("one real source-agent answer to its request: answers=%d acks=%d sent=%s answer=%+v", answers, acks, sent.ID, answer)
	}
	quiet, stop := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer stop()
	if extra, err := b.ConsumeAs(quiet, "owner@h", "owner@h", "checkout", "bun", true, false); err == nil {
		t.Fatalf("sandboxed Bun answered twice: %+v", extra)
	}
}
