package askai

import (
	"context"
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
	before.update(testJobID, Progress, "visible partial answer")
	after, err := OpenJobs(dir, "alice")
	if err != nil {
		t.Fatal(err)
	}
	job := after.find(testJobID)
	if job == nil || job.State != Interrupted || job.Sequence != 3 || job.Preview != "visible partial answer" ||
		job.Question != "my question" || job.Owner != "alice" {
		t.Fatalf("restart did not recover the unfinished job and its audit: %+v", job)
	}
	again, err := OpenJobs(dir, "alice")
	if err != nil || again.find(testJobID).Sequence != 3 {
		t.Fatalf("interruption was not persisted once: %v", err)
	}
	if _, err := OpenJobs(dir, "bob"); err == nil {
		t.Fatal("another owner opened Alice's journal")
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
