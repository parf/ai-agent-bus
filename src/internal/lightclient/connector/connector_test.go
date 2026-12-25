package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

func TestReconnectRestoresStateAndOnlyReplaysHandshake(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	check(t, c.Deliver(1, []link.Change{change}, channel()))
	f.want(string(channel()) + "\n")
	c.next(link.TypeConfirm)
	outside := link.Change{Key: "outside", Value: []byte("updated")}
	check(t, c.State(outside))
	f.send(call)
	c.expect(call)
	snapshot(t, f.file, "#renamed", "new-token", false)
	check(t, c.socket.Close())
	f.contains(unknown)
	f.contains(unavailable)
	// The next dial waits until accept. Further requests must not wait for it
	// or get queued for the next connection.
	for _, q := range []string{another, ping(3), another} {
		f.send(q)
		f.want(refused(q, "the agent-bus backend is unavailable; reconnecting. A call made meanwhile is not sent: try it again in a few seconds"))
	}
	b, a := f.accept()
	if a.Name != "#renamed" || a.Token.Reveal() != "new-token" {
		t.Fatal("stale session snapshot")
	}
	b.restore(change, outside)
	f.handshake(b, true)
	f.send(another)
	b.expect(another)
	check(t, b.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
	f.evict <- syscall.SIGUSR2
	b.next(link.TypeDetach)
	f.contains("agent-bus: #renamed was taken over by another session") // its name by now
}

func TestPlannedStopDrainsAnswersAndConfirmsBeforeBye(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.send(another)
	c.expect(another)
	check(t, c.Signal(link.TypeStopping))
	c.next(link.TypeQuiet)
	f.send(call)
	f.contains(unavailable)
	check(t, c.Answer(json.RawMessage("2"), []byte(reply)))
	f.want(reply + "\n")
	check(t, c.Deliver(1, []link.Change{change}, channel()))
	f.want(string(channel()) + "\n")
	c.next(link.TypeConfirm)
	check(t, c.Signal(link.TypeBye))
	b, _ := f.accept()
	b.restore(change)
	f.handshake(b, true)
	check(t, b.Message([]byte(`{"method":"notify"}`)))
	f.want("{\"method\":\"notify\"}\n")
}

func TestFaceMarkAndRuntimeEOF(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	path := filepath.Join(filepath.Dir(f.file), "face-"+strconv.Itoa(os.Getpid()))
	data, err := os.ReadFile(path)
	check(t, err)
	info, err := os.Stat(path)
	check(t, err)
	if string(data) != startTime() || info.Mode().Perm() != 0600 {
		t.Fatal("wrong mark")
	}
	check(t, f.input.Close())
	c.next(link.TypeDetach)
	check(t, <-f.done)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("stale mark")
	}
}

func TestForkUsesItsOwnCredentialAndStartsEmpty(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	check(t, c.State(change))
	check(t, c.socket.Close())
	f.contains(unavailable)
	b, a := f.accept()
	if a.Attachment == "" || a.RuntimeID != ownID || a.SessionID != "bound" {
		t.Fatal("missing identity pair")
	}
	path := filepath.Join(filepath.Dir(f.file), "fork-"+ownID+".json")
	snapshot(t, path, "#child", "child-secret", false)
	check(t, b.Refused(link.Refused{Code: link.CodeForked, Text: "../../unrelated"}))
	child, auth := f.accept()
	if auth.Attachment == "" || auth.Attachment == a.Attachment || auth.Name != "#child" || auth.Token.Reveal() != "child-secret" || auth.TakeOver {
		t.Fatal("fork did not switch credentials")
	}
	child.restore()
	f.handshake(child, true)
	parent, err := readSession(f.file, ownID)
	check(t, err)
	if parent.Name != "#parent" || parent.Token.Reveal() != token {
		t.Fatal("parent snapshot changed")
	}
	check(t, child.Signal(link.TypeStopping))
	child.next(link.TypeQuiet)
	check(t, child.Signal(link.TypeBye))
	childID := auth.Attachment
	again, auth := f.accept()
	if auth.Attachment != childID || auth.Name != "#child" {
		t.Fatal("fork returned to parent")
	}
	again.restore()
}

// A server starts its tools before the launcher has the session's name, and one
// started inside a Claude session has that one's id in its environment.
func TestASessionWithAServersTools(t *testing.T) {
	var file string
	f := startWith(t, ownID, false, func(s *session) {
		file, s.await = s.file, true
		check(t, os.Remove(file))
	})
	select {
	case <-f.backend:
		t.Fatal("attached without a session")
	case err := <-f.done:
		t.Fatal("did not wait:", err)
	case <-time.After(150 * time.Millisecond):
	}
	env, err := json.Marshal(map[string]string{"AGENT_BUS_NAME": "#parent", "AGENT_BUS_TOKEN": token, "AGENT_BUS_RUNTIME": "opencode", "AGENT_BUS_ADDR": "/fixture/bus", "AGENT_BUS_SESSION_ID": "bound"})
	check(t, err)
	check(t, os.WriteFile(file+".new", env, 0600))
	check(t, os.Rename(file+".new", file))
	if _, a := f.accept(); a.Name != "#parent" || a.SessionID != "bound" || a.RuntimeID != "" {
		t.Errorf("attached as %q, conversation %q, runtime's own %q", a.Name, a.SessionID, a.RuntimeID)
	}
}

func TestForkFailureDoesNotRetryTheParent(t *testing.T) {
	for _, reason := range []string{"invalid id", "missing file", "forked twice"} {
		t.Run(reason, func(t *testing.T) {
			id := ownID
			if reason == "invalid id" {
				id = "../parent"
			}
			f := start(t, id, false)
			b, _ := f.accept()
			if reason == "forked twice" {
				snapshot(t, filepath.Join(filepath.Dir(f.file), "fork-"+id+".json"), "#new", "new", false)
			}
			check(t, b.Refused(link.Refused{Code: link.CodeForked}))
			if reason == "forked twice" {
				next, _ := f.accept()
				check(t, next.Refused(link.Refused{Code: link.CodeForked}))
			}
			f.send(initialize)
			f.want(refused(initialize, strings.Replace(parentHeld, "#parent", map[bool]string{true: "#new", false: "#parent"}[reason == "forked twice"], 1)))
		})
	}
}

func TestClearDoesNotChangeAnAdmittedName(t *testing.T) {
	f := start(t, ownID, false)
	c, a := f.accept()
	if a.Attachment == "" || a.SessionID == a.RuntimeID || a.Name != "#parent" {
		t.Fatal("initial identity")
	}
	c.restore()
	f.handshake(c, false)
	check(t, c.Signal(link.TypeStopping))
	c.next(link.TypeQuiet)
	check(t, c.Signal(link.TypeBye))
	prev := a.Attachment
	b, a := f.accept()
	if a.Attachment != prev || a.Name != "#parent" || a.Token.Reveal() != token {
		t.Fatal("clear changed a free name")
	}
	b.restore()
}

func TestTakeoverDetaches(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	f.evict <- syscall.SIGUSR2
	c.next(link.TypeDetach)
	f.want(`{"jsonrpc":"2.0","method":"notifications/claude/channel","params":{"content":"agent-bus: ` + parentTaken + `","meta":{"from":"agent-bus"}}}` + "\n")
	for _, q := range []string{call, ping(3), call} {
		f.send(q)
		f.want(refused(q, parentTaken))
	}
}

func TestRefusalNeverPrintsCredentials(t *testing.T) {
	for _, code := range []link.Code{link.CodeProof, link.CodeLevel, link.CodeReplaced} {
		t.Run(string(code), func(t *testing.T) {
			f := start(t, ownID, false)
			c, a := f.accept()
			check(t, c.Refused(link.Refused{Code: code, Text: a.Token.Reveal() + " " + a.Control.Reveal() + " " + a.Attachment}))
			f.send(initialize)
			got := f.read()
			if !json.Valid([]byte(got)) || !strings.Contains(got, "error") || strings.Contains(got, token) || strings.Contains(got, "control-secret") || strings.Contains(got, a.Attachment) {
				t.Fatal("unsafe refusal")
			}
			if code == link.CodeLevel && !strings.Contains(got, "restart") {
				t.Fatal("no upgrade advice")
			}
			if code == link.CodeReplaced && got != refused(initialize, parentTaken) {
				t.Fatalf("a replaced session is told %q", got)
			}
		})
	}
}

func TestSessionFileHasNoAmbientFallback(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "ambient")
	t.Setenv("AGENT_BUS_NAME", "#ambient")
	file := filepath.Join(t.TempDir(), "session")
	for _, data := range []string{`{"AGENT_BUS_NAME":"#test"}`, `{"AGENT_BUS_TOKEN":"secret"}`, `{"AGENT_BUS_TOKEN":"secret"`} {
		check(t, os.WriteFile(file, []byte(data), 0600))
		if _, err := readSession(file, ""); !errors.Is(err, errSession) {
			t.Fatal("accepted incomplete snapshot")
		}
	}
	snapshot(t, file, "#test", "secret", false)
	check(t, os.Symlink(file, file+"-link"))
	if _, err := readSession(file+"-link", ""); !errors.Is(err, errSession) {
		t.Fatal("followed a symlink")
	}
	check(t, os.Chmod(file, 0644))
	if _, err := readSession(file, ""); !errors.Is(err, errSession) {
		t.Fatal("read a public credential")
	}
}

func TestLaunchSurvivesBackendLeavingBeforeAttach(t *testing.T) {
	f := start(t, ownID, false)
	dying, _ := f.accept()
	check(t, dying.socket.Close())
	f.send(initialize)
	ready, _ := f.accept()
	ready.restore()
	ready.expect(initialize)
	check(t, ready.Answer(json.RawMessage("0"), []byte(welcome)))
	f.want(welcome + "\n")
}

func TestCredentialIsReadAfterWaitingForBackend(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	check(t, c.socket.Close())
	f.contains(unavailable)
	// The connector has entered backoff and has no backend yet.
	snapshot(t, f.file, "#fresh", "replacement", false)
	c, a := f.accept()
	if a.Name != "#fresh" || a.Token.Reveal() != "replacement" {
		t.Fatal("sent stale credential after backoff")
	}
	c.restore()
	f.handshake(c, true)
}

func TestTakeoverInterruptsAnUnfinishedDelivery(t *testing.T) {
	f := start(t, ownID, false)
	c := f.live()
	var data bytes.Buffer
	check(t, link.New(&data, link.Backend).Deliver(9, []link.Change{change}, channel()))
	// The peer is still alive but its delivery is one byte short.
	_, err := c.socket.Write(data.Bytes()[:data.Len()-1])
	check(t, err)
	f.evict <- syscall.SIGUSR2
	c.next(link.TypeDetach)
	f.contains(parentTaken)
	f.send(call)
	f.want(refused(call, parentTaken))
}

func TestWaitingForStartupStillReadsEOFAndAnswersTools(t *testing.T) {
	f := start(t, ownID, false)
	f.send(initialize)
	f.send(another)
	f.contains(unavailable)
	check(t, f.input.Close())
	select {
	case err := <-f.done:
		check(t, err)
	case <-time.After(time.Second):
		t.Fatal("still waiting for backend after runtime closed stdin")
	}
}

func TestFailedForkStaysDetachedAndNamesTheConflict(t *testing.T) {
	f := start(t, ownID, true)
	c, _ := f.accept()
	check(t, c.Refused(link.Refused{Code: link.CodeForkFailed, Text: token}))
	for _, request := range []string{initialize, call, another} {
		f.send(request)
		f.want(refused(request, parentHeld))
	}
}

func TestEachConnectorMakesItsOwnAttachmentID(t *testing.T) {
	_, a := start(t, ownID, false).accept()
	_, b := start(t, ownID, false).accept()
	if len(a.Attachment) == 0 || len(a.Attachment) > 128 || a.Attachment == b.Attachment {
		t.Fatal("missing, oversized or shared attachment id")
	}
}

func TestRuntimeExitInterruptsABlockedChannelWrite(t *testing.T) {
	rx, tx, err := os.Pipe()
	check(t, err)
	defer rx.Close()
	defer tx.Close()
	out, err := runtimeOutput(tx)
	check(t, err)
	defer out.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	file := filepath.Join(t.TempDir(), "bus-env.json")
	check(t, os.Chmod(filepath.Dir(file), 0700))
	snapshot(t, file, "#parent", token, false)
	client, server := net.Pipe()
	defer server.Close()
	s := session{file: file, out: out, dial: func() (net.Conn, error) { return client, nil }}
	in, w, err := os.Pipe()
	check(t, err)
	defer in.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, in) }()
	check(t, server.SetDeadline(time.Now().Add(2*time.Second)))
	c := &stub{link.New(server, link.Backend), server, t}
	c.next(link.TypeAttach)
	c.restore()
	body := bytes.Replace(channel(), []byte("xxx"), bytes.Repeat([]byte{'x'}, 2<<20), 1)
	check(t, c.Deliver(1, []link.Change{change}, body))
	// The pipe contains only a prefix when the runtime closes its input.
	check(t, rx.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = rx.Read(make([]byte, 1))
	check(t, err)
	_, err = io.WriteString(w, call+"\n"+another+"\n")
	check(t, err)
	check(t, w.Close())
	c.next(link.TypeDetach)
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(time.Second):
		t.Fatal("runtime exit did not interrupt write")
	}
}

func TestOnlyALauncherThatSaysSoSwitchesAccounts(t *testing.T) {
	file := filepath.Join(t.TempDir(), "bus-env.json")
	for more, want := range map[string]bool{"": false, `,"AGENT_BUS_RESET_ACCOUNT":"0"`: false, `,"AGENT_BUS_RESET_ACCOUNT":"1"`: true} {
		check(t, os.WriteFile(file, []byte(`{"AGENT_BUS_NAME":"#a","AGENT_BUS_TOKEN":"fixture-credential"`+more+`}`), 0600))
		if a, err := readSession(file, ""); err != nil || a.SwitchesAccount != want {
			t.Errorf("%s: %v, %v", more, a.SwitchesAccount, err)
		}
	}
}

func TestTheResetProofIsTheSessionFilesOwnOrNone(t *testing.T) {
	t.Setenv("AGENT_BUS_RESET_PROOF", "another launcher's")
	file := filepath.Join(t.TempDir(), "bus-env.json")
	for more, want := range map[string]string{"": "", `,"AGENT_BUS_RESET_PROOF":"own"`: "own"} {
		check(t, os.WriteFile(file, []byte(`{"AGENT_BUS_NAME":"#a","AGENT_BUS_TOKEN":"fixture-credential"`+more+`}`), 0600))
		if a, err := readSession(file, ""); err != nil || a.ResetProof.Reveal() != want {
			t.Errorf("%s: %q, %v", more, a.ResetProof.Reveal(), err)
		}
	}
}
