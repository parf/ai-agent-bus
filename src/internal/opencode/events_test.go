package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
)

// The events are those that the TypeScript launcher's tests have from a real server.
func TestWatch(t *testing.T) {
	text, err := os.ReadFile("../../launchers/state-events.fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var recorded struct{ OpenCode []any }
	if err := json.Unmarshal(text, &recorded); err != nil {
		t.Fatal(err)
	}
	connections := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pass, _ := r.BasicAuth(); pass != password || r.URL.Path != "/api/event" {
			http.NotFound(w, r)
			return
		}
		if connections++; connections == 1 {
			io.WriteString(w, ": open\n\ndata: no event\n\n")
			for _, e := range recorded.OpenCode {
				line, _ := json.Marshal(e)
				fmt.Fprintf(w, "data: %s\n\n", line)
			}
			return
		}
		io.WriteString(w, "data: "+strings.Repeat("x", eventMost+10)) // no end
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var marks []string
	session, breaks := "", 0
	New(server.URL, password, func() error { return nil }).watch(ctx, nil, func(e event) {
		kind, of := e.Type, e.Data.Session
		if mark, changes := marker(kind); changes {
			marks = append(marks, mark)
			if session == "" {
				session = of
			}
			if of != session || !strings.HasPrefix(of, "ses_") {
				t.Errorf("%s is of %q", kind, of)
			}
		}
	}, func() {
		if breaks++; breaks == 2 {
			cancel()
		}
	})
	const ask, none = launcher.MarkAsk, launcher.MarkNone
	if want := []string{ask, none, ask, none, ask, none}; !slices.Equal(marks, want) {
		t.Errorf("got %q", marks)
	}
	if breaks != 2 || connections != 2 {
		t.Errorf("%d breaks of %d connections", breaks, connections)
	}
	if mark, changes := marker("session.execution.started"); mark != none || !changes {
		t.Error("a new turn does not clear the marker")
	}
}

func TestMarkerOfTheConversation(t *testing.T) {
	marks := make(chan string, 10_000)
	r, place := closed(t)
	place.State = func(mark string) { marks <- mark }
	if err := r.Open(t.Context(), place); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// The stand-in tells of ses_1 and of ses_2, again and again.
	if _, err := r.Command(launcher.Session{ID: "ses_2"}, nil, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if len(marks) != 0 {
		t.Errorf("%q before a conversation runs", <-marks)
	}
	if _, err := r.Command(launcher.Session{ID: "ses_2"}, []string{}, true); err != nil {
		t.Fatal(err)
	}
	select {
	case mark := <-marks:
		if mark != launcher.MarkAsk {
			t.Errorf("got %q", mark)
		}
	case <-time.After(5 * time.Second):
		t.Error("it asks, and nobody hears it")
	}
}

// The core clears the marker after a crash.
func TestAQuestionOutlivesTheTerminalProgram(t *testing.T) {
	var marks []string
	r := &Runtime{state: func(mark string) { marks = append(marks, mark) }}
	r.begins("ses_1")
	r.mark("ses_1", launcher.MarkAsk)
	r.begins("ses_1") // again
	r.begins("ses_2") // a reset
	r.begins("ses_2")
	r.mark("ses_1", launcher.MarkAsk)
	r.mark("ses_2", launcher.MarkAsk)
	r.mark("", launcher.MarkNone) // the stream broke
	r.begins("ses_2")
	if want := []string{launcher.MarkAsk, launcher.MarkAsk, launcher.MarkAsk, launcher.MarkNone}; !slices.Equal(marks, want) {
		t.Errorf("got %q", marks)
	}
}

func TestTitles(t *testing.T) {
	title, status := "", http.StatusOK
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = r.Method + " " + r.URL.Path + " " + string(body)
		switch {
		case status != http.StatusOK:
			w.WriteHeader(status)
		case r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusNoContent)
		default:
			fmt.Fprintf(w, `{"data":{"id":"ses_1","title":%s}}`, title)
		}
	}))
	defer server.Close()
	ours := error(nil)
	r := &Runtime{client: New(server.URL, password, func() error { return ours })}
	for given, want := range map[string]string{
		`null`: "", `"New session - 2026-12-25T15:04:05.123Z"`: "", `"Child session - 2026-12-25T15:04:05.123Z"`: "",
		`"New session - about titles"`: "New session - about titles", `"Mine"`: "Mine",
	} {
		title = given
		if is, err := r.Title(t.Context(), "ses_1"); err != nil || is != want {
			t.Errorf("%s: %q, %v", given, is, err)
		}
	}
	if err := r.SetTitle(t.Context(), "ses_1", `a "b"`); err != nil || got != `PATCH /api/session/ses_1 {"title":"a \"b\""}` {
		t.Errorf("asked %s, %v", got, err)
	}
	asks := func() []error {
		_, err := r.Title(t.Context(), "ses_1")
		return []error{err, r.SetTitle(t.Context(), "ses_1", "x")}
	}
	status = http.StatusNotFound
	for _, err := range asks() {
		if err == nil || errors.Is(err, launcher.ErrNotNow) {
			t.Errorf("a refusal: %v", err)
		}
	}
	ours = context.DeadlineExceeded
	r.client.http.CloseIdleConnections()
	for _, err := range asks() {
		if !errors.Is(err, launcher.ErrNotNow) {
			t.Errorf("no answer: %v", err)
		}
	}
}
