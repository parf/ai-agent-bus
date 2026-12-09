package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A later list wins a name an earlier one set, in place: the agent's PATH
// beats the runner's, and the runner's stamp of the sender beats an env file.
func TestTheChildsEnvironmentLetsTheLaterLayerWin(t *testing.T) {
	got := mergeEnv(
		[]string{"PATH=/usr/bin", "HOME=/h"},
		[]string{"PATH=/opt/agent/bin", "AGENT_BUS_FROM=spoof"},
		[]string{"AGENT_BUS_FROM=alice@h"},
	)
	if strings.Join(got, " ") != "PATH=/opt/agent/bin HOME=/h AGENT_BUS_FROM=alice@h" {
		t.Fatalf("merged %q", got)
	}
}

// Two installed agents that come to one name are both refused, by name,
// rather than served as one with the other's command.
func TestTwoAgentsWithOneNameAreBothRefused(t *testing.T) {
	// A daemon that refuses everything: a start that got past the check
	// would be refused for another reason, and the assertion below says so.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fixture: no daemon here", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := &client{http: srv.Client(), base: srv.URL}
	r := &runner{realm: "h", served: map[string]*served{}, say: io.Discard, bus: c}
	r.installed = []installed{
		{Key: "a", Dir: "a", Agent: agentFile{Command: "x"}, Host: hostEntry{Name: "#same@h"}},
		{Key: "b", Dir: "b", Agent: agentFile{Command: "y"}, Host: hostEntry{Name: "#same@h"}},
	}
	r.serve(context.Background())
	for _, in := range r.installed {
		if !strings.Contains(in.Refused, "#same@h is also the name of") {
			t.Errorf("%s: refused %q", in.Key, in.Refused)
		}
	}
	if len(r.served) != 0 {
		t.Fatalf("served %d", len(r.served))
	}
}

// The runner takes an agent's token only from the register that created it,
// keeps it to itself, and is answered as before by the kept one after a
// restart; a name that exists with no kept token is refused by name, with how
// to hand it over (runner M.10).
func TestTheRunnerClaimsOnlyWhatItCreated(t *testing.T) {
	registered := map[string]bool{"#theirs@h": true}
	owners := map[string]string{"#moved@h": "bob@h"} // alice@h's otherwise
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tok := req.Header.Get("X-Agent-Bus-Token")
		switch req.URL.Path {
		case "/lookup":
			owner := owners[req.URL.Query().Get("name")]
			if owner == "" {
				owner = "alice@h"
			}
			io.WriteString(w, `{"owner":"`+owner+`"}`)
		case "/status":
			io.WriteString(w, `{"you":"`+strings.TrimPrefix(tok, "tok-")+`"}`)
		case "/manage":
			if !strings.HasPrefix(tok, "tok-#") {
				t.Error("tag refresh must act as the served agent")
			}
			io.WriteString(w, `{}`)
		case "/register":
			var rec struct{ Name string }
			json.NewDecoder(req.Body).Decode(&rec)
			if req.Header.Get("If-None-Match") != "*" {
				t.Errorf("register of %s is not create-only", rec.Name)
			}
			if registered[rec.Name] {
				http.Error(w, `{"error":"that name is already registered"}`, http.StatusPreconditionFailed)
				return
			}
			registered[rec.Name] = true
			io.WriteString(w, `{"name":"`+rec.Name+`","token":"tok-`+rec.Name+`"}`)
		default:
			http.Error(w, "fixture", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	r := &runner{realm: "h", host: t.TempDir(), say: io.Discard, person: "alice@h",
		bus: &client{http: srv.Client(), base: srv.URL, token: "tok-#runner/alice@h"}}

	tok, err := r.claim(installed{Key: "mine"}, "#mine@h")
	if err != nil || tok != "tok-#mine@h" {
		t.Fatalf("creating #mine@h: %q %v", tok, err)
	}
	st, err := os.Stat(r.tokenFile("#mine@h"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the kept token: %v %v", st, err)
	}
	// Restarted: the record exists now, and the kept token is what serves it.
	if again, err := r.claim(installed{Key: "mine"}, "#mine@h"); err != nil || again != tok {
		t.Fatalf("after a restart #mine@h: %q %v", again, err)
	}
	// Somebody's agent the runner never created: refused, never taken.
	if got, err := r.claim(installed{Key: "theirs"}, "#theirs@h"); err == nil || got != "" ||
		!strings.Contains(err.Error(), "#theirs@h exists and its token is not kept here") ||
		!strings.Contains(err.Error(), "agent-bus token '#theirs@h' into "+r.tokenFile("#theirs@h")) {
		t.Fatalf("an agent it did not create: %q %v", got, err)
	}
	// Handed over, it is served; a token that is somebody else's is not.
	if err := keep(r.tokenFile("#theirs@h"), "tok-#theirs@h"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "theirs"}, "#theirs@h"); err != nil || got != "tok-#theirs@h" {
		t.Fatalf("handed over: %q %v", got, err)
	}
	if err := keep(r.tokenFile("#theirs@h"), "tok-#other@h"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.claim(installed{Key: "theirs"}, "#theirs@h"); err == nil || !strings.Contains(err.Error(), "is not its any more") {
		t.Fatalf("a kept token that is another's: %v", err)
	}
	// A kept token that still answers, for an agent now somebody else's:
	// not this runner's to serve (review ri-M10 P2-1).
	if err := keep(r.tokenFile("#moved@h"), "tok-#moved@h"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.claim(installed{Key: "moved"}, "#moved@h"); err == nil || !strings.Contains(err.Error(), "#moved@h is bob@h's now, not alice@h's") {
		t.Fatalf("a transferred agent's kept token: %v", err)
	}
}

// A runner started with its person's own token refuses to run: it is the
// person's agent, never the person (runner M.10).
func TestTheRunnerIsNeverItsPerson(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		io.WriteString(w, `{"you":"alice@h"}`)
	}))
	defer srv.Close()
	r := &runner{say: io.Discard, bus: &client{http: srv.Client(), base: srv.URL, token: "alice"}}
	if err := r.become(); err == nil || !strings.Contains(err.Error(), "alice@h is a person, not a runner") {
		t.Fatalf("started as alice@h: %v", err)
	}
}

// An agent's limits are the host's over the built ones; a malformed one, or a
// need above them, refuses the agent by name rather than running it unbounded.
func TestAnAgentsLimitsAreTheHostsAndBoundItsNeeds(t *testing.T) {
	al, why := limitsFor(installed{})
	if why != "" || al.cgroup.Memory != 512<<20 || al.cgroup.Processes != 64 || al.files != 1024 || al.cgroup.CPU != 0 || al.disk != 1<<30 {
		t.Fatalf("built limits: %+v %q", al, why)
	}
	host := installed{Host: hostEntry{Limits: &limits{Memory: "1G", CPU: "150%", Processes: 8, Files: 64, IOWeight: 20, Disk: "10M"}}}
	al, why = limitsFor(host)
	if why != "" || al.cgroup.Memory != 1<<30 || al.cgroup.CPU != 150 || al.cgroup.Processes != 8 || al.cgroup.IOWeight != 20 || al.files != 64 || al.disk != 10<<20 {
		t.Fatalf("host limits: %+v %q", al, why)
	}
	for _, tc := range []struct {
		in   installed
		want string
	}{
		{installed{Host: hostEntry{Limits: &limits{Memory: "lots"}}}, "limits.memory"},
		{installed{Host: hostEntry{Limits: &limits{CPU: "2"}}}, "limits.cpu"},
		{installed{Host: hostEntry{Limits: &limits{IOWeight: 20000}}}, "limits.io_weight"},
		{installed{Host: hostEntry{Limits: &limits{Disk: "a lot"}}}, "limits.disk"},
		{installed{Agent: agentFile{Needs: &needs{Memory: "2G"}}}, "it needs 2G of memory"},
		{installed{Agent: agentFile{Needs: &needs{Memory: "2G"}}, Host: hostEntry{Limits: &limits{Memory: "1G"}}}, "it needs 2G of memory"},
	} {
		if _, why := limitsFor(tc.in); !strings.Contains(why, tc.want) {
			t.Errorf("%+v: refused %q, want %q", tc.in.Host.Limits, why, tc.want)
		}
	}
	if _, why := limitsFor(installed{Agent: agentFile{Needs: &needs{Memory: "2G"}}, Host: hostEntry{Limits: &limits{Memory: "4G"}}}); why != "" {
		t.Errorf("a need within its limit was refused: %q", why)
	}
}

// A work directory over its soft limit is said by name, its size and limit
// in the reason; one under it, or with no limit, is not.
func TestAWorkDirectoryOverItsDiskLimitIsSaid(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/bigfile", make([]byte, 3000), 0o600); err != nil {
		t.Fatal(err)
	}
	if why := overDisk(dir, 2000); !strings.Contains(why, "holds 3000 bytes, over its disk limit of 2000") {
		t.Errorf("over: %q", why)
	}
	if why := overDisk(dir, 4000); why != "" {
		t.Errorf("under: %q", why)
	}
	if why := overDisk(dir, 0); why != "" {
		t.Errorf("no limit: %q", why)
	}
}

// A name registered bare and its own-realm spelling are one record: a token
// that answers bare serves the qualified name, kept under the bare file name,
// and a token kept before under the @realm file name still loads (SN1).
func TestAKeptTokenServesTheBareAndTheRealmSpelling(t *testing.T) {
	// The daemon's records, and its lookup: the exact name, else the
	// record holding its other spelling in realm h.
	records := map[string]bool{"#bare": true, "#old@h": true, "#imap/parf@comfi.com": true}
	lookups, written := 0, []string(nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tok := req.Header.Get("X-Agent-Bus-Token")
		switch req.URL.Path {
		case "/lookup":
			lookups++
			n := req.URL.Query().Get("name")
			if !records[n] {
				if b, ok := strings.CutSuffix(n, "@h"); ok && records[b] && !strings.Contains(b, "@") {
					n = b
				} else if records[n+"@h"] && !strings.Contains(n, "@") {
					n += "@h"
				} else {
					http.Error(w, `{"error":"no such name"}`, http.StatusNotFound)
					return
				}
			}
			script := ""
			if n == "#old" {
				script = `,"script":"exec /old/run.sh"`
			}
			io.WriteString(w, `{"name":"`+n+`","owner":"alice@h"`+script+`}`)
		case "/status":
			io.WriteString(w, `{"you":"`+strings.TrimPrefix(tok, "tok-")+`"}`)
		case "/manage", "/register":
			var body struct{ Name string }
			json.NewDecoder(req.Body).Decode(&body)
			written = append(written, req.URL.Path+" "+body.Name)
			io.WriteString(w, `{}`)
		default:
			http.Error(w, "fixture", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	r := &runner{realm: "h", pairs: true, host: t.TempDir(), say: io.Discard, person: "alice@h",
		bus: &client{http: srv.Client(), base: srv.URL, token: "tok-#runner/alice@h"}}
	if got, want := r.tokenFile("#bare@h"), filepath.Join(r.host, "tokens", "%23bare"); got != want {
		t.Fatalf("token file %s, not %s", got, want)
	}
	// Registered bare, its token answers #bare: it serves #bare@h.
	if err := keep(r.tokenFile("#bare@h"), "tok-#bare"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "bare"}, "#bare@h"); err != nil || got != "tok-#bare" {
		t.Fatalf("a bare-registered agent: %q %v", got, err)
	}
	// The record's name and its Owner come from one answer.
	lookups = 0
	if why := r.stillServes(r.bus.as("tok-#bare"), "#bare@h"); why != "" || lookups != 1 {
		t.Fatalf("still serves #bare@h: %q after %d lookups", why, lookups)
	}
	// Kept before under the @realm file name, by either spelling of the token.
	for _, tok := range []string{"tok-#old@h", "tok-#old"} {
		delete(records, "#old@h")
		delete(records, "#old")
		records[strings.TrimPrefix(tok, "tok-")] = true
		old := filepath.Join(r.host, "tokens", "%23old@h")
		if err := keep(old, tok); err != nil {
			t.Fatal(err)
		}
		if r.tokenFile("#old@h") != old {
			t.Fatalf("the @realm token file is not read: %s", r.tokenFile("#old@h"))
		}
		written = nil
		if got, err := r.claim(installed{Key: "old"}, "#old@h"); err != nil || got != tok {
			t.Fatalf("a token kept under the @realm file name, %s: %q %v", tok, got, err)
		}
		// Its tags and its stale script are written under the name its record
		// holds: the other spelling would be refused as a second record.
		want := []string{"/manage " + strings.TrimPrefix(tok, "tok-")}
		if tok == "tok-#old" {
			want = append(want, "/register #old")
		}
		if !slices.Equal(written, want) {
			t.Fatalf("%s: written %q, want %q", tok, written, want)
		}
	}
	// Both kept: the bare file is read, and the @realm one is named as ignored.
	var said strings.Builder
	r.say = &said
	if err := keep(filepath.Join(r.host, "tokens", "%23bare@h"), "tok-#stale"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "bare"}, "#bare@h"); err != nil || got != "tok-#bare" {
		t.Fatalf("both token files kept: %q %v", got, err)
	}
	if !strings.Contains(said.String(), "%23bare@h is ignored") {
		t.Fatalf("the ignored @realm token file is not said: %q", said.String())
	}
	r.say = io.Discard
	// Asked by its bare name, the old @realm file is still found.
	if r.tokenFile("#old") != filepath.Join(r.host, "tokens", "%23old@h") {
		t.Fatalf("a bare name misses its @realm token file: %s", r.tokenFile("#old"))
	}
	// Two records holding the two spellings are two agents, even of one
	// Owner: each token serves only its own (core/spelling.go resolve).
	records["#two"], records["#two@h"] = true, true
	if err := keep(r.tokenFile("#two@h"), "tok-#two"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "two"}, "#two@h"); err == nil || got != "" {
		t.Fatalf("#two@h took the token of the record #two: %q %v", got, err)
	}
	if why := r.stillServes(r.bus.as("tok-#two"), "#two@h"); why == "" {
		t.Fatal("#two's token still serves the record #two@h")
	}
	if err := keep(r.tokenFile("#two@h"), "tok-#two@h"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "two"}, "#two@h"); err != nil || got != "tok-#two@h" {
		t.Fatalf("#two@h's own token: %q %v", got, err)
	}
	// An instance holding an "@" keeps its full name: without the realm it
	// would be another realm's record, whose token must never serve it.
	in := "#imap/parf@comfi.com@h"
	if r.bare(in) != in {
		t.Fatalf("%s compared as #imap/parf@comfi.com: bare %q", in, r.bare(in))
	}
	if got := r.tokenFile(in); got != filepath.Join(r.host, "tokens", url.PathEscape(in)) {
		t.Fatalf("%s keeps its token under %s", in, got)
	}
	if err := keep(filepath.Join(r.host, "tokens", url.PathEscape("#imap/parf@comfi.com")), "tok-#imap/parf@comfi.com"); err != nil {
		t.Fatal(err)
	}
	if got, err := r.claim(installed{Key: "imap/parf@comfi.com"}, in); err == nil || got != "" {
		t.Fatalf("%s took another record's token: %q %v", in, got, err)
	}
}

// The runner names its own agents bare only where the daemon holds the two
// spellings as one record, which it asks the daemon at start; elsewhere a
// bare and a qualified name are two records and are never taken for one (SN1).
func TestTheRunnerGoesBareOnlyWhereTheDaemonPairs(t *testing.T) {
	paired, broken, nameless := true, false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/status":
			io.WriteString(w, `{"you":"#runner","realm":"h"}`)
		case "/lookup":
			n := req.URL.Query().Get("name")
			if nameless && n == "#runner@h" {
				io.WriteString(w, `{"owner":"alice@h"}`)
				return
			}
			if broken && n == "#runner@h" {
				http.Error(w, `{"error":"the store is busy"}`, http.StatusServiceUnavailable)
				return
			}
			if (n == "#runner@h" || n == "#runner") && paired {
				io.WriteString(w, `{"name":"#runner","owner":"alice@h"}`)
				return
			}
			if n == "#runner" {
				io.WriteString(w, `{"name":"#runner","owner":"alice@h"}`)
				return
			}
			http.Error(w, `{"error":"no such name"}`, http.StatusNotFound)
		default:
			http.Error(w, "fixture", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	for _, pair := range []bool{true, false} {
		paired = pair
		r := &runner{host: t.TempDir(), say: io.Discard, bus: &client{http: srv.Client(), base: srv.URL, token: "tok"}}
		if err := r.become(); err != nil {
			t.Fatal(err)
		}
		// A runner registered bare learns its realm from the bus.
		if r.realm != "h" || r.pairs != pair {
			t.Fatalf("paired %v: realm %q, pairs %v", pair, r.realm, r.pairs)
		}
		// A bare runner names its agents bare either way.
		if got := r.agentName(installed{Key: "ai"}); got != "#ai" {
			t.Fatalf("paired %v: #ai named %s", pair, got)
		}
		// Its token file is the bare one only where the two spellings are one record.
		want := map[bool]string{true: "%23ai", false: url.PathEscape("#ai@h")}[pair]
		if got := r.tokenFile("#ai@h"); got != filepath.Join(r.host, "tokens", want) {
			t.Fatalf("paired %v: #ai@h's token file %s", pair, got)
		}
	}
	// A daemon that fails the question, rather than answering no such name,
	// fails the start, so the runner starts again and asks again.
	broken = true
	r := &runner{host: t.TempDir(), say: io.Discard, bus: &client{http: srv.Client(), base: srv.URL, token: "tok"}}
	if err := r.become(); err == nil || !strings.Contains(err.Error(), "the store is busy") {
		t.Fatalf("a failed pairing question: %v, pairs %v", err, r.pairs)
	}
	// So does a found record that names none.
	broken, nameless = false, true
	r = &runner{host: t.TempDir(), say: io.Discard, bus: &client{http: srv.Client(), base: srv.URL, token: "tok"}}
	if err := r.become(); err == nil || !strings.Contains(err.Error(), "named no valid record") {
		t.Fatalf("a pairing answer naming no record: %v, pairs %v", err, r.pairs)
	}
	// A runner in its realm keeps that realm for its agents where the daemon
	// does not pair, and drops it where it does.
	q := &runner{name: "#runner@h", realm: "h"}
	if got := q.agentName(installed{Key: "ai"}); got != "#ai@h" {
		t.Fatalf("unpaired qualified runner: #ai named %s", got)
	}
	q.pairs = true
	if got := q.agentName(installed{Key: "ai"}); got != "#ai" {
		t.Fatalf("paired qualified runner: #ai named %s", got)
	}
	// An agent registered before SN1, whose only kept token is the old
	// @realm file, keeps its record's spelling until it is migrated.
	q.host = t.TempDir()
	if err := keep(filepath.Join(q.host, "tokens", "%23old@h"), "tok"); err != nil {
		t.Fatal(err)
	}
	if got := q.agentName(installed{Key: "old"}); got != "#old@h" {
		t.Fatalf("an unmigrated agent: #old named %s", got)
	}
	if err := keep(filepath.Join(q.host, "tokens", "%23old"), "tok"); err != nil {
		t.Fatal(err)
	}
	if got := q.agentName(installed{Key: "old"}); got != "#old" {
		t.Fatalf("a migrated agent: #old named %s", got)
	}
}
