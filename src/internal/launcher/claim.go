package launcher

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/askai"
	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/egress"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/version"
)

// Claim is one start's way to its bus name: Take gets it, and Abandon ends a
// start that did not come as far as running Claude. The caller has the
// session's own lock already, and closes Locks at the end.
type Claim struct {
	Owner *busclient.Client // the person's own
	// Dial connects as the session.
	Dial     func(addr, token string) (*busclient.Client, error)
	Locks    *Locks
	Bindings Bindings
	Runs     string                      // the folder of the launchers' run directories
	Warn     func(string)                // one line for the person
	Ready    func(context.Context) error // says why the session cannot run, once Session is chosen and before the bus knows of the start; may be nil

	Runtime  string
	Cwd      string
	Addr     string       // of the daemon, as FindBus gives it: AGENT_BUS_ADDR may not be set
	Realm    string       // AGENT_BUS_REALM
	Route    egress.Route // the way out that the environment asks for, with paths from the folder of the start
	Explicit string       // AGENT_BUS_NAME, in small letters; "" lets the launcher choose
	AskAI    bool
	Account  int   // the person's account that a flag chose, for the tab's glyph; 0: the runtime's home says it
	Untitled bool  // the launcher makes up no title: the runtime gives every conversation one itself
	Start    Start // which session is asked for
	Session  Session
	Saved    *Binding // the session's, or nil
	Options  Options

	made    map[string]any // the record as the bus made it for this start
	name    string         // of that record
	unknown bool           // the bus may have made it: its answer is missing
	bound   bool           // the session's binding names it
	taken   string         // the name that was taken from a running session

	own   string // a name that this very session reads: its rename may keep it
	proof string // shows that the session itself asks for its reset

	once  sync.Once
	end   time.Time       // when an ending start stops trying
	hurry context.Context // ends when the person does not even wait for that; nil: never
}

// giveBackWait is what an ending start may take for all it still asks the bus.
const giveBackWait = 2 * time.Second

// Named is a session that has its name.
type Named struct {
	Name, Base string
	Label      string // for the terminal's title
	Descr      string
	Addr       string // where the session finds the daemon
	Token      string
	Bus        *busclient.Client // speaks as the session
}

// Format keeps the token out of every text.
func (n Named) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "named(%s)", n.Name) }

var (
	automaticDescr = regexp.MustCompile(`^(claude|codex|opencode) /.*$`)
	userSocket     = regexp.MustCompile(`^user-.*\.sock$`)
)

// launchedRefusal is what a start says when the session's bus name is held by
// a launcher that has not let go of it.
const launchedRefusal = askai.LaunchedRefusal

// Take gets the session its name: the one asked for, the one it had, or a new
// one that nobody has. The bus decides between two starts that want the same new
// name, the lock between two that want one that exists.
//
// When ctx ends, Take stops before the next step. An error goes through Abandon.
func (c *Claim) Take(ctx context.Context) (Named, error) {
	defer context.AfterFunc(ctx, func() { c.ending() })()
	if c.Addr == "" {
		return Named{}, errors.New("the launcher has no address for the session's bus")
	}
	if c.Ready != nil {
		if err := c.Ready(ctx); err != nil {
			return Named{}, err
		}
	}
	previous := c.Saved
	if previous != nil && previous.Name == "Ask AI" {
		previous = nil // a label, no bus name to go on with or to release
	}
	n := Named{Base: c.Explicit, Addr: c.Addr}
	if n.Base == "" {
		where := c.Session.Title
		if where == "" {
			where = c.Cwd
		}
		n.Base = AutomaticName(c.Runtime, where, c.Realm, previous)
	}
	saved := c.Explicit
	if saved == "" && previous != nil && previous.Base == n.Base {
		saved = previous.Name
	}
	if err := c.claim(ctx, &n, saved, previous); err != nil {
		return Named{}, err
	}
	if err := c.Bindings.Save(c.Session.ID, Binding{n.Name, n.Base}); err != nil {
		return Named{}, err
	}
	c.bound = true
	if previous != nil && previous.Name != n.Name {
		if err := c.release(ctx, previous.Name); err != nil {
			c.Warn(fmt.Sprintf("new address %s; old address %s retained: %v", n.Name, previous.Name, err))
		}
	}
	if err := ctx.Err(); err != nil {
		return Named{}, err
	}
	if err := c.connect(ctx, &n); err != nil {
		return Named{}, err
	}
	return n, nil
}

// release drops the record of the session's earlier name, unless another session
// has been started under it meanwhile.
func (c *Claim) release(ctx context.Context, name string) error {
	if ok, err := c.Locks.Lock(nameLock(name)); err != nil {
		return err
	} else if !ok {
		return errors.New("another session has it")
	}
	err := c.Owner.Unregister(ctx, name)
	if refused(err, http.StatusNotFound) {
		err = nil
	}
	return errors.Join(err, c.Locks.Unlock(nameLock(name)))
}

// claim locks a name and its label, and registers the record. saved is a name
// that the session has or that was asked for; without it a new one is made from
// n.Base, with a number when others have it.
func (c *Claim) claim(ctx context.Context, n *Named, saved string, previous *Binding) error {
	records, err := c.Owner.Records(ctx, "", "")
	if err != nil {
		return err
	}
	refuseLive := func() error {
		most := 0
		if saved == c.own {
			most = 1
		}
		if r := find(records, saved); saved != "" && !c.Options.TakeOver && r != nil && r.Readers != nil && *r.Readers > most {
			return fmt.Errorf("%s is already live", saved)
		}
		return nil
	}
	if err := refuseLive(); err != nil {
		return err
	}
	n.Name = saved
	switch {
	case saved != "" && c.Options.TakeOver:
		taken, err := takeOver(ctx, c.Locks, c.Runs, saved, c.Warn)
		if taken {
			c.taken = saved
			if err != nil {
				c.Warn(err.Error())
			}
		} else if err != nil {
			return err
		}
	case saved != "":
		if ok, err := c.Locks.Lock(nameLock(saved)); err != nil {
			return err
		} else if !ok {
			return errors.New(launchedRefusal)
		}
	}
	title := c.Session.Title
	if title == "" {
		title = c.Runtime + "(" + c.Cwd + ")"
	}
	for number := 1; ; number++ {
		if saved == "" {
			if number, err = c.lockNew(ctx, n, number); err != nil {
				return err
			}
		}
		// Asked again under the lock: launchers that start together each need to
		// see what the others already took.
		if records, err = c.Owner.Records(ctx, "", ""); err != nil {
			return err
		}
		if err := refuseLive(); err != nil {
			return err
		}
		if err := c.label(n, title, records, previous); err != nil {
			return err
		}
		err := c.register(ctx, n, saved == "", records, previous)
		if saved != "" || !refused(err, http.StatusPreconditionFailed) {
			return err
		}
		// Somebody registered the name after the listing.
		if err := errors.Join(c.Locks.Unlock(nameLock(n.Name)), c.Locks.Unlock("label:"+n.Label)); err != nil {
			return err
		}
	}
}

// lockNew locks the first free name from number on. One that is registered is
// not even locked for a moment: its session may be starting right now.
func (c *Claim) lockNew(ctx context.Context, n *Named, number int) (int, error) {
	for ; ; number++ {
		n.Name = NumberedName(n.Base, number)
		records, err := c.Owner.Records(ctx, "", "")
		if err != nil {
			return 0, err
		}
		if find(records, n.Name) != nil {
			continue
		}
		if ok, err := c.Locks.Lock(nameLock(n.Name)); ok || err != nil {
			return number, err
		}
	}
}

// label locks a title that no other record and no other start has.
func (c *Claim) label(n *Named, title string, records []protocol.Record, previous *Binding) error {
	used := map[string]bool{}
	for _, r := range records {
		if r.Name != n.Name && (previous == nil || r.Name != previous.Name) {
			used[r.Descr] = true
		}
	}
	n.Label = title
	for number := 2; ; number++ {
		if !used[n.Label] {
			if ok, err := c.Locks.Lock("label:" + n.Label); ok || err != nil {
				return err
			}
		}
		n.Label = fmt.Sprintf("%s #%d", title, number)
	}
}

func (c *Claim) register(ctx context.Context, n *Named, isNew bool, records []protocol.Record, previous *Binding) error {
	existing := find(records, n.Name)
	var was protocol.Record
	if existing != nil {
		was = *existing
	}
	switch {
	case c.Options.Description != nil:
		n.Descr = *c.Options.Description
	case was.Descr == "" || automaticDescr.MatchString(was.Descr):
		n.Descr = c.Runtime + " " + c.Cwd
	default:
		n.Descr = was.Descr
	}
	tags := was.Tags
	if c.Options.TagsSet {
		tags = c.Options.Tags
	} else if tags == nil && previous != nil {
		if r := find(records, previous.Name); r != nil {
			tags = r.Tags
		}
	}
	tags = append(slices.Clone(tags), "ai-cli", c.Runtime)
	// A session is the person's, not for the shared pages
	// (docs/03-records.md#personal-and-shared). An Owner who said otherwise of
	// an existing record is not overruled.
	if existing == nil || slices.Contains(was.Tags, "personal") {
		tags = append(tags, "personal")
	}
	tags, err := protocol.NormalizeTags(tags)
	if err != nil {
		return err
	}
	allow := []string{} // Ask AI's: the person alone (docs/02-access.md#acl)
	if !c.AskAI {
		allow = append(slices.Clone(was.Allow), "@owner") // the bus drops a second one
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if isNew {
		return c.create(ctx, n.Name, protocol.Record{Name: n.Name, Kind: protocol.KindAgent, Descr: n.Descr, Allow: allow, Tags: tags})
	}
	// Not as a protocol.Record: that leaves an empty list out, and the bus would
	// keep the grants that are there.
	if _, err := c.Owner.Post(ctx, "/register", nil, map[string]any{"name": n.Name, "kind": protocol.KindAgent, "descr": n.Descr, "allow": allow, "tags": tags}); err != nil {
		return err
	}
	if c.Options.TagsSet && existing != nil {
		// A registration only adds tags.
		_, err = c.Owner.Post(ctx, "/manage", nil, map[string]any{"name": n.Name, "tags": tags})
	}
	return err
}

// create registers a name that nobody has. A start that ends meanwhile still
// waits for the answer as long as it may: only the answer says that the record
// is this start's.
func (c *Claim) create(ctx context.Context, name string, record protocol.Record) error {
	asking, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	defer context.AfterFunc(ctx, func() {
		select {
		case <-time.After(time.Until(c.ending())):
			cancel()
		case <-c.patience().Done():
			cancel()
		case <-asking.Done():
		}
	})()
	answer, err := c.Owner.Register(asking, record, true)
	if err != nil {
		if !clearNo(err) {
			c.name, c.unknown = name, true
		}
		return err
	}
	c.name = name
	c.unknown = json.Unmarshal(answer, &c.made) != nil
	delete(c.made, "token") // there when an Agent starts the session
	return ctx.Err()
}

// connect speaks as the session, and makes sure that the bus agrees.
//
// On the person's own socket the bus takes the session's token, so the session
// stays on that one socket: it is all that is forwarded to another host
// (docs/02-access.md#local-socket). An older bus answers as the person there, and
// then the session moves to the shared socket beside it.
func (c *Claim) connect(ctx context.Context, n *Named) error {
	token, err := c.Owner.Token(ctx, n.Name)
	if err != nil {
		return err
	}
	n.Token = token
	if n.Bus, err = c.Dial(n.Addr, token); err != nil {
		return err
	}
	you, err := n.Bus.Who(ctx)
	if you != n.Name && userSocket.MatchString(filepath.Base(n.Addr)) {
		n.Bus.Close()
		n.Addr = filepath.Join(filepath.Dir(n.Addr), "bus.sock")
		if n.Bus, err = c.Dial(n.Addr, token); err != nil {
			return err
		}
		you, err = n.Bus.Who(ctx)
	}
	if err == nil && you != n.Name {
		err = errors.New("bus listener did not authenticate the session identity")
	}
	if err != nil {
		n.Bus.Close()
	}
	return err
}

// Abandon ends a start before Claude's process runs, for whatever reason err
// says, and gives err back as the person should read it. A name that this start
// made up is given back, so that the next start gets it and not a numbered one.
// A session that had a name before keeps the new one once its binding has it:
// the next start finds it there.
// A name that existed stays, and so does one that was taken over: the old
// session cannot safely have it back.
//
// Abandon takes no longer than two seconds, counted from the end of Take's
// context if that ended, and stops at once when hurry ends. The name is given
// back only while this start has it: a running session can take it over from the
// moment its file is written.
func (c *Claim) Abandon(err error) error {
	if c.name != "" && (c.Saved == nil || !c.bound) && c.Locks.Holds(nameLock(c.name)) {
		ctx, cancel := context.WithDeadline(c.patience(), c.ending())
		defer cancel()
		if why := c.giveBack(ctx); why != nil {
			c.Warn(fmt.Sprintf("%s stays registered: %v", c.name, why))
		}
	}
	if err != nil && c.taken != "" {
		return fmt.Errorf("%w; %s was already taken from the running session; start again to use it", err, c.taken)
	}
	return err
}

func (c *Claim) patience() context.Context {
	if c.hurry == nil {
		return context.Background()
	}
	return c.hurry
}

func (c *Claim) ending() time.Time {
	c.once.Do(func() { c.end = time.Now().Add(giveBackWait) })
	return c.end
}

// Of a listed record, what says how it is and not what somebody made of it. The
// session itself has used its token, and reads nothing before Claude runs. Only
// a listing says the status of a record that has none; to change it is an edit,
// and every edit moves the record's "at".
var liveFields = []string{"can_manage", "can_transfer", "readers", "last_used", "status"}

// giveBack drops the record that this start made, unless somebody has changed or
// used it since, or another record names it: the bus takes a dropped name out of
// every access list. The bus has no "drop it if it is unchanged", so a change
// between the look and the drop is lost, and so are a lock, a big file and a
// grant in a record that the person cannot see: no listing shows them. When a
// drop hangs until the time is up, the binding stays, though the record may be
// gone.
func (c *Claim) giveBack(ctx context.Context) error {
	all, at, err := c.look(ctx)
	if err != nil {
		return err
	}
	if at >= 0 {
		if c.unknown {
			return errors.New("the bus did not say whether this start made it")
		}
		now, made := all[at], c.made
		for _, key := range liveFields {
			delete(now, key)
			delete(made, key)
		}
		if !reflect.DeepEqual(now, made) {
			return errors.New("somebody has changed or used it")
		}
		for i, other := range all {
			if i != at && names(other, c.name) {
				return fmt.Errorf("%v names it", other["name"])
			}
		}
		var kv struct{ Values map[string][]json.RawMessage }
		raw, err := c.Owner.Get(ctx, "/kv/list", url.Values{"record": {c.name}})
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &kv); err != nil {
			return errors.New("its key-value store cannot be read")
		}
		for _, values := range kv.Values {
			if len(values) > 0 {
				return errors.New("it has stored values")
			}
		}
		if err := c.Owner.Unregister(ctx, c.name); err != nil && !refused(err, http.StatusNotFound) {
			if clearNo(err) {
				return err
			}
			// It may be done all the same.
			if _, at, lookErr := c.look(ctx); lookErr != nil || at >= 0 {
				return err
			}
		}
	}
	if c.Saved != nil {
		return nil // the binding still has the name from before
	}
	if err := c.Bindings.Forget(c.Session.ID); err != nil {
		c.Warn(fmt.Sprintf("could not forget the name %s: %v", c.name, err))
	}
	return nil
}

// look lists every record that the person sees, and says where the one of this
// start is, or -1. Not as protocol.Record: a field that this program does not
// know is a change too.
func (c *Claim) look(ctx context.Context) (all []map[string]any, at int, err error) {
	raw, err := c.Owner.List(ctx, "", "")
	if err != nil {
		return nil, 0, err
	}
	if json.Unmarshal(raw, &all) != nil {
		return nil, 0, errors.New("the bus's listing cannot be read")
	}
	return all, slices.IndexFunc(all, func(r map[string]any) bool { return r["name"] == c.name }), nil
}

// names says whether name is one of the values in v, or a grant to it with
// roles, "#a(read)", which the bus drops with the name too.
func names(v any, name string) bool {
	switch v := v.(type) {
	case string:
		actor, _, _ := strings.Cut(v, "(")
		return strings.TrimSpace(actor) == name
	case []any:
		return slices.ContainsFunc(v, func(v any) bool { return names(v, name) })
	case map[string]any:
		for _, v := range v {
			if names(v, name) {
				return true
			}
		}
	}
	return false
}

func find(records []protocol.Record, name string) *protocol.Record {
	if i := slices.IndexFunc(records, func(r protocol.Record) bool { return r.Name == name }); i >= 0 {
		return &records[i]
	}
	return nil
}

func refused(err error, status int) bool {
	var no *busclient.Refusal
	return errors.As(err, &no) && no.Status == status
}

// clearNo: the bus itself refused, so nothing was done. After anything else, a
// gateway's answer among them, it may have been.
func clearNo(err error) bool {
	var no *busclient.Refusal
	return errors.As(err, &no) && no.Status >= 400 && no.Status < 500 && no.Status != http.StatusRequestTimeout && no.Status != http.StatusTooManyRequests
}

// SessionEnv is what a session's own file, bus-env.json in its run directory,
// tells its bus tools and agent-bus in its shell. face is the program that
// serves the tools. env is the launcher's environment. The launcher adds how it
// can be reached itself.
func (c *Claim) SessionEnv(n Named, env []string, file, face string) map[string]string {
	push := "off" // the launcher delivers
	if c.Runtime == "claude" {
		push = "claude"
	}
	out := map[string]string{
		"AGENT_BUS_SESSION_ID":   c.Session.ID,
		"AGENT_BUS_NAME":         n.Name,
		"AGENT_BUS_TOKEN":        n.Token,
		"AGENT_BUS_ADDR":         n.Addr,
		"AGENT_BUS_RUNTIME":      c.Runtime,
		"AGENT_BUS_DESCR":        n.Descr,
		"AGENT_BUS_CWD":          c.Cwd,
		"AGENT_BUS_PUSH":         push,
		"AGENT_BUS_SESSION_FILE": file,
		"AGENT_BUS_MCP_ENTRY":    face,
		lightRelease:             version.String,
	}
	for _, key := range []string{"AGENT_BUS_TLS_FINGERPRINT", "AGENT_BUS_BIGFILE_DIR"} {
		for _, entry := range env {
			if value, ok := strings.CutPrefix(entry, key+"="); ok {
				out[key] = value
			}
		}
	}
	if route := c.Route.Text(); route != "" {
		out[routeKey] = route
	}
	if c.Options.TakeOver {
		out["AGENT_BUS_TAKEOVER"] = "1"
	}
	if !c.AskAI {
		if c.proof == "" {
			c.proof = rand.Text()
		}
		out["AGENT_BUS_RESET_PROOF"] = c.proof
	}
	return out
}

// WriteSession writes a session's file whole, for the person alone.
func WriteSession(file string, env map[string]string) error { return writeSession(file, env) }
