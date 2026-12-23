package askai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

func newPosts(t *testing.T) (*Posts, *time.Time) {
	t.Helper()
	p, now := OpenPosts(t.TempDir()), time.UnixMilli(1_000_000)
	p.now = func() time.Time { return now }
	return p, &now
}

func postTexts(posts []Post) string {
	var out []string
	for _, p := range posts {
		out = append(out, p.Text)
	}
	return strings.Join(out, " ")
}

func TestAskAIPostsKeepTheNewestTenPrivatelyAndReopen(t *testing.T) {
	p, now := newPosts(t)
	for i := range 12 {
		if i%5 == 0 {
			*now = now.Add(postWindow)
		}
		if err := p.add("s1", fmt.Sprint("p", i)); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(p.file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("posts file: %v %v", info, err)
	}
	again := OpenPosts(filepath.Dir(p.file))
	const want = "p2 p3 p4 p5 p6 p7 p8 p9 p10 p11"
	if got := postTexts(again.newest(replyLimit)); got != want {
		t.Fatalf("kept %q, want %q", got, want)
	}
	rows := again.newest(replyLimit)
	for i := 1; i < len(rows); i++ {
		if rows[i].Time <= rows[i-1].Time || rows[i].ID == rows[i-1].ID {
			t.Fatalf("two posts share a time or an id: %+v %+v", rows[i-1], rows[i])
		}
	}
	if again.latest() != rows[9].Time || rows[9].Session != "s1" {
		t.Fatalf("latest %d, newest %+v", again.latest(), rows[9])
	}
}

func TestAskAIPostsRefuseABadTextAndASixthInAMinute(t *testing.T) {
	p, now := newPosts(t)
	for _, tc := range []struct{ text, says string }{
		{" \n", "empty"}, {strings.Repeat("x", messageLimit+1), "longer than 16000 bytes"}, {"\xff", "not valid text"},
	} {
		if err := p.add("s", tc.text); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%.10q: %v", tc.text, err)
		}
	}
	for i := range postRate {
		if err := p.add("s", strings.Repeat("x", messageLimit)); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	if err := p.add("s", "one more"); err == nil || !strings.Contains(err.Error(), "5 a minute") {
		t.Fatalf("a sixth post in a minute: %v", err)
	}
	if got := len(p.newest(replyLimit)); got != postRate {
		t.Fatalf("a refused post was kept: %d", got)
	}
	*now = now.Add(postWindow)
	if err := p.add("s", "later"); err != nil {
		t.Fatal(err)
	}
}

func TestAskAIPostThatWasNotSavedIsNotShown(t *testing.T) {
	p, _ := newPosts(t)
	p.file = filepath.Join(filepath.Dir(p.file), "gone", "posts.json")
	if err := p.add("s", "hello"); err == nil || !strings.Contains(err.Error(), "could not save") {
		t.Fatalf("a post with no file: %v", err)
	}
	if p.latest() != 0 {
		t.Fatal("an unsaved post was announced")
	}
}

// A damaged file costs the posts, says so in the log, and nothing else.
func TestAskAIDamagedPostsLeaveAskAIWorking(t *testing.T) {
	for name, damage := range map[string]func(path string) error{
		"not JSON":     func(p string) error { return os.WriteFile(p, []byte("{"), 0600) },
		"another list": func(p string) error { return os.WriteFile(p, []byte(`[{"id":"a","state":"x"}]`), 0600) },
		"a new field": func(p string) error {
			return os.WriteFile(p, []byte(`[{"id":"a","session":"s","time":1,"text":"x","to":"bob"}]`), 0600)
		},
		"empty text": func(p string) error {
			return os.WriteFile(p, []byte(`[{"id":"a","session":"s","time":1,"text":""}]`), 0600)
		},
		"readable":    func(p string) error { return errors.Join(os.WriteFile(p, []byte(`[]`), 0600), os.Chmod(p, 0644)) },
		"a link":      func(p string) error { return os.Symlink("/dev/null", p) },
		"a directory": func(p string) error { return os.Mkdir(p, 0700) },
	} {
		t.Run(name, func(t *testing.T) {
			var said bytes.Buffer
			log.SetOutput(&said)
			defer log.SetOutput(os.Stderr)
			jobs := testJobs(t)
			jobs.start(testJobID, "s", "kept question")
			if err := damage(filepath.Join(filepath.Dir(jobs.file), "posts.json")); err != nil {
				t.Fatal(err)
			}
			c := testController(t.Context(), testLease, nil, jobs)
			got := c.Dispatch(t.Context(), Request{Action: History})
			if got.Jobs == nil || len(*got.Jobs) != 1 || got.Posts != nil {
				t.Fatalf("history beside damaged posts: %+v", got)
			}
			if !strings.Contains(said.String(), "panel posts") {
				t.Fatalf("the log says nothing of the missing posts: %q", said.String())
			}
		})
	}
}

// An older runner reads only the journal, and strictly: posts must leave it as it was.
func TestAskAIPostsNeverTouchTheJobJournal(t *testing.T) {
	q := newQuestion(t, "")
	path := q.controller.jobs.file
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.controller.post(q.controller.session, "hello"); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatalf("a post changed the journal:\n%s\n%s", before, after)
	}
}

func TestAskAIPostsBesideAnOpenQuestionLeaveItAndTheLeaseAlone(t *testing.T) {
	q := newQuestion(t, "")
	c := q.controller
	c.mu.Lock()
	active, session := c.lastActive, c.session
	c.mu.Unlock()
	for _, text := range []string{"first", "second"} {
		if err := c.post(session, text); err != nil {
			t.Fatal(err)
		}
	}
	c.mu.Lock()
	moved := !c.lastActive.Equal(active)
	c.mu.Unlock()
	if moved {
		t.Fatal("a post renewed the lease")
	}
	status, history := c.Dispatch(q.ctx, Request{Action: Status}), c.Dispatch(q.ctx, Request{Action: History})
	if history.Posts == nil || postTexts(*history.Posts) != "first second" {
		t.Fatalf("history posts: %+v", history.Posts)
	}
	if last := (*history.Posts)[1]; status.LatestPost != last.Time || last.Session != history.Session || history.Session == "" {
		t.Fatalf("status %d, session %q, newest %+v", status.LatestPost, history.Session, last)
	}
	if job := q.job(testJobID); job == nil || job.State != Accepted {
		t.Fatalf("a post touched the open question: %+v", job)
	}
	q.send(packet{Kind: Answer, ID: q.turn, Text: "the answer"})
	if job := q.ended(); job.State != Answer || job.Message != "the answer" {
		t.Fatalf("the question's answer after posts: %+v", job)
	}
}

func TestAskAIPostNeedsItsOwnReadySession(t *testing.T) {
	q := newQuestion(t, "")
	c := q.controller
	ended := c.session
	refused := func(when string, session *Session) {
		t.Helper()
		if err := c.post(session, "hello"); err == nil || !strings.Contains(err.Error(), "not ready") {
			t.Fatalf("%s: %v", when, err)
		}
		if c.posts.latest() != 0 {
			t.Fatalf("%s: the post was kept", when)
		}
	}
	c.Dispatch(q.ctx, Request{Action: Stop})
	refused("an ended session", ended)
	// Its handle is no way into the next session.
	runner, peer := net.Pipe()
	defer peer.Close()
	c.start = func(context.Context, RuntimeChoice) (*Session, error) { return NewSession(runner, Runtime{}), nil }
	c.Dispatch(q.ctx, Request{Action: Open})
	for c.Dispatch(q.ctx, Request{Action: Status}); ; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		next := c.session
		c.mu.Unlock()
		if next != nil && next != ended {
			refused("a session that is still starting", next)
			break
		}
	}
	if err := json.NewEncoder(peer).Encode(packet{Kind: Ready}); err != nil {
		t.Fatal(err)
	}
	awaitAskAIState(t, q.ctx, c, Ready)
	refused("an ended session beside a ready one", ended)
	if err := c.post(c.session, "hello"); err != nil {
		t.Fatal(err)
	}
	newest := c.posts.latest()
	for _, action := range []string{Status, Renew, Open} {
		if got := c.Dispatch(q.ctx, Request{Action: action}); got.LatestPost != newest || newest == 0 {
			t.Fatalf("%s names post %d, want %d", action, got.LatestPost, newest)
		}
	}
	c.Dispatch(q.ctx, Request{Action: Stop})
	if got := c.Dispatch(q.ctx, Request{Action: Status}); got.LatestPost != newest {
		t.Fatalf("with no session the status names post %d, want %d", got.LatestPost, newest)
	}
}

// A save that takes long holds up no status, and so no question.
func TestAskAIStatusNeverWaitsForAPostsSave(t *testing.T) {
	q := newQuestion(t, "")
	q.controller.posts.mu.Lock() // as add holds it over the disk write
	defer q.controller.posts.mu.Unlock()
	done := make(chan struct{})
	go func() { q.controller.Dispatch(q.ctx, Request{Action: Status}); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a status waited for a post's save")
	}
}

// The largest history still fits one message to the web face; posts give way, answers never.
func TestAskAILargestHistoryFitsAMessageAndKeepsEveryAnswer(t *testing.T) {
	jobs := testJobs(t)
	// A control character is the most a byte can take, escaped twice.
	worst := strings.Repeat("\x01", messageLimit)
	for i := range jobLimit {
		id := fmt.Sprintf("72300000-0000-4000-8000-%012d", i+1)
		if got := jobs.start(id, "s", strings.Repeat("\x01", 4000)); got.Job == nil {
			t.Fatalf("job %d: %+v", i, got)
		}
		jobs.update(id, Answer, worst)
	}
	c := testController(t.Context(), testLease, nil, jobs)
	now := time.UnixMilli(1)
	c.posts.now = func() time.Time { now = now.Add(postWindow); return now }
	for range postLimit {
		if err := c.posts.add("s", worst); err != nil {
			t.Fatal(err)
		}
	}
	if again := OpenPosts(filepath.Dir(jobs.file)); len(again.rows) != postLimit {
		t.Fatalf("the largest posts file did not open again: %d posts", len(again.rows))
	}
	got := c.Dispatch(t.Context(), Request{Action: History})
	if got.Jobs == nil || len(*got.Jobs) != jobLimit {
		t.Fatalf("answers were lost: %+v", got.Jobs)
	}
	for _, job := range *got.Jobs {
		if job.Message != worst {
			t.Fatal("an answer was cut")
		}
	}
	if got.Posts == nil || len(*got.Posts) == 0 || len(*got.Posts) == postLimit {
		t.Fatalf("this case must drop some posts and keep some: %v", got.Posts != nil)
	}
	if last := (*got.Posts)[len(*got.Posts)-1]; last.Time != c.posts.latest() {
		t.Fatal("the newest post was dropped instead of the oldest")
	}
	body, _ := json.Marshal(got)
	request, _ := json.Marshal(map[string]string{"to": strings.Repeat("n", 64), "body": string(body)})
	if len(request) > protocol.MaxJSONRequestBytes {
		t.Fatalf("the reply is %d bytes, over the daemon's %d", len(request), protocol.MaxJSONRequestBytes)
	}
}

// postSocket is a ready session's post socket, served by its controller.
func postSocket(t *testing.T) (*question, func() net.Conn) {
	t.Helper()
	q := newQuestion(t, "")
	path := filepath.Join(shortSocketDir(t), "p.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	session := q.controller.session
	session.runtime.AcceptPost = listener.Accept
	go q.controller.servePosts(session)
	return q, func() net.Conn {
		t.Helper()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		return conn
	}
}

func postReplyFrom(t *testing.T, conn net.Conn) string {
	t.Helper()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var reply postReply
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatal(err)
	}
	return reply.Error
}

func TestAskAIPostSocketStoresBeforeItSaysSo(t *testing.T) {
	q, dial := postSocket(t)
	conn := dial()
	fmt.Fprintln(conn, `{"text":"from the terminal","person":"bob","session":"other"}`)
	if got := postReplyFrom(t, conn); got != "" {
		t.Fatalf("refused: %s", got)
	}
	kept := OpenPosts(filepath.Dir(q.controller.posts.file)).newest(replyLimit)
	if postTexts(kept) != "from the terminal" || kept[0].Session != q.controller.generation {
		t.Fatalf("on disk at the reply: %+v", kept)
	}
	q.controller.Dispatch(q.ctx, Request{Action: Stop})
	conn = dial()
	fmt.Fprintln(conn, `{"text":"late"}`)
	if got := postReplyFrom(t, conn); !strings.Contains(got, "not ready") {
		t.Fatalf("after the session's end: %q", got)
	}
}

func TestAskAIPostSocketBoundsItsLine(t *testing.T) {
	q, dial := postSocket(t)
	conn := dial()
	began := time.Now()
	go func() { _, _ = conn.Write(bytes.Repeat([]byte("x"), postLine+1)) }()
	if got := postReplyFrom(t, conn); !strings.Contains(got, "could not be read") {
		t.Fatalf("an endless line: %q", got)
	}
	if took := time.Since(began); took > postPatience/2 {
		t.Fatalf("an endless line was read until its time ran out: %s", took)
	}
	if q.controller.posts.latest() != 0 {
		t.Fatal("an endless line was kept")
	}
}

// Silent clients take the few places there are, and give them back by time;
// the runner and the open question never wait for them.
func TestAskAISilentPostClientsHoldUpNothing(t *testing.T) {
	q, dial := postSocket(t)
	var silent []net.Conn
	for range postClients {
		silent = append(silent, dial())
	}
	began := time.Now()
	var got string
	for { // the four are accepted in their own time
		if got = postReplyFrom(t, dial()); strings.Contains(got, "Too many messages at once") {
			break
		}
		if time.Since(began) > 2*time.Second {
			t.Fatalf("a fifth client: %q", got)
		}
	}
	q.controller.Dispatch(q.ctx, Request{Action: Status})
	q.send(packet{Kind: Answer, ID: q.turn, Text: "on time"})
	if job := q.ended(); job.Message != "on time" || time.Since(began) > 2*time.Second {
		t.Fatalf("silent clients held up the question for %s: %+v", time.Since(began), job)
	}
	if got := postReplyFrom(t, silent[0]); !strings.Contains(got, "could not be read") || time.Since(began) < postPatience-time.Second {
		t.Fatalf("a silent client was answered %q after %s", got, time.Since(began))
	}
}

// One failed accept, such as with too many open files, costs no later post;
// the closed socket ends the serving.
func TestAskAIPostSocketOutlivesAFailedAccept(t *testing.T) {
	q := newQuestion(t, "")
	path := filepath.Join(shortSocketDir(t), "p.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	session, failed := q.controller.session, false
	session.runtime.AcceptPost = func() (net.Conn, error) {
		if !failed {
			failed = true
			return nil, &net.OpError{Op: "accept", Net: "unix", Err: syscall.EMFILE}
		}
		return listener.Accept()
	}
	served := make(chan struct{})
	go func() { q.controller.servePosts(session); close(served) }()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintln(conn, `{"text":"after the trouble"}`)
	if got := postReplyFrom(t, conn); got != "" {
		t.Fatalf("a post after a failed accept: %s", got)
	}
	listener.Close()
	select {
	case <-served:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("a closed socket is still served")
	}
}

// An accept that only ever fails ends with its session.
func TestAskAIFailingPostSocketEndsWithItsSession(t *testing.T) {
	q := newQuestion(t, "")
	session := q.controller.session
	session.runtime.AcceptPost = func() (net.Conn, error) { return nil, syscall.EMFILE }
	served := make(chan struct{})
	go func() { q.controller.servePosts(session); close(served) }()
	q.controller.Dispatch(q.ctx, Request{Action: Stop})
	select {
	case <-served:
	case <-time.After(3 * time.Second):
		t.Fatal("the post socket's retries outlived the session")
	}
}

// A time past the bound is damage; one that is only in the future is kept,
// and the next post still comes after it.
func TestAskAIPostTimesAreBounded(t *testing.T) {
	for _, tc := range []struct {
		time int64
		kept bool
	}{{postTimeLimit - 1, true}, {postTimeLimit + 1, false}, {1 << 54, false}} {
		dir := t.TempDir()
		row := fmt.Sprintf(`[{"id":"a","session":"s","time":%d,"text":"old"}]`, tc.time)
		if err := os.WriteFile(filepath.Join(dir, "posts.json"), []byte(row), 0600); err != nil {
			t.Fatal(err)
		}
		p := OpenPosts(dir)
		before := time.Now().UnixMilli()
		if err := p.add("s", "new"); err != nil {
			t.Fatal(err)
		}
		texts, latest := postTexts(p.newest(replyLimit)), p.latest()
		if tc.kept && (texts != "old new" || latest != tc.time+1) {
			t.Errorf("time %d: kept %q, newest at %d", tc.time, texts, latest)
		}
		if !tc.kept && (texts != "new" || latest < before || latest > time.Now().UnixMilli()) {
			t.Errorf("time %d: kept %q, newest at %d", tc.time, texts, latest)
		}
	}
}
