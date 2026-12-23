package main

// A positional argument to a verb whose usage says it takes none is refused
// before anything is contacted, and names the argument: `consume <name>` used
// to consume silently from the caller's own inbox, losing the message the
// name was meant for (T-152). Each test fails on the unfixed code, and counts
// the requests a stand-in bus received: refusal means zero.
import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestConsumeRefusesAPositionalArgument(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	requests := 0
	srv := protocolTestServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	err := consume([]string{"someone@h"})
	if err == nil || !strings.Contains(err.Error(), "someone@h") || !strings.Contains(err.Error(), "--inbox") {
		t.Fatalf("consume(positional) = %v, want a refusal naming the argument and --inbox", err)
	}
	if requests != 0 {
		t.Fatalf("consume contacted the bus %d times before refusing", requests)
	}
}

func TestStatusRefusesAPositionalArgument(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	requests := 0
	srv := protocolTestServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	err := status([]string{"something"})
	if err == nil || !strings.Contains(err.Error(), "something") || !strings.Contains(err.Error(), "takes no arguments") {
		t.Fatalf("status(positional) = %v, want a refusal naming the argument", err)
	}
	if requests != 0 {
		t.Fatalf("status contacted the bus %d times before refusing", requests)
	}
}

// An on/off option is its presence: a value after = is refused before
// anything is contacted. --share=false used to share anyway, and
// --follow=false used to keep taking messages (T-152).
func TestAnOnOffOptionRefusesAValue(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	requests := 0
	srv := protocolTestServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	for _, args := range [][]string{{"--share=false"}, {"--wait", "0s", "--follow=false"}} {
		err := consume(args)
		if err == nil || !strings.Contains(err.Error(), "takes no value; leave it out") {
			t.Fatalf("consume(%v) = %v, want the on/off value refusal", args, err)
		}
	}
	if requests != 0 {
		t.Fatalf("consume contacted the bus %d times before refusing", requests)
	}
}

// The same name takes a value where the verb asks: --status on manage, whose
// split does not ask.
func TestAValuedOptionStillTakesItsValueWhereAsked(t *testing.T) {
	_, flags, err := split([]string{"--status=starting"})
	if err != nil || flags["status"] != "starting" {
		t.Fatalf("split(--status=starting) = %v, %v; want the value taken", flags, err)
	}
}

// A flags-only run still reaches the bus: the stand-in counts, so the
// refusals above are the check and not a broken harness.
func TestPositionalRefusalKeepsFlagsWorking(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	requests := 0
	srv := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/status" {
			w.Write([]byte(`{"state":"ready"}`))
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	if err := consume([]string{"--wait", "0s"}); err != nil {
		t.Fatal(err)
	}
	if err := status(nil); err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("flags-only consume and status made %d requests, want 2", requests)
	}
}
