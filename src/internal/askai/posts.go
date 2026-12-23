package askai

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const (
	postLimit     = 10 // kept posts, the newest
	postRate      = 5  // posts within postWindow
	postWindow    = time.Minute
	postFileLimit = 1 << 20
	// A later time is damage: the next posts count on from it, past what the
	// web face takes as a number. One merely in the future is kept, as after a
	// clock that ran ahead: the browser has seen it, and shows only later ones.
	postTimeLimit = 1 << 52
)

// Post is a message the session put in its person's panel by itself. It
// answers no question.
type Post struct {
	ID      string `json:"id"`
	Session string `json:"session"`
	Time    int64  `json:"time"`
	Text    string `json:"text"`
}

// Posts is the runner's bounded file of posts, beside the job journal, which
// an older runner reads strictly and which therefore knows nothing of posts.
// Trouble with this file costs the posts only, never Ask AI.
type Posts struct {
	mu     sync.Mutex
	file   string
	rows   []Post       // oldest first
	last   atomic.Int64 // the newest post's time, read without waiting for a save
	recent []time.Time
	now    func() time.Time
}

// OpenPosts reads the kept posts. A file it cannot use is left where it is
// and said in the log; the posts then start empty and replace it.
func OpenPosts(dir string) *Posts {
	p := &Posts{file: filepath.Join(dir, "posts.json"), now: time.Now}
	rows, err := readPosts(p.file)
	if err != nil {
		log.Printf("Ask AI: the panel posts in %s could not be read and are missing: %v", p.file, err)
	}
	p.keep(rows)
	return p
}

func readPosts(path string) ([]Post, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("not a private regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, postFileLimit+1))
	if err != nil {
		return nil, err
	}
	var rows []Post
	read := json.NewDecoder(bytes.NewReader(raw))
	read.DisallowUnknownFields()
	if len(raw) > postFileLimit || read.Decode(&rows) != nil || !errors.Is(read.Decode(new(json.RawMessage)), io.EOF) || len(rows) > postLimit {
		return nil, errors.New("not a list of posts")
	}
	for _, row := range rows {
		if row.ID == "" || len(row.ID) > 64 || len(row.Session) > 64 || row.Time < 1 || row.Time > postTimeLimit || checkPost(row.Text) != nil {
			return nil, errors.New("not a list of posts")
		}
	}
	return rows, nil
}

func checkPost(text string) error {
	switch {
	case strings.TrimSpace(text) == "":
		return errors.New("The message is empty.")
	case len(text) > messageLimit:
		return errors.New("The message is longer than 16000 bytes. Send a shorter one.")
	case !utf8.ValidString(text):
		return errors.New("The message is not valid text.")
	}
	return nil
}

// add keeps one post once it is on disk. The error is for the session's tool.
func (p *Posts) add(session, text string) error {
	if err := checkPost(text); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.recent = slices.DeleteFunc(p.recent, func(at time.Time) bool { return now.Sub(at) >= postWindow })
	if len(p.recent) >= postRate {
		return errors.New("Too many messages: the panel takes 5 a minute. Wait a minute, then try again.")
	}
	// The panel sorts and remembers posts by time: two never share one.
	at := now.UnixMilli()
	if len(p.rows) > 0 {
		at = max(at, p.rows[len(p.rows)-1].Time+1)
	}
	next := append(slices.Clone(p.rows[max(0, len(p.rows)-postLimit+1):]), Post{ID: rand.Text(), Session: session, Time: at, Text: text})
	raw, err := json.Marshal(next)
	if err == nil {
		err = savePrivate(p.file, ".posts-", raw)
	}
	if err != nil {
		log.Printf("Ask AI: saving a panel post: %v", err)
		return errors.New("The runner could not save the message, so the panel does not show it.")
	}
	p.keep(next)
	p.recent = append(p.recent, now)
	return nil
}

// latest is the newest post's time, 0 without one.
func (p *Posts) latest() int64 {
	if p == nil {
		return 0
	}
	return p.last.Load()
}

func (p *Posts) keep(rows []Post) {
	p.rows = rows
	if len(rows) > 0 {
		p.last.Store(rows[len(rows)-1].Time)
	}
}

// newest is the newest posts that fit in limit bytes of a reply, oldest first.
func (p *Posts) newest(limit int) []Post {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	from := len(p.rows)
	for ; from > 0; from-- {
		if limit -= onWire(p.rows[from-1]); limit < 0 {
			break
		}
	}
	return slices.Clone(p.rows[from:])
}

// replyLimit leaves the message's own fields room below the daemon's limit
// for one request.
const replyLimit = protocol.MaxJSONRequestBytes - 32<<10

// onWire is what v takes in a reply: JSON inside the message's JSON body.
func onWire(v any) int {
	inner, _ := json.Marshal(v)
	outer, _ := json.Marshal(string(inner))
	return len(outer)
}

const (
	postClients  = 4         // connections served at once
	postLine     = 128 << 10 // one request, its text escaped
	postPatience = 5 * time.Second
	postRetry    = time.Second // after an accept that failed
)

type postRequest struct {
	Text string `json:"text"`
}

type postReply struct {
	Error string `json:"error,omitempty"`
}

// servePosts answers the session's post socket until it closes: one request a
// connection, a few connections at a time, none of them under the controller
// lock while it reads, writes or saves.
func (c *Controller) servePosts(session *Session) {
	slots := make(chan struct{}, postClients)
	for {
		conn, err := session.runtime.AcceptPost()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// A passing trouble, such as too many open files, must not end posting for the session.
			log.Printf("Ask AI: the post socket: %v", err)
			select {
			case <-session.done:
				return
			case <-time.After(postRetry):
			}
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				c.answerPost(session, conn)
			}()
		default:
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_ = json.NewEncoder(conn).Encode(postReply{Error: "Too many messages at once. Try again in a moment."})
			conn.Close()
		}
	}
}

func (c *Controller) answerPost(session *Session, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(postPatience))
	line, err := bufio.NewReader(io.LimitReader(conn, postLine)).ReadBytes('\n')
	reply := postReply{}
	var req postRequest
	if err != nil || json.Unmarshal(line, &req) != nil {
		reply.Error = "The message could not be read. It may be too long."
	} else if err := c.post(session, req.Text); err != nil {
		reply.Error = err.Error()
	}
	// The save may have taken a while; the answer gets its own time.
	_ = conn.SetDeadline(time.Now().Add(postPatience))
	_ = json.NewEncoder(conn).Encode(reply)
}

// post keeps a message from the running session. It renews no lease and
// touches no question.
func (c *Controller) post(session *Session, text string) error {
	c.mu.Lock()
	live, generation := c.session == session && session.state() == Ready, c.generation
	c.mu.Unlock()
	if !live || c.posts == nil {
		return errors.New("The Ask AI session is not ready, so the panel does not show the message.")
	}
	return c.posts.add(generation, text)
}
