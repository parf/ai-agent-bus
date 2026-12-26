package launcher

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"time"
)

// Whoever can read a session's private file may ask its launcher: the session,
// its bus tools and its shell, and another launcher of this user
// (docs/06-launchers.md#one-live-session-per-name).

const (
	smallBody = 4 << 10  // of every request but /state
	stateBody = 1 << 20  // a Stop hook carries the last answer
	mailBody  = 16 << 20 // of /deliver: what the light client takes for a whole message (link.MaxMessage)
)

// controlWait keeps another account of this machine from holding connections open.
var controlWait = 10 * time.Second // a test waits less

// Control is the address at which a launcher takes requests about its session.
type Control struct {
	addr, key string
	stateKey  string // for /state alone
	server    *http.Server
}

// Format keeps the key out of every text.
func (c *Control) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "control(%s)", c.addr) }

// Answers are who answers a session's requests.
type Answers struct {
	HandOver func(name string) (string, error)                             // to the launcher that waits for it; the answer is in words
	Arm      func(name, proof, reason string, account int) (string, error) // account is 0 for the same one
	Commit   func(id string) error
	Deliver  func(Message) bool                 // false: the session ends without it
	Warn     func(line string)                  // of a message that Deliver never gets
	Label    func(text *string) (Labels, error) // the tab's
	State    func(sent []byte)                  // an event of the runtime's program, or nil
	Bind     func(sent []byte) (string, error)  // the runtime's, or nil
	Rename   func(title string) (string, error) // "": as the conversation is called now
	Fork     func(id string) (string, error)    // the name for the fork with that ID
}

// Serve takes requests from now on, on a free port of this machine's own
// address and with a key of its own.
func Serve(to Answers) (*Control, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	c := &Control{addr: "http://" + l.Addr().String(), key: rand.Text(), stateKey: rand.Text()}
	c.server = &http.Server{
		Handler: c.handler(to),
		// For a whole request, and for a connection without one. An answer may take
		// longer: nothing in it looks at the request again.
		ReadTimeout: controlWait, IdleTimeout: controlWait,
		MaxHeaderBytes: 16 << 10,
		ErrorLog:       log.New(io.Discard, "", 0), // the screen is the session's
	}
	go c.server.Serve(l)
	return c, nil
}

// Tell puts into a session's file how its launcher is reached.
func (c *Control) Tell(env map[string]string) {
	env["AGENT_BUS_CONTROL_ADDR"], env["AGENT_BUS_CONTROL_TOKEN"] = c.addr, c.key
}

// StateEnv is for the environment of a runtime's program that reports what it does.
func (c *Control) StateEnv() string { return stateToken + "=" + c.stateKey }

// Close ends every request at once, one that is being answered too.
func (c *Control) Close() error { return c.server.Close() }

func (c *Control) handler(to Answers) http.Handler {
	want, wantState := []byte("Bearer "+c.key), []byte("Bearer "+c.stateKey)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		given := []byte(r.Header.Get("Authorization"))
		all, state := subtle.ConstantTimeCompare(given, want), subtle.ConstantTimeCompare(given, wantState)
		if all != 1 && (state != 1 || r.Method != http.MethodPost || r.URL.Path != "/state") {
			say(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		path := r.URL.Path
		if r.Method != http.MethodPost {
			path = ""
		}
		switch path {
		case "/take-over":
			var asked struct{ Name any }
			if err := small(w, r, &asked); err != nil {
				say(w, http.StatusConflict, err.Error())
			} else if name, _ := asked.Name.(string); name == "" {
				say(w, http.StatusBadRequest, "name must be a non-empty string")
			} else if answer, err := to.HandOver(name); err != nil {
				say(w, http.StatusConflict, err.Error())
			} else {
				say(w, http.StatusOK, answer)
			}
		case "/deliver":
			mail(w, r, to.Deliver, to.Warn)
		case "/bind":
			var sent json.RawMessage
			if to.Bind == nil {
				say(w, http.StatusNotFound, "not found")
			} else if err := small(w, r, &sent); err != nil {
				say(w, http.StatusBadRequest, err.Error())
			} else if answer, err := to.Bind(sent); err != nil {
				say(w, http.StatusConflict, err.Error())
			} else {
				say(w, http.StatusOK, answer)
			}
		case "/state":
			// A Claude hook: always an empty 204, so that nothing in it reads as a decision.
			if sent, err := io.ReadAll(http.MaxBytesReader(w, r.Body, stateBody)); err == nil && to.State != nil {
				to.State(sent)
			}
			w.WriteHeader(http.StatusNoContent)
		case "/rename":
			var asked struct{ Name any }
			if err := small(w, r, &asked); err != nil {
				say(w, http.StatusBadRequest, err.Error())
			} else if name, text := asked.Name.(string); asked.Name != nil && (!text || strings.TrimSpace(name) == "") {
				say(w, http.StatusBadRequest, "name must be a non-empty string")
			} else if answer, err := to.Rename(name); err != nil {
				say(w, http.StatusBadRequest, err.Error())
			} else {
				say(w, http.StatusOK, answer)
			}
		case "/fork":
			var asked struct{ ID any }
			if err := small(w, r, &asked); err != nil {
				say(w, http.StatusBadRequest, err.Error())
			} else if id, _ := asked.ID.(string); !sessionID.MatchString(id) {
				say(w, http.StatusBadRequest, "id must be a session id")
			} else if name, err := to.Fork(id); err != nil {
				say(w, http.StatusBadRequest, err.Error())
			} else {
				say(w, http.StatusOK, name)
			}
		case "/label":
			label(w, r, to.Label)
		case "/reset":
			resetRequest(w, r, to.Arm, to.Commit)
		default:
			say(w, http.StatusNotFound, "not found")
		}
	})
}

// resetRequest takes both steps of a reset. Only known fields: a session that asks
// for something else is refused and never half-served.
func resetRequest(w http.ResponseWriter, r *http.Request, arm func(name, proof, reason string, account int) (string, error), commit func(string) error) {
	var asked any // not a struct: that would take keys in another case, and drop others
	if err := small(w, r, &asked); err != nil {
		say(w, http.StatusConflict, err.Error())
		return
	}
	fields, ok := asked.(map[string]any)
	if !ok {
		say(w, http.StatusBadRequest, "reset payload must be an object")
		return
	}
	if given, there := fields["commit"]; there {
		if id, ok := given.(string); !ok || len(fields) != 1 {
			say(w, http.StatusBadRequest, "commit must be the armed reset id alone")
		} else if err := commit(id); err != nil {
			say(w, http.StatusConflict, err.Error())
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	name, named := fields["name"].(string)
	proof, proven := fields["proof"].(string)
	given, there := fields["reason"]
	reason, text := given.(string)
	to, account := fields["account"]
	number, _ := to.(float64)
	delete(fields, "account")
	delete(fields, "name")
	delete(fields, "proof")
	delete(fields, "reason")
	switch {
	case !named || !proven:
		say(w, http.StatusBadRequest, "reset needs the session's name and reset proof; nothing was reset")
	case account && (number != math.Trunc(number) || number < 1 || number > mostAccounts):
		say(w, http.StatusBadRequest, fmt.Sprintf("account must be an integer from 1 to %d; nothing was reset", mostAccounts))
	case len(fields) > 0:
		say(w, http.StatusBadRequest, "a reset takes only a reason and an account; nothing was reset")
	case there && !text:
		say(w, http.StatusBadRequest, "reason must be a string; nothing was reset")
	default:
		if id, err := arm(name, proof, reason, int(number)); err != nil {
			say(w, http.StatusConflict, err.Error())
		} else {
			say(w, http.StatusOK, id)
		}
	}
}

// label sets the tab's label, or tells it when none is given.
func label(w http.ResponseWriter, r *http.Request, set func(*string) (Labels, error)) {
	var asked struct{ Label any }
	if err := small(w, r, &asked); err != nil {
		say(w, http.StatusBadRequest, err.Error())
		return
	}
	var text *string
	if given, ok := asked.Label.(string); ok {
		text = &given
	} else if asked.Label != nil {
		say(w, http.StatusBadRequest, "label must be a string")
		return
	}
	labels, err := set(text)
	if err != nil {
		say(w, http.StatusBadRequest, err.Error())
		return
	}
	var answer strings.Builder
	out := json.NewEncoder(&answer)
	out.SetEscapeHTML(false) // a session reads it
	out.Encode(labels)
	say(w, http.StatusOK, strings.TrimSpace(answer.String()))
}

// mail takes a message from the session's light client. The answer comes once the
// message is done with, perhaps after hours. A light client that is gone by then, as
// at a reset, or that comes again with it, changes nothing. After a 400 it drops the
// message, so that is only for one that was read whole. After a 503 it brings it again,
// and the bus keeps it until then, also for the next session when this one ends.
func mail(w http.ResponseWriter, r *http.Request, deliver func(Message) bool, warn func(string)) {
	var m Message
	err := read(w, r, mailBody, &m)
	if err == nil && (m.ID == "" || m.Text == "") {
		err = errors.New("a message has an id and a text")
	}
	switch {
	case errors.Is(err, errCut):
		say(w, http.StatusServiceUnavailable, err.Error())
	case err != nil:
		warn("a message from the bus is dropped: " + err.Error())
		say(w, http.StatusBadRequest, err.Error())
	case deliver(m):
		w.WriteHeader(http.StatusNoContent)
	default:
		say(w, http.StatusServiceUnavailable, "the session has ended")
	}
}

var errCut = errors.New("the request did not arrive whole")

// small reads a request's few fields. Its errors never quote the request.
func small(w http.ResponseWriter, r *http.Request, into any) error {
	return read(w, r, smallBody, into)
}

func read(w http.ResponseWriter, r *http.Request, most int64, into any) error {
	text, err := io.ReadAll(http.MaxBytesReader(w, r.Body, most))
	if big := (*http.MaxBytesError)(nil); errors.As(err, &big) {
		return errors.New("request body too large")
	}
	if err != nil {
		return errCut
	}
	if json.Unmarshal(text, into) != nil {
		return errors.New("the request cannot be read")
	}
	return nil
}

func say(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain;charset=utf-8")
	w.WriteHeader(status)
	io.WriteString(w, text)
}
