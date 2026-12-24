package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// relayedNode is a daemon on a real database with every way a message can go:
// straight into a queue, on through a one-slot Deliver-To, and as copies of a
// publication.
func relayedNode(t *testing.T) *node {
	t.Helper()
	n := startNode(t, filepath.Join(t.TempDir(), "bus.db"))
	for _, r := range []protocol.Record{
		{Name: "direct@h", Kind: protocol.KindQueue},
		{Name: "behind@h", Kind: protocol.KindQueue, Allow: []string{"source@h"}},
		{Name: "source@h", Kind: protocol.KindQueue, Subs: []string{"behind@h"}},
		{Name: "#one@h", Kind: protocol.KindAgent, Allow: []string{"feed@h"}},
		{Name: "#two@h", Kind: protocol.KindAgent, Allow: []string{"feed@h"}},
		{Name: "feed@h", Kind: protocol.KindPubSub, Subs: []string{"#one@h", "#two@h"}},
	} {
		r.Owner = "admin@h"
		if _, err := n.bus.Register(r); err != nil {
			t.Fatalf("%s: %v", r.Name, err)
		}
	}
	return n
}

func (n *node) as(who, method, path, body string) (int, string) {
	n.t.Helper()
	token, err := n.tokens.Issue(who)
	if err != nil {
		n.t.Fatal(err)
	}
	return send(n.srv, token, method, path, body, "")
}

// stop is the daemon's graceful stop: its queues are written, then it is gone.
func (n *node) stop() {
	n.t.Helper()
	if err := n.bus.FlushQueues(true); err != nil {
		n.t.Fatal(err)
	}
	if err := n.st.Close(); err != nil {
		n.t.Fatal(err)
	}
}

// onDisk runs do on the database of a daemon that is not running.
func onDisk(t *testing.T, path string, do func(*sql.DB)) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	do(db)
}

// waiting is every waiting message as the database holds it: queue, then body.
func waiting(t *testing.T, path string) (out []string) {
	t.Helper()
	onDisk(t, path, func(db *sql.DB) {
		r, err := db.QueryContext(context.Background(), `SELECT queue, body FROM messages ORDER BY queue, seq`)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		for r.Next() {
			var queue, body string
			if err := r.Scan(&queue, &body); err != nil {
				t.Fatal(err)
			}
			out = append(out, queue+" "+body)
		}
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
	})
	return out
}

// member is the field as a delivered message spells it, "absent" without one.
func member(t *testing.T, message string) string {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(message), &fields); err != nil {
		t.Fatalf("not a message: %s", message)
	}
	if v, there := fields["relayed"]; there {
		return string(v)
	}
	return "absent"
}

// A sender may state relayed as a boolean or null. true is kept: the answer to
// the send, the stored message and the delivered one have it, on through a
// Deliver-To and in every copy too. false and null are a send without it.
func TestARelayedFieldIsKept(t *testing.T) {
	inboxes := map[string][]string{"direct@h": {"direct@h"}, "source@h": {"behind@h"}, "feed@h": {"#one@h", "#two@h"}}
	for value, kept := range map[string]string{"true": "true", "false": "absent", "null": "absent"} {
		t.Run(value, func(t *testing.T) {
			n := relayedNode(t)
			var want []string
			for _, to := range slices.Sorted(maps.Keys(inboxes)) {
				code, answer := n.as("admin@h", "POST", "/send", fmt.Sprintf(`{"to":%q,"body":"work","relayed":%s}`, to, value))
				if code != 200 {
					t.Fatalf("to %s: %d %s", to, code, answer)
				}
				if got := member(t, answer); got != kept {
					t.Errorf("the answer of a send to %s has relayed %s", to, got)
				}
				want = append(want, inboxes[to]...)
			}
			n.stop()
			var held []string
			for _, row := range waiting(t, n.path) {
				queue, body, _ := strings.Cut(row, " ")
				held = append(held, queue)
				if got := member(t, body); got != kept {
					t.Errorf("the message stored for %s has relayed %s", queue, got)
				}
			}
			slices.Sort(want)
			if !slices.Equal(held, want) {
				t.Fatalf("messages wait in %v, want one in each of %v", held, want)
			}
			n = startNode(t, n.path)
			defer n.st.Close()
			for _, inbox := range want {
				code, message := n.as("admin@h", "GET", "/consume?wait=0s&inbox="+strings.Replace(inbox, "#", "%23", 1), "")
				if code != 200 {
					t.Fatalf("reading %s: %d %s", inbox, code, message)
				}
				if got := member(t, message); got != kept {
					t.Errorf("the message delivered from %s has relayed %s", inbox, got)
				}
			}
		})
	}
}

// A reader that already waits is handed the message without passing a queue.
func TestARelayedFieldIsHandedToAWaitingReader(t *testing.T) {
	n := relayedNode(t)
	defer n.st.Close()
	type answer struct {
		code int
		body string
	}
	read := make(chan answer, 1)
	go func() {
		code, body := n.as("admin@h", "GET", "/consume?wait=10s&inbox=direct@h", "")
		read <- answer{code, body}
	}()
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if r, _ := n.bus.Lookup("admin@h", "direct@h"); r.Readers != nil && *r.Readers == 1 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no reader waits on direct@h")
		}
	}
	if code, body := n.as("admin@h", "POST", "/send", `{"to":"direct@h","body":"work","relayed":true}`); code != 200 {
		t.Fatalf("the send: %d %s", code, body)
	}
	if got := <-read; got.code != 200 || member(t, got.body) != "true" {
		t.Fatalf("the waiting reader got %d %s", got.code, got.body)
	}
}

// What the daemon writes itself is its own text: its answer to a message with
// the field has none, and neither has the copy of a log line that such a
// message wrote, nor what a schedule sends.
func TestTheDaemonsOwnMessagesHaveNoRelayedField(t *testing.T) {
	n := relayedNode(t)
	defer n.st.Close()
	if err := n.bus.EstablishDaemonAgent("node.example"); err != nil {
		t.Fatal(err)
	}
	defer n.srv.ServeDaemonAgent(context.Background())()
	for _, ask := range []string{`"body":"version"`, `"ask":"help"`, `"body":"sub add direct@h #one@h"`, `"body":"write #one@h alert words","wait":"5s"`} {
		if code, body := n.as("admin@h", "POST", "/send", `{"to":"#bus",`+ask+`,"relayed":true}`); code != 200 {
			t.Fatalf("%s: %d %s", ask, code, body)
		}
		code, message := n.as("admin@h", "GET", "/consume?wait=5s", "")
		if code != 200 || member(t, message) != "absent" {
			t.Errorf("the answer to %s: %d %s", ask, code, message)
		}
	}
	if code, message := n.as("admin@h", "GET", "/consume?wait=0s&inbox=direct@h", ""); code != 200 || !strings.Contains(message, "words") || member(t, message) != "absent" {
		t.Errorf("the copy of a log line: %d %s", code, message)
	}
	code, body := n.as("admin@h", "POST", "/schedule/add", `{"record":"direct@h","in":"1h","target":"behind@h","body":"work"}`)
	var added struct{ Schedule struct{ ID string } }
	if json.Unmarshal([]byte(body), &added); code != 200 {
		t.Fatalf("add: %d %s", code, body)
	}
	if code, body := n.as("admin@h", "POST", "/schedule/run", `{"id":"`+added.Schedule.ID+`"}`); code != 200 || !strings.Contains(body, `"sent"`) {
		t.Fatalf("run: %d %s", code, body)
	}
	if code, message := n.as("admin@h", "GET", "/consume?wait=0s&inbox=behind@h", ""); code != 200 || member(t, message) != "absent" {
		t.Errorf("a schedule's message: %d %s", code, message)
	}
}

func TestARelayedFieldOfAnotherTypeIsMalformed(t *testing.T) {
	n := relayedNode(t)
	defer n.st.Close()
	for _, value := range []string{`"true"`, `""`, `1`, `0`, `[]`, `{}`, `[true]`} {
		code, answer := n.as("admin@h", "POST", "/send", `{"to":"direct@h","body":"work","relayed":`+value+`}`)
		if code != 400 || !strings.Contains(answer, `"malformed"`) {
			t.Errorf("relayed %s: %d %s, want 400 malformed", value, code, answer)
		}
	}
	if r, _ := n.bus.Lookup("admin@h", "direct@h"); r.Queued != 0 {
		t.Errorf("%d refused messages wait", r.Queued)
	}
}

// One that waits in stored data stays as it is: it is loaded, written again
// with its queue, and delivered with the field.
func TestARelayedMessageInStoredDataIsKept(t *testing.T) {
	n := relayedNode(t)
	if code, body := n.as("admin@h", "POST", "/send", `{"to":"direct@h","body":"first"}`); code != 200 {
		t.Fatalf("the first send: %d %s", code, body)
	}
	n.stop()
	onDisk(t, n.path, func(db *sql.DB) {
		done, err := db.Exec(`UPDATE messages SET body = json_set(body, '$.relayed', json('true'))`)
		if err != nil {
			t.Fatal(err)
		}
		if changed, _ := done.RowsAffected(); changed != 1 {
			t.Fatalf("%d stored messages were given the field, want 1", changed)
		}
	})
	n = startNode(t, n.path)
	// A second message makes the daemon write the whole queue again.
	if code, body := n.as("admin@h", "POST", "/send", `{"to":"direct@h","body":"second"}`); code != 200 {
		t.Fatalf("the second send: %d %s", code, body)
	}
	n.stop()
	held := waiting(t, n.path)
	if len(held) != 2 {
		t.Fatalf("%d messages wait, want 2: %v", len(held), held)
	}
	n = startNode(t, n.path)
	defer n.st.Close()
	for i, want := range []struct{ body, relayed string }{{"first", "true"}, {"second", "absent"}} {
		_, row, _ := strings.Cut(held[i], " ")
		if got := member(t, row); got != want.relayed {
			t.Errorf("the %s message is stored with relayed %s, want %s", want.body, got, want.relayed)
		}
		code, message := n.as("admin@h", "GET", "/consume?wait=0s&inbox=direct@h", "")
		if code != 200 || !strings.Contains(message, `"body":"`+want.body+`"`) {
			t.Fatalf("read %d: %d %s, want the %s message", i, code, message, want.body)
		}
		if got := member(t, message); got != want.relayed {
			t.Errorf("the %s message is delivered with relayed %s, want %s", want.body, got, want.relayed)
		}
	}
}
