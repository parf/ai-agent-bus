package askai

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testJobID = "72300000-0000-4000-8000-000000000001"

func testJobs(t *testing.T) *Jobs {
	t.Helper()
	jobs, err := OpenJobs(t.TempDir(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

func TestAskAIJobJournalMarksAnUnfinishedJobInterruptedOnRestart(t *testing.T) {
	dir := t.TempDir()
	before, err := OpenJobs(dir, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got := before.start(testJobID, "fixture-session", "my question"); got.Job == nil {
		t.Fatalf("job did not get recorded: %+v", got)
	}
	after, err := OpenJobs(dir, "alice")
	if err != nil {
		t.Fatal(err)
	}
	job := after.find(testJobID)
	if job == nil || job.State != Interrupted || job.Sequence != 2 ||
		job.Question != "my question" || job.Owner != "alice" {
		t.Fatalf("restart did not recover the unfinished job and its audit: %+v", job)
	}
	again, err := OpenJobs(dir, "alice")
	if err != nil || again.find(testJobID).Sequence != 2 {
		t.Fatalf("interruption was not persisted once: %v", err)
	}
	if _, err := OpenJobs(dir, "bob"); err == nil {
		t.Fatal("another owner opened Alice's journal")
	}
}

// A job carries no partial text (RD220): it is accepted until its whole answer, a failure or an interruption. The
// retired "progress" state and "preview" field are refused in a saved journal and cannot be written.
func TestAskAIJobJournalHasNoProgressStateAndNoPreview(t *testing.T) {
	jobs := testJobs(t)
	jobs.start(testJobID, "fixture-session", "one")
	jobs.update(testJobID, "progress", "partial text")
	raw, err := os.ReadFile(jobs.file)
	if err != nil {
		t.Fatal(err)
	}
	// Only an end is an update: the retired state changes nothing in memory or on disk.
	if job := jobs.find(testJobID); job == nil || job.State != Accepted || job.Sequence != 1 || job.Message != "" ||
		strings.Contains(string(raw), "progress") || strings.Contains(string(raw), "partial text") || strings.Contains(string(raw), "preview") {
		t.Fatalf("the retired progress update was taken: %+v, %s", job, raw)
	}
	if _, err := OpenJobs(filepath.Dir(jobs.file), "alice"); err != nil {
		t.Fatalf("the journal no longer opens after a refused update: %v", err)
	}
	row := `{"id":"` + testJobID + `","session":"s","owner":"alice","question":"one","started":1,"sequence":2,`
	for name, retired := range map[string]string{
		"progress state": row + `"state":"progress"}`,
		"preview field":  row + `"state":"answer","message":"done","preview":"partial text"}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "recent.json"), []byte("["+retired+"]"), 0600); err != nil {
			t.Fatal(err)
		}
		// The refusal reaches the person as the panel's prerequisite, so it names the file to remove.
		var hint *Prerequisite
		if _, err := OpenJobs(dir, "alice"); !errors.As(err, &hint) || !strings.Contains(hint.Hint, filepath.Join(dir, "recent.json")) {
			t.Errorf("a journal with the retired %s was opened, or refused without naming its file: %v", name, err)
		}
	}
	// One JSON value and nothing after it: a trailing token is no journal either.
	for _, trailing := range []string{"[]]", "[] []", "[]x"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "recent.json"), []byte(trailing), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenJobs(dir, "alice"); err == nil {
			t.Errorf("a journal reading %q was opened", trailing)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "recent.json"), []byte("["+row+`"state":"answer","message":"done"}]`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJobs(dir, "alice"); err != nil {
		t.Fatalf("the same row in its current form was refused: %v", err)
	}
}

func TestAskAIJobWatchResumesTheSameJobAfterAnotherStarts(t *testing.T) {
	jobs := testJobs(t)
	const nextID = "72300000-0000-4000-8000-000000000002"
	const missingID = "72300000-0000-4000-8000-000000000003"
	jobs.start(testJobID, "fixture-session", "one")
	jobs.update(testJobID, Answer, "First final")
	jobs.start(nextID, "fixture-session", "two")
	if newest := jobs.watch(context.Background(), "", -1).Job; newest == nil || newest.ID != nextID {
		t.Fatalf("the untargeted subscription did not find the current job: %+v", newest)
	}
	if pinned := jobs.watch(context.Background(), testJobID, -1).Job; pinned == nil || pinned.ID != testJobID ||
		pinned.State != Answer || pinned.Message != "First final" {
		t.Fatalf("reconnect lost the job it was following: %+v", pinned)
	}
	if result := jobs.watch(context.Background(), missingID, -1); result.State != "watching" || result.Job != nil {
		t.Fatalf("an unknown job ID was substituted with current work: %+v", result)
	}
}
