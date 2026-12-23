package askai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	Accepted     = "accepted"
	Interrupted  = "interrupted"
	History      = "jobs"
	Watch        = "watch-job"
	jobLimit     = 6
	messageLimit = 16_000
	jobFileLimit = 1 << 20
)

// limitMessage bounds an answer or a failure text, on a character boundary.
func limitMessage(text string) string {
	if len(text) <= messageLimit {
		return text
	}
	text = text[:messageLimit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

type Job struct {
	ID       string `json:"id"`
	Session  string `json:"session"`
	Owner    string `json:"owner"`
	Question string `json:"question"`
	Started  int64  `json:"started"`
	Sequence int    `json:"sequence"`
	State    string `json:"state"`
	Message  string `json:"message,omitempty"`
}

// A job is accepted until its whole answer, a failure or an interruption ends it: no state carries partial text
// (RD220).
func (j Job) pending() bool { return j.State == Accepted }

// Jobs is the runner's bounded owner-only journal. Subscribers wait on a
// change signal and take a copy of the latest state, so they hold no delivery
// queue and cannot slow a turn.
type Jobs struct {
	mu      sync.Mutex
	owner   string
	file    string
	rows    []Job // oldest first
	changed chan struct{}
	failed  bool
}

// refused names the file, so the person can remove a journal this runner does
// not read: one written in a retired form, or damaged.
func (j *Jobs) refused() error {
	return &Prerequisite{Hint: "The Ask AI job history " + j.file + " is not a journal this runner reads. Remove the file, then restart this runner."}
}

func OpenJobs(dir, owner string) (*Jobs, error) {
	j := &Jobs{owner: owner, changed: make(chan struct{})}
	j.file = filepath.Join(dir, "recent.json")
	info, err := os.Lstat(j.file)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("Ask AI job history needs a private regular file")
	}
	file, err := os.Open(j.file)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, jobFileLimit+1))
	if err != nil {
		return nil, err
	}
	read := json.NewDecoder(bytes.NewReader(raw))
	// The journal holds only the current fields: a row with the retired preview is refused, not read around.
	read.DisallowUnknownFields()
	if len(raw) > jobFileLimit || read.Decode(&j.rows) != nil || !errors.Is(read.Decode(new(json.RawMessage)), io.EOF) || j.rows == nil || len(j.rows) > jobLimit {
		return nil, j.refused()
	}
	seen := make(map[string]bool, len(j.rows))
	recovered := false
	for i := range j.rows {
		row := &j.rows[i]
		if row.Owner != owner || !jobID.MatchString(row.ID) || seen[row.ID] || row.Sequence < 1 || row.Started < 1 ||
			!validQuestion(row.Question) || len(row.Message) > messageLimit {
			return nil, j.refused()
		}
		seen[row.ID] = true
		switch row.State {
		case Accepted:
			row.State = Interrupted
			row.Sequence++
			row.Message = "The runner restarted before this question finished."
			recovered = true
		case Answer, Failed, Interrupted:
		default:
			return nil, j.refused()
		}
	}
	if recovered {
		if err := saveJobs(j.file, j.rows); err != nil {
			return nil, err
		}
	}
	return j, nil
}

func saveJobs(path string, rows []Job) error {
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	if len(raw) > jobFileLimit {
		return errors.New("Ask AI job history exceeds its storage limit")
	}
	return savePrivate(path, ".recent-", raw)
}

// savePrivate replaces a private file whole, through a synced temporary one.
func savePrivate(path, temp string, raw []byte) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, temp)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(parent.Sync(), parent.Close())
}

func (j *Jobs) replace(rows []Job) error {
	defer func() {
		close(j.changed)
		j.changed = make(chan struct{})
	}()
	if err := saveJobs(j.file, rows); err != nil {
		j.failed = true
		return fmt.Errorf("saving Ask AI job state: %w", err)
	}
	j.rows = rows
	return nil
}

const jobsUnavailable = "The private Ask AI job history is unavailable."

func (j *Jobs) find(id string) *Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failed {
		return nil
	}
	for _, row := range j.rows {
		if row.ID == id {
			return &row
		}
	}
	return nil
}

func (j *Jobs) start(id, session, question string) Result {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failed {
		return Failure(jobsUnavailable)
	}
	row := Job{ID: id, Session: session, Owner: j.owner, Question: question, Started: time.Now().UnixMilli(), Sequence: 1, State: Accepted}
	next := slices.Clone(j.rows[max(0, len(j.rows)-jobLimit+1):])
	next = append(next, row)
	if err := j.replace(next); err != nil {
		return Failure(jobsUnavailable)
	}
	return Result{State: "job", Job: &row}
}

// update ends the newest job: with its whole answer, a failure or an
// interruption. Nothing else is a job's state, so nothing else is written.
func (j *Jobs) update(id, state, text string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failed || len(j.rows) == 0 || (state != Answer && state != Failed && state != Interrupted) {
		return
	}
	row := j.rows[len(j.rows)-1]
	if row.ID != id || !row.pending() {
		return
	}
	row.Sequence++
	row.State = state
	row.Message = text
	next := slices.Clone(j.rows)
	next[len(next)-1] = row
	_ = j.replace(next)
}

func (j *Jobs) history() Result {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failed {
		return Failure(jobsUnavailable)
	}
	rows := append([]Job{}, j.rows...)
	return Result{State: History, Jobs: &rows}
}

func (j *Jobs) watch(ctx context.Context, id string, after int) Result {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		j.mu.Lock()
		if j.failed {
			j.mu.Unlock()
			return Failure(jobsUnavailable)
		}
		index := len(j.rows) - 1
		if id != "" {
			index = slices.IndexFunc(j.rows, func(row Job) bool { return row.ID == id })
		}
		if index >= 0 && j.rows[index].Sequence > after {
			row := j.rows[index]
			j.mu.Unlock()
			return Result{State: "job", Job: &row}
		}
		changed := j.changed
		j.mu.Unlock()
		if after == -1 {
			return Result{State: "watching"}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return Result{State: "watching"}
		}
	}
}
