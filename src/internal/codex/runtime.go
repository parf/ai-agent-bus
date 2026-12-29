package codex

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/launcher"
	"github.com/parf/ai-agent-bus/internal/runtimeserver"
)

const (
	restWait  = 10 * time.Second       // for the end of a turn that is stopped
	busyWait  = 2 * time.Second        // for another Codex that is letting go of a conversation
	staysWait = 15 * time.Second       // for the launcher to go along
	lookEvery = 200 * time.Millisecond // while something is waited for
	endWait   = 10 * time.Second       // for the answer to a message, from when it was sent, once the session ends or is reset
)

// madeUp begins the ID of a conversation that the terminal program has yet to
// open. Codex's own IDs are UUIDs.
const madeUp = "new-"

// Runtime is Codex as a launcher.Runtime. Codex gives a conversation up as soon as
// nobody watches it; the launcher does from the first moment that Codex lets it,
// so that a break in the terminal program's connection ends nothing.
type Runtime struct {
	program, dir string
	own          Args
	args         []string // for the terminal program, with "--" and the first prompt
	env          []string
	folder       string // the socket's
	server       *runtimeserver.Server
	client       *Client
	rebind       func(id string) error
	mark         func(mark string)
	woken        chan struct{}   // follow has something to do
	steps        sync.Mutex      // for what takes several requests about the conversation
	settling     context.Context // ends when a reset waits for steps no longer
	unsettle     context.CancelFunc
	warn         func(string) // one line for the person
	refused      string       // the conversation to which the launcher does not go along
	since        time.Time    // when that began; zero: the person has been told

	mu      sync.Mutex
	id      string          // the session's conversation, "" until Codex has told it
	first   string          // the one for which the last made-up ID stands, "" until then
	bound   bool            // the launcher has been told it
	watched bool            // by this connection
	gone    bool            // it ended without a message, and nobody can open it again
	status  string          // as Codex calls it: idle, active, notLoaded, systemError
	turn    string          // that runs in it, if Codex has told it
	stops   string          // the turn whose last answer ends with the stop marker
	waits   bool            // Codex waits for the person, by its last status
	asks    int             // the open questions that the model has asked beside its turn, which goes on
	left    []string        // those before it, as long as this connection watches them
	open    map[string]bool // every conversation in the server's memory, helpers too
	opened  []string        // those of them that nobody has looked at yet, of the time since id
}

// thread is a conversation, as Codex describes it.
type thread struct {
	ID, Name, Cwd string
	Parent        string `json:"parentThreadId"` // of a helper that the model has started
	Ephemeral     bool
	Status        struct{ Type string }
}

type turn struct{ ID, Status string }

// settleWait is how long a reset waits for what settle asks. A test waits less.
var settleWait = 10 * time.Second

// NewRuntime is for one start in dir. program is Codex; own is its command line and
// prompt is what stands from "--" on. env is the person's, of which the launcher's own settings are left out, and
// warn says one line to them.
func NewRuntime(program, dir string, own Args, prompt, env []string, warn func(string)) *Runtime {
	return &Runtime{program: program, dir: dir, own: own, args: slices.Concat(own.Rest, prompt), env: cleared(env, dir), warn: warn,
		woken: make(chan struct{}, 1), open: map[string]bool{}}
}

func cleared(env []string, dir string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(set string) bool {
		return strings.HasPrefix(set, "AGENT_BUS_") || strings.HasPrefix(set, "AB_TAB_TITLE=")
	})
	return append(env, "PWD="+dir)
}

func (r *Runtime) Open(ctx context.Context, place launcher.Place) error {
	log := ""
	for _, set := range place.Settings {
		if file, ok := strings.CutPrefix(set, "AGENT_BUS_SESSION_FILE="); ok {
			log = filepath.Join(filepath.Dir(file), "app-server.log")
		}
	}
	if log == "" {
		return errors.New("no place for the session's file") // a mistake of the launcher's
	}
	if err := newEnough(ctx, r.program, r.env, r.warn); err != nil {
		return err
	}
	// Not beside the log: a socket's path has to be short.
	folder, err := os.MkdirTemp("", "ab-codex-")
	if err != nil {
		return err
	}
	r.folder, r.rebind, r.mark = folder, place.Rebind, place.State
	socket := filepath.Join(folder, "s")
	r.server, err = runtimeserver.Start(ctx, runtimeserver.Options{Name: "Codex App Server", Command: Serve(r.program, r.dir, socket, r.own.Server, place.Settings, []string{place.Tools, "connector"}),
		Env: slices.Concat(r.env, place.Settings), Dir: r.dir, Log: log, Socket: socket})
	if err != nil {
		return err
	}
	if r.client, err = Dial(ctx, socket, r.told); err != nil {
		return r.server.Failed(err)
	}
	go r.follow()
	return nil
}

func (r *Runtime) Sessions(ctx context.Context) ([]launcher.Session, error) {
	list, err := get[struct{ Data []thread }](ctx, r.client, askWait, "thread/list", map[string]any{
		"cwd": r.dir, "limit": 100, "sortKey": "recency_at", "sortDirection": "desc", "archived": false,
	})
	var out []launcher.Session
	for _, t := range list.Data {
		if filepath.Clean(t.Cwd) == r.dir {
			out = append(out, launcher.Session{ID: t.ID, Title: t.Name})
		}
	}
	return out, err
}

// New is a conversation that the terminal program opens: Codex saves none before
// its first message, so nobody else could open one for it. The old one's turn runs
// in the server and would go on; its bus tools end when the launcher lets go too.
func (r *Runtime) New(ctx context.Context, old string) (launcher.Session, error) {
	// What settle asks of a server that hangs holds up neither the end nor, for long,
	// the reset. One that answers is waited for: a turn may run in what it goes along to.
	_, hurry := r.patience()
	ended := context.AfterFunc(ctx, hurry)
	late := time.AfterFunc(settleWait, hurry)
	r.steps.Lock()
	defer r.steps.Unlock()
	ended()
	late.Stop()
	r.mu.Lock()
	r.settling = nil
	r.mu.Unlock()
	if id, _, _ := r.now(); old != "" && id != "" {
		if err := r.leave(ctx, id); err != nil {
			return launcher.Session{}, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.watched = false // it has been left
	r.turnTo("", "", false)
	return launcher.Session{ID: madeUp + rand.Text()}, nil
}

// patience is what settle asks with, and what ends it.
func (r *Runtime) patience() (context.Context, context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settling == nil {
		r.settling, r.unsettle = context.WithCancel(context.Background())
	}
	return r.settling, r.unsettle
}

// turnTo makes id the session's conversation, "" when the terminal program has yet
// to open it. The caller has r.mu.
func (r *Runtime) turnTo(id, status string, bound bool) {
	if id == "" {
		r.first = ""
	}
	if r.watched {
		r.left = append(r.left, r.id)
	}
	r.id, r.status, r.bound, r.watched, r.gone, r.turn, r.opened = id, status, bound, false, false, "", nil
	r.closes()
	r.wake()
}

func (r *Runtime) now() (id, status, turn string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.id, r.status, r.turn
}

func (r *Runtime) leave(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeoutCause(ctx, restWait, errors.New("the old conversation did not stop"))
	defer cancel()
	stopped := map[string]bool{}
	var no *Refused
	for {
		is, err := get[struct{ Thread thread }](ctx, r.client, askWait, "thread/read", map[string]any{"threadId": id})
		if errors.As(err, &no) && no.Code != overloaded {
			return nil // without a message it ended with the terminal program
		} else if err != nil {
			return err
		}
		turns, err := r.running(ctx, id)
		if err != nil && !errors.As(err, &no) { // it refuses that of a conversation without a message
			return err
		}
		if status := is.Thread.Status.Type; len(turns) == 0 && (status == "idle" || status == "notLoaded") {
			break
		}
		for _, t := range turns {
			if stopped[t] {
				continue
			}
			err := r.client.ask(ctx, askWait, "turn/interrupt", map[string]any{"threadId": id, "turnId": t}, nil)
			if stopped[t] = err == nil; err != nil && !errors.As(err, &no) { // it may have ended by itself
				return err
			}
		}
		select {
		case <-time.After(lookEvery):
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
	return r.client.ask(ctx, askWait, "thread/unsubscribe", map[string]any{"threadId": id}, nil)
}

// overloaded is what the server answers when it takes no request at the moment.
const overloaded = -32001

// running are the turns of a conversation that have not ended, one at most as a
// rule. Only the newest are looked at: a long history would be a long message.
func (r *Runtime) running(ctx context.Context, id string) (turns []string, err error) {
	list, err := get[struct{ Data []turn }](ctx, r.client, openWait, "thread/turns/list", map[string]any{"threadId": id, "limit": 5, "sortDirection": "desc", "itemsView": "notLoaded"})
	for _, t := range list.Data {
		if !slices.Contains([]string{"completed", "failed", "aborted", "interrupted"}, t.Status) {
			turns = append(turns, t.ID)
		}
	}
	return turns, err
}

func (r *Runtime) Command(session launcher.Session, settings []string, first bool) (*exec.Cmd, error) {
	args := r.args
	if !first {
		var unsure error
		if args, unsure = arity.WithoutPrompt(args); unsure != nil && settings == nil {
			return nil, unsure
		}
	}
	r.mu.Lock()
	if r.asks > 0 { // a program that is started again shows them, but takes no answer
		r.opens(r.waits, 0)
	}
	r.mu.Unlock()
	id := session.ID
	switch {
	case strings.HasPrefix(id, madeUp), r.lost(id):
		id = ""
	case settings != nil:
		r.keep(id)
	}
	command := Terminal(r.program, r.server.URL, r.dir, id, titled(settings), args)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir, cmd.Env = r.dir, slices.Concat(r.env, settings)
	return cmd, nil
}

// titled says whether the launcher gives the tab its title.
func titled(settings []string) bool {
	return slices.ContainsFunc(settings, func(set string) bool { return strings.HasPrefix(set, "AGENT_BUS_TITLE_OWNER=") })
}

func (r *Runtime) lost(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.id == id && r.gone
}

var _ launcher.ToolStarter = (*Runtime)(nil)

// StartTools has Codex start again what has ended, in every conversation that is
// open. It does so at once, also between two turns.
func (r *Runtime) StartTools(ctx context.Context) error {
	return r.client.ask(ctx, askWait, "config/mcpServer/reload", nil, nil)
}

// keep makes id the session's conversation, when it is not yet: after a reset that
// failed, the old one goes on.
func (r *Runtime) keep(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.id != id {
		r.turnTo(id, "", true)
	}
}

// Watch opens an old conversation for the launcher too. It comes before the
// session takes its name: only one Codex at a time may write to a conversation, and
// one that has just been left may need a moment.
func (r *Runtime) Watch(ctx context.Context, id string) error {
	if strings.HasPrefix(id, madeUp) {
		return nil
	}
	r.steps.Lock()
	defer r.steps.Unlock()
	r.keep(id)
	for end := time.Now().Add(busyWait); ; {
		err := r.watch(ctx, id)
		var no *Refused
		if !errors.As(err, &no) || !strings.HasSuffix(no.Says, "already has an active writer") {
			return err
		}
		if time.Now().After(end) {
			return fmt.Errorf("another Codex has that conversation open; end it first: %w", err)
		}
		select {
		case <-time.After(lookEvery):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *Runtime) watch(ctx context.Context, id string) error {
	err := r.client.ask(ctx, openWait, "thread/resume", map[string]any{"threadId": id, "excludeTurns": true}, func(answer json.RawMessage) {
		var is struct{ Thread thread }
		json.Unmarshal(answer, &is)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.id == id {
			r.watched, r.status, r.turn = true, is.Thread.Status.Type, ""
		} else { // the terminal program has gone on meanwhile
			r.left = append(r.left, id)
			r.wake()
		}
	})
	if err != nil {
		return err
	}
	return r.look(ctx, id)
}

// look finds the turn that runs, for which there is no word when it began before
// this connection watched.
func (r *Runtime) look(ctx context.Context, id string) error {
	turns, err := r.running(ctx, id)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.id == id && r.status == "active" && len(turns) > 0 {
		r.turn = turns[0]
	}
	return nil
}

type notification struct {
	ThreadID, TurnID string
	Thread           thread
	Status           struct {
		Type        string
		ActiveFlags []string
	}
	Turn turn
	Item turnItem
}

type turnItem struct {
	ID, Type, ClientID, Phase, Text string
	Questions, Content              json.RawMessage
}

// told is what the server says by itself. Every connection hears which
// conversations begin and what state they are in, and only one that watches hears
// of the turns.
func (r *Runtime) told(method string, params json.RawMessage) {
	var p notification
	if json.Unmarshal(params, &p) != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observe(method, p)
}

func (r *Runtime) observe(method string, p notification) {
	switch method {
	case "thread/started": // at the start, or by /new or /fork
		r.open[p.Thread.ID] = true
		if r.takes(p.Thread) {
			if r.first == "" {
				r.first = p.Thread.ID
			}
			r.turnTo(p.Thread.ID, p.Thread.Status.Type, false)
		}
		return
	case "thread/status/changed": // for an older one, by /resume, this is the only word
		known := r.open[p.ThreadID]
		if p.Status.Type == "notLoaded" {
			delete(r.open, p.ThreadID)
			r.opened = slices.DeleteFunc(r.opened, func(id string) bool { return id == p.ThreadID })
		} else if r.open[p.ThreadID] = true; !known && p.ThreadID != r.id {
			r.opened = append(r.opened, p.ThreadID)
			r.wake()
		}
	}
	if p.ThreadID == "" || p.ThreadID != r.id {
		return
	}
	switch method {
	case "thread/status/changed":
		if r.status = p.Status.Type; r.status == "active" {
			r.opens(slices.ContainsFunc(p.Status.ActiveFlags, func(flag string) bool { return strings.HasPrefix(flag, "waitingOn") }), r.asks) // Approval, UserInput
		} else {
			r.turn = "" // the turn's end has set the marker
			r.closes()
		}
		r.wake()
	case "turn/started":
		r.turn = p.Turn.ID
		r.opens(false, 0)
	case "item/completed":
		switch p.Item.Type {
		case "agentMessage":
			if r.stops = ""; launcher.EndsWithStop(p.Item.Text) {
				r.stops = p.TurnID
			}
			var questions []json.RawMessage
			if json.Unmarshal(p.Item.Questions, &questions); len(questions) > 0 {
				r.opens(r.waits, r.asks+len(questions))
			}
		case "userMessage":
			if n := answers(p.Item.Content); n > 0 {
				r.opens(r.waits, r.asks-n)
			}
		}
	case "turn/completed":
		r.waits, r.asks = false, 0 // what is still open can no longer be answered
		if r.turn == p.Turn.ID {
			r.turn = ""
		}
		if r.stops == p.Turn.ID {
			r.mark(launcher.MarkStop)
		} else {
			r.mark(launcher.MarkNone)
		}
	case "thread/closed":
		r.gone, r.watched = !r.watched, false // only one with a message can be watched
		r.closes()
	}
}

// opens shows whether the person is waited for: by Codex, or by open questions. The
// caller has r.mu.
func (r *Runtime) opens(waits bool, asks int) {
	if r.waits, r.asks = waits, max(0, asks); r.waits || r.asks > 0 {
		r.mark(launcher.MarkAsk)
	} else {
		r.mark(launcher.MarkNone)
	}
}

// closes is for when nobody is waited for any more. The marker of a turn's end stays.
// The caller has r.mu.
func (r *Runtime) closes() {
	if r.waits || r.asks > 0 {
		r.opens(false, 0)
	}
}

// answers is how many questions a message of the person's answers. The terminal
// program sends the answers as JSON in tags.
func answers(content json.RawMessage) (n int) {
	var parts []struct{ Text string }
	json.Unmarshal(content, &parts)
	for _, part := range parts {
		if text, is := strings.CutPrefix(part.Text, "<send_user_message_question_reply>"); is {
			var several []json.RawMessage
			json.NewDecoder(strings.NewReader(text)).Decode(&several)
			n += max(1, len(several)) // one alone may stand without brackets
		}
	}
	return n
}

// takes says whether t is a conversation that the terminal program shows, so that
// the session goes along with it.
func (r *Runtime) takes(t thread) bool {
	return t.Parent == "" && !t.Ephemeral && filepath.Clean(t.Cwd) == r.dir
}

func (r *Runtime) wake() {
	select {
	case r.woken <- struct{}{}:
	default:
	}
}

// follow tells the launcher which conversation the terminal program has opened, and
// watches it.
func (r *Runtime) follow() {
	again := time.NewTimer(0)
	defer again.Stop()
	for {
		select {
		case <-r.client.Done():
			return
		case <-r.woken:
		case <-again.C:
		}
		if !r.settle() {
			again.Reset(lookEvery)
		}
	}
}

// newest goes along to the last conversation that was opened, of those that the
// terminal program shows. An error is no answer: Codex has to be asked again.
func (r *Runtime) newest(ctx context.Context) error {
	for {
		r.mu.Lock()
		if len(r.opened) == 0 {
			r.mu.Unlock()
			return nil
		}
		id := r.opened[len(r.opened)-1]
		r.mu.Unlock()
		is, err := get[struct{ Thread thread }](ctx, r.client, askWait, "thread/read", map[string]any{"threadId": id})
		if err != nil && !saysNo(err) {
			return err
		}
		r.mu.Lock()
		if at := slices.Index(r.opened, id); at < 0 {
			// Meanwhile it was closed, or the session went elsewhere.
		} else if later := r.opened[at+1:]; err == nil && r.takes(is.Thread) {
			r.turnTo(id, is.Thread.Status.Type, false)
			r.opened = later
		} else {
			r.opened = slices.Delete(r.opened, at, at+1)
		}
		r.mu.Unlock()
	}
}

// saysNo is an answer of Codex's that does not change when it is asked again.
func saysNo(err error) bool {
	var no *Refused
	return errors.As(err, &no) && no.Code != overloaded
}

// settle says whether there is nothing to do until the server tells something. A
// conversation can be watched once it has a message, so from its first turn on.
func (r *Runtime) settle() bool {
	r.steps.Lock()
	defer r.steps.Unlock()
	ctx, _ := r.patience()
	if r.newest(ctx) != nil {
		return false
	}
	r.mu.Lock()
	id, bound, watched, left := r.id, r.bound, r.watched, r.left
	r.left = nil
	r.mu.Unlock()
	// First these: the bus tools of only one conversation at a time have the session's
	// name. A turn that still runs there goes on to its end.
	for i, old := range left {
		if err := r.client.ask(ctx, askWait, "thread/unsubscribe", map[string]any{"threadId": old}, nil); err != nil && !saysNo(err) {
			r.mu.Lock()
			r.left = append(r.left, left[i:]...)
			r.mu.Unlock()
			return false
		}
	}
	if id != "" && !bound {
		if err := r.rebind(id); err != nil {
			r.stays(id, err)
			return false
		}
		r.refused = ""
		r.mu.Lock()
		r.bound = r.id == id
		r.mu.Unlock()
	}
	if id == "" || watched || r.watch(ctx, id) == nil {
		return true
	}
	_, status, _ := r.now()
	return status != "active"
}

// stays tells the person when the launcher does not go along for longer than a start
// or a reset takes.
func (r *Runtime) stays(id string, why error) {
	switch {
	case r.refused != id:
		r.refused, r.since = id, time.Now()
	case !r.since.IsZero() && time.Since(r.since) > staysWait:
		r.since = time.Time{}
		r.warn("the session does not go along to the conversation that Codex shows, and its messages wait: " + why.Error())
	}
}

// Answers is a launcher.Answering's.
func (r *Runtime) Answers() time.Duration { return endWait }

var _ launcher.Answering = (*Runtime)(nil)

func turnRequest(id, turn string, m launcher.Message) (string, map[string]any) {
	method, params := "turn/start", map[string]any{"threadId": id, "clientUserMessageId": "agent-bus:" + m.ID,
		"input": []any{map[string]any{"type": "text", "text": m.Text, "text_elements": []any{}}}}
	if turn != "" {
		method, params["expectedTurnId"] = "turn/steer", turn
	}
	return method, params
}

// Deliver gives a running turn the message, or begins one with it. Once it is sent,
// the answer is waited for even if the session is ending, but then not for as long:
// without one, nobody could tell whether the message is there.
func (r *Runtime) Deliver(ctx context.Context, session string, m launcher.Message) error {
	later := func(why any) error { return fmt.Errorf("%w: %v", launcher.ErrNotNow, why) }
	id, status, turn := r.now()
	switch {
	case id != session:
		return later("Codex has not opened the conversation yet")
	case status == "notLoaded":
		return later("Codex has closed the conversation")
	case status == "active" && turn == "":
		return later("the running turn is not known yet")
	case ctx.Err() != nil:
		return later(ctx.Err())
	}
	method, params := turnRequest(id, turn, m)
	waiting, enough := context.WithCancel(context.WithoutCancel(ctx))
	defer enough()
	sent := time.Now()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(time.Until(sent.Add(endWait)), enough) })()
	err := r.client.ask(waiting, askWait, method, params, nil)
	var no *Refused
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errNoAnswer):
		return fmt.Errorf("%w: %w", launcher.ErrUnknown, err)
	case !errors.As(err, &no):
		return later(err)
	case no.Code == overloaded, strings.Contains(no.data+no.Says, "ctiveTurnNotSteerable"): // the second is a /compact or a /review
		return later("Codex is busy")
	case turn != "":
		// Perhaps that turn has ended. What the server says now is decisive.
		if r.watch(ctx, id) == nil {
			if _, _, is := r.now(); is != turn {
				return later("another turn runs now")
			}
		}
	}
	return fmt.Errorf("Codex refused it (%d)", no.Code) // its own words may quote the message
}

var _ launcher.Titled = (*Runtime)(nil)

// Title is what the person has called the conversation, or else what Codex has made
// of the first message; nobody can tell which one it is.
func (r *Runtime) Title(ctx context.Context, conversation string) (string, error) {
	id, err := r.titled(conversation)
	if err != nil {
		return "", err
	}
	is, err := get[struct{ Thread thread }](ctx, r.client, askWait, "thread/read", map[string]any{"threadId": id})
	return is.Thread.Name, soon(err)
}

func (r *Runtime) SetTitle(ctx context.Context, conversation, title string) error {
	id, err := r.titled(conversation)
	if err != nil {
		return err
	}
	return soon(r.client.ask(ctx, askWait, "thread/name/set", map[string]any{"threadId": id, "name": title}, nil))
}

// titled is Codex's ID for id, if the server is asked about a title now. Before the
// first message Codex has nowhere to keep one, and the launcher cannot watch the
// conversation. A server that hangs is not asked again and again: once the socket is
// full, a write gets stuck, and that ends the connection and the session with it.
func (r *Runtime) titled(id string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.HasPrefix(id, madeUp) {
		if id = r.first; id != "" && id != r.id {
			return "", launcher.ErrElsewhere
		}
	}
	if id != r.id || !r.watched {
		return "", launcher.ErrNotNow
	} else if r.client.silent.Load() {
		return "", launcher.ErrSilent
	}
	return id, nil
}

// soon has everything asked again but what Codex has clearly refused.
func soon(err error) error {
	var no *Refused
	if err == nil || errors.As(err, &no) && no.Code != overloaded {
		return err
	}
	return fmt.Errorf("%w: %v", launcher.ErrNotNow, err)
}

// Tools of a conversation that still runs, such as a helper's, go on after a reset. The
// next conversation has its own beside them, so nothing waits for their end.
func (r *Runtime) Tools() launcher.Tools { return launcher.ToolsServe }

// Down is closed when the connection ends, and it does with the server.
func (r *Runtime) Down() <-chan struct{} { return r.client.Done() }

func (r *Runtime) Close() error {
	if r.client != nil {
		r.client.Close()
	}
	if r.server != nil {
		r.server.Stop()
	}
	if r.folder == "" {
		return nil
	}
	return os.RemoveAll(r.folder)
}
