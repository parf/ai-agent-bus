package main

// The schedule verb's options match their documented forms (T-152): edit's
// --body=<message> takes a value beside call's bare --body, and add's
// --disabled is bare — a value after it was silently ignored and created the
// schedule disabled.
import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestScheduleEditTakesABodyValue(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	var editBody any
	srv := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/schedule":
			w.Write([]byte(`{"kind":"once","at":"2026-01-01T00:00:00Z","target":"#a","body":"old"}`))
		case r.Method == "POST" && r.URL.Path == "/schedule/edit":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			editBody = req["body"]
			w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	for _, args := range [][]string{{"edit", "7", "--body=stop"}, {"edit", "7", "--body", "stop"}} {
		editBody = nil
		if err := scheduleVerb(args); err != nil {
			t.Fatalf("schedule %v: %v", args, err)
		}
		if editBody != "stop" {
			t.Fatalf("schedule %v: the edit carried body %v, want stop", args, editBody)
		}
	}
}

func TestScheduleAddDisabled(t *testing.T) {
	t.Setenv("AGENT_BUS_TOKEN", "fixture-token")
	var addReq map[string]any
	requests := 0
	srv := protocolTestServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/schedule/add" {
			if err := json.NewDecoder(r.Body).Decode(&addReq); err != nil {
				t.Error(err)
			}
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	oldAddress, oldTransport := cliAddress, transport
	cliAddress = srv.URL
	transport = sync.OnceValues(connect)
	t.Cleanup(func() { cliAddress, transport = oldAddress, oldTransport })

	if err := scheduleVerb([]string{"add", "r", "5m", "#a", "hi", "--disabled"}); err != nil {
		t.Fatal(err)
	}
	if addReq["disabled"] != true {
		t.Fatalf("bare --disabled reached the bus as %v, want disabled true", addReq["disabled"])
	}
	before := requests
	err := scheduleVerb([]string{"add", "r", "5m", "#a", "hi", "--disabled=false"})
	if err == nil || !strings.Contains(err.Error(), "--disabled takes no value") {
		t.Fatalf("--disabled=false = %v, want the on/off value refusal", err)
	}
	if requests != before {
		t.Fatalf("--disabled=false contacted the bus (%d -> %d)", before, requests)
	}
}
