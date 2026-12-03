//go:build linux || darwin

package askai

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskAIClaudeJobStreamsOnlyItsBoundTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	profile := t.TempDir()
	project := filepath.Join(profile, "projects", "-home-ask-ai")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, testJobID+".jsonl")
	conn, peer := net.Pipe()
	defer peer.Close()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	log := testJobs(t)
	controller := NewController(ctx, DefaultIdle, func(context.Context) (*Session, error) {
		return NewSession(conn, Runtime{Preview: ClaudePreview(profile, "/home/ask-ai", testJobID)}), nil
	}, log)
	defer controller.Close()
	controller.Dispatch(ctx, Request{Action: Open})
	write, read := json.NewEncoder(peer), json.NewDecoder(peer)
	if err := write.Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, ctx, controller, Ready)

	// This subscriber starts first and its initial view is empty.
	if got := controller.Dispatch(ctx, Request{Action: Watch, After: -1}); got.State != "watching" {
		t.Fatalf("empty subscription = %+v", got)
	}
	post, gone := context.WithCancel(ctx)
	request := Request{Action: "prompt", JobID: testJobID, Prompt: "fixture question"}
	admitted := controller.Dispatch(post, request)
	gone()
	if admitted.Job == nil || admitted.Job.State != Accepted || admitted.Job.Sequence != 1 {
		t.Fatalf("no persisted acknowledgement: %+v", admitted)
	}
	var prompt packet
	if err := read.Decode(&prompt); err != nil || prompt.Kind != "prompt" {
		t.Fatalf("the bound channel did not receive the prompt: %+v (%v)", prompt, err)
	}
	raw, err := os.ReadFile(log.file)
	if err != nil || !strings.Contains(string(raw), `"state":"accepted"`) {
		t.Fatalf("the runtime saw the prompt before durable admission: %s (%v)", raw, err)
	}
	if duplicate := controller.Dispatch(ctx, request); duplicate.Job == nil || duplicate.Job.ID != testJobID {
		t.Fatalf("resubmitting a retained job did not give the same job: %+v", duplicate)
	}

	row := func(kind, id, parent, content string, sidechain bool, origin ...string) string {
		t.Helper()
		originKind := ""
		if len(origin) > 0 {
			originKind = origin[0]
		}
		return fmt.Sprintf(`{"type":%q,"uuid":%q,"parentUuid":%q,"sessionId":%q,"isSidechain":%t,"origin":{"kind":%q},"message":{"role":%q,"content":%s}}`+"\n",
			kind, id, parent, testJobID, sidechain, originKind, kind, content)
	}
	text := func(s string) string {
		raw, _ := json.Marshal([]transcriptBlock{{Type: "text", Text: s}})
		return string(raw)
	}
	channel := func(id string) string {
		return text("<channel source=\"agent-bus\" from=\"ask-ai\" reply_id=\"" + id + "\">\nfixture\n</channel>")
	}
	appendFile := func(data string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(data)
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("fixture transcript write: %v %v", err, closeErr)
		}
	}
	first := row("assistant", "text-1", "attachment", `[{"type":"thinking","text":"PRIVATE THOUGHT"},{"type":"text","text":"First preview"}]`, false)
	appendFile(row("user", "old", "", channel("unrelated"), false, "channel") +
		row("assistant", "old-reply", "old", text("OTHER TURN"), false) +
		row("user", "lookalike", "old-reply", channel(prompt.ID), false) +
		row("assistant", "lookalike-reply", "lookalike", text("TYPED LOOKALIKE"), false) +
		row("user", "root", "old-reply", channel(prompt.ID), false, "channel") +
		fmt.Sprintf(`{"type":"attachment","uuid":"attachment","parentUuid":"root","sessionId":%q,"attachment":{"type":"prompt_snapshot","content":"CONTEXT"}}`+"\n", testJobID) +
		fmt.Sprintf(`{"type":"attachment","uuid":"queued","parentUuid":"root","sessionId":%q,"attachment":{"type":"queued_command"}}`+"\n", testJobID) +
		row("assistant", "queued-output", "queued", text("NEW QUEUED TURN"), false) +
		row("user", "terminal", "root", text("ordinary terminal turn"), false) +
		row("assistant", "terminal-text", "terminal", text("FOREIGN TERMINAL"), false) +
		row("assistant", "side", "root", text("SUBAGENT TEXT"), true) +
		`{"type":"api-request-blob","text":"` + strings.Repeat("x", transcriptRead+1) + `"}` + "\n" +
		first[:len(first)/2])

	// A partial row must not surface even while the final reply is held.
	time.Sleep(200 * time.Millisecond)
	if job := log.find(testJobID); job == nil || job.State != Accepted {
		t.Fatalf("an unrelated turn or partial row escaped: %+v", job)
	}
	appendFile(first[len(first)/2:])
	get := func(after int) *Job {
		t.Helper()
		result := controller.Dispatch(ctx, Request{Action: Watch, JobID: testJobID, After: after})
		if result.Job == nil {
			t.Fatalf("no newer job state after sequence %d: %+v", after, result)
		}
		return result.Job
	}
	preview := get(1)
	if preview.State != Progress || preview.Preview != "First preview" {
		t.Fatalf("the first whole preview contained anything beyond its bound turn: %+v", preview)
	}
	appendFile(first + row("user", "tool-result", "text-1", `[{"type":"tool_result","content":"TOOL OUTPUT"}]`, false) +
		row("assistant", "text-2", "tool-result", text("Second preview"), false))
	combined := get(preview.Sequence)
	if combined.Preview != "First preview\nSecond preview" {
		t.Fatalf("the next preview was not the whole visible response: %+v", combined)
	}
	// Reconnect without a cursor. The subscription supplies the newest
	// complete state even though this view saw neither earlier update.
	reconnect := controller.Dispatch(ctx, Request{Action: Watch, After: -1}).Job
	if reconnect == nil || *reconnect != *combined {
		t.Fatalf("reconnecting viewer did not get the latest whole preview: %+v", reconnect)
	}

	if err := write.Encode(packet{Kind: Answer, ID: "wrong-turn", Text: "UNRELATED ANSWER"}); err != nil {
		t.Fatal(err)
	}
	if err := write.Encode(packet{Kind: Answer, ID: prompt.ID, Text: "The whole final answer."}); err != nil {
		t.Fatal(err)
	}
	final := get(combined.Sequence)
	if final.State != Answer || final.Message != "The whole final answer." || final.Preview != "" {
		t.Fatalf("whole answer did not replace the preview: %+v", final)
	}
	if err := peer.SetReadDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if err := read.Decode(&prompt); err == nil {
		t.Fatal("watch, reconnect or resubmission sent a duplicate runtime question")
	}
}
