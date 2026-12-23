package askai

import (
	"runtime"
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func TestRunnerNameTakesTheLoginRuleOfItsSystem(t *testing.T) {
	const realm = "node.example"
	longest := "j" + strings.Repeat(".smith", 5) // 31 characters, the most a macOS login takes here
	for _, tc := range []struct {
		goos, person, want string
	}{
		{"linux", "alice", "#runner/alice-user@" + realm},
		{"darwin", "alice", "#runner/alice-user@" + realm},
		{"darwin", "john.smith", "#runner/john.smith-user@" + realm},
		{"darwin", "j.2", "#runner/j.2-user@" + realm},
		{"darwin", "j.", "#runner/j.-user@" + realm},
		{"darwin", "a..b", "#runner/a..b-user@" + realm},
		{"darwin", "a.-b", "#runner/a.-b-user@" + realm},
		{"darwin", "a-.b", "#runner/a-.b-user@" + realm},
		{"darwin", longest, "#runner/" + longest + "-user@" + realm},
		{"linux", "john.smith", ""},
		{"darwin", longest + "x", ""},
		{"darwin", ".john", ""},
		{"darwin", "John.Smith", ""},
		{"darwin", "john smith", ""},
		{"darwin", "john/smith", ""},
		{"darwin", "john@smith", ""},
		{"darwin", "", ""},
	} {
		got := RunnerNameOn(tc.goos, tc.person, realm)
		if got != tc.want {
			t.Errorf("the %s runner of %q = %q, want %q", tc.goos, tc.person, got, tc.want)
		}
		if got == "" {
			continue
		}
		// Every name handed out is one the bus keeps as written.
		n, err := protocol.ParseName(got)
		if err != nil || !n.Is(got) || len(got) > 64 || n.Realm != realm {
			t.Errorf("%q is not a bus name kept as written in %s: %+v, %v", got, realm, n, err)
		}
	}
	if len(longest) != 31 {
		t.Fatalf("the longest login here has %d characters", len(longest))
	}
	// A runner registered bare is named bare, and found among the records.
	if got := RunnerNameOn("linux", "alice", ""); got != "#runner/alice-user" {
		t.Errorf("the bare runner of alice = %q", got)
	}
	if got, err := FindRunner("alice", []protocol.Record{{Name: "#runner/alice-user", Owner: "alice", Kind: protocol.KindAgent}}); runtime.GOOS == "linux" && (err != nil || got != "#runner/alice-user") {
		t.Errorf("a bare-registered runner is not found: %q %v", got, err)
	}
	// A realm that pushes the name past the bus limit gives no runner, never a cut name.
	if got := RunnerNameOn("darwin", longest, strings.Repeat("r", 20)); got != "" {
		t.Errorf("a runner name over the bus limit was handed out: %q (%d)", got, len(got))
	}
}

// The face's stop on sign-out is an action the runner takes, alone.
func TestAskAIStopDecodesAloneAsTheFaceSendsIt(t *testing.T) {
	if req, err := Decode(`ask-ai {"action":"stop"}`); err != nil || req.Action != Stop {
		t.Fatalf("stop = %+v, %v", req, err)
	}
	if req, err := Decode(`ask-ai {"action":"stop","job_id":"` + testJobID + `"}`); err != nil || req.JobID != testJobID {
		t.Fatalf("stop of one question = %+v, %v", req, err)
	}
	for _, bad := range []string{`"prompt":"x"`, `"job_id":"x"`, `"after":1`} {
		if _, err := Decode(`ask-ai {"action":"stop",` + bad + `}`); err == nil {
			t.Fatalf("stop with %s was accepted", bad)
		}
	}
}

// T-96: one Ask AI name per person, the same for every runtime.
func TestSessionNameIsThePersonsBusAskAIName(t *testing.T) {
	if got := SessionName("Alice.Smith", "parf.us"); got != "#bus/ask-ai-alice-smith@parf.us" {
		t.Fatalf("SessionName = %q", got)
	}
	// A bare runner name has no realm: the session is bare too, never "...@".
	if got := SessionName("Alice.Smith", RealmOf("#runner/alice-user")); got != "#bus/ask-ai-alice-smith" {
		t.Fatalf("SessionName under a bare runner = %q", got)
	}
}

// J216: tmux before 3.8 rewrites '.' and ':' in a session name, so every tmux
// call names the session by this mapping; the bus name keeps its realm.
func TestTmuxSessionNameKeepsNoDotOrColon(t *testing.T) {
	name := SessionName("alice", "mac.verizon.net")
	if got := TmuxSessionName(name); got != "#bus/ask-ai-alice@mac_verizon_net" {
		t.Fatalf("TmuxSessionName(%q) = %q", name, got)
	}
	if got := TmuxSessionName("a:b.c"); got != "a_b_c" {
		t.Fatalf("a colon or dot stayed: %q", got)
	}
	if got := TmuxTarget(name); got != "=#bus/ask-ai-alice@mac_verizon_net:" {
		t.Fatalf("TmuxTarget(%q) = %q", name, got)
	}
	if got := AttachCommand("/opt/r/tools/tmux", "/run/s.sock", name); got != "'/opt/r/tools/tmux' -S '/run/s.sock' attach -t '=#bus/ask-ai-alice@mac_verizon_net:'" {
		t.Fatalf("AttachCommand = %q", got)
	}
}
