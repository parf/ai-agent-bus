// Package api translates HTTP requests and #bus envelopes into core calls.
// Authority stays in core. See src/MODULES.md.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/auth"
	"github.com/parf/ai-agent-bus/internal/core"
	"github.com/parf/ai-agent-bus/internal/locks"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Dial is how every client reaches the daemon: HTTP over a unix socket or
// over loopback, the same protocol on both. One place, because the CLI and
// the dashboard are two processes that must agree about it.
// See docs/02-access.md#local-socket.
// RestartForSockets is what agent-bus-admin says when an account-map change
// waits for a restart to be served, and what setup looks for to restart: one
// sentence, so the two cannot drift apart.
const RestartForSockets = "saved; restart agent-busd to apply the socket change"

func Dial(addr string) (*http.Client, string) {
	if addr == "" {
		var err error
		addr, err = DefaultSocketPath()
		if err != nil {
			return failedSocketDial(err)
		}
	}
	if strings.HasPrefix(addr, "https://") {
		return dialTLS(addr)
	}
	client := &http.Client{Timeout: 2 * time.Minute}
	if strings.HasPrefix(addr, "http://") {
		return client, strings.TrimSuffix(addr, "/")
	}
	client.Transport = &http.Transport{
		IdleConnTimeout: 90 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if err := checkHostTestSocket(addr); err != nil {
				return nil, err
			}
			c, err := (&net.Dialer{}).DialContext(ctx, "unix", addr)
			if err != nil {
				return nil, fmt.Errorf("no daemon found at %s: %w", addr, err)
			}
			return c, nil
		},
	}
	return client, "http://unix"
}

// DialClient respects an explicit address or discovers the local socket.
func DialClient(addr string) (*http.Client, string) {
	if err := ExplicitSocketMissing(addr); err != nil {
		return failedSocketDial(err)
	}
	if addr == "" {
		var err error
		addr, err = DiscoverClientSocket(os.Getenv("AGENT_BUS_TOKEN") != "")
		if err != nil {
			return failedSocketDial(err)
		}
	}
	return Dial(addr)
}

func failedSocketDial(err error) (*http.Client, string) {
	return &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, err
	}}}, "http://unix"
}

// The one thing a call carries. There is no name beside it: the token backs
// exactly one principal, so a name on the wire could only agree or be a typo.
// See docs/02-access.md#what-a-call-carries.
const HeaderToken = "X-Agent-Bus-Token"

const maxWait = 60 * time.Second

type Server struct {
	journal          ports.Journal
	calls            func(time.Time) protocol.CallStats
	bus              *core.Bus
	tokens           *auth.Tokens
	localAccount     func(string) error
	protectedAccount string
	// Shared locks, memory only (docs/01-identity-and-authority.md#shared-locks).
	locks *locks.Store
	// Where a User's ssh key is added, and the program it is forced to; empty
	// keeps keys a host-side change.
	sshKeys, sshToken string
	backupDirectory   string
	// Where a browser that arrived here is sent instead. Empty means the
	// root is not served at all, which is what it was before.
	dash string
}

// LocalAccounts supplies the host-only half of account-map validation. Core
// decides authority and principal standing; the assembled daemon decides
// whether an OS account exists. The daemon service account's implicit socket
// is deliberately outside the editable map.
func (s *Server) LocalAccounts(protected string, validate func(string) error) {
	s.protectedAccount, s.localAccount = protected, validate
}

// Dashboard says where a person who opened the API in a browser should have
// gone. The daemon cannot work it out: the dashboard is a separate process
// that picks its own port from whether it found a certificate
// (docs/05-discovery.md#where-it-listens), so it is told rather than guessed.
// Nowhere is a real answer, and it has to survive normalisation: an empty
// url trimmed and re-slashed would be "/", which is this root redirecting to
// itself for as long as the browser is willing.
func (s *Server) Dashboard(url string) {
	if url == "" {
		s.dash = ""
		return
	}
	s.dash = strings.TrimSuffix(url, "/") + "/"
}

// Close ends the server's own background work: the lock table's expiry
// sweep, so a stopped server leaks nothing.
func (s *Server) Close() { s.locks.Stop() }

func New(bus *core.Bus, tokens *auth.Tokens, owner string) *Server {
	if err := bus.EstablishDaemonOwner(owner); err != nil {
		panic(err)
	}
	// Credentials are checked against already established principal IDs.
	bus.BindCredentials(tokens)
	return &Server{bus: bus, tokens: tokens, locks: locks.New()}
}

// guard turns a handler that needs a caller into one that does not, by
// working out who the caller is. Two ways: the token on the request, and the
// socket it arrived on.
type guard func(func(http.ResponseWriter, *http.Request, protocol.Name)) http.HandlerFunc

// Handler serves the listeners anyone can reach, where a request carries its
// own token.
func (s *Server) Handler() http.Handler { return s.routes(s.auth) }

// HandlerFor serves one account's own socket. The socket is the credential:
// it stands in for the token, it is not an exemption from having one.
// See docs/02-access.md#local-socket.
func (s *Server) HandlerFor(principal protocol.Name) http.Handler {
	return s.routes(s.onSocket(func() (protocol.Name, error) { return principal, nil }))
}

// HandlerForOwner serves the daemon account's socket, which speaks for the
// daemon Owner as of each request: a transfer moves it without a restart.
func (s *Server) HandlerForOwner() http.Handler {
	return s.routes(s.onSocket(func() (protocol.Name, error) {
		return protocol.ParseName(s.bus.DaemonOwner())
	}))
}

func (s *Server) routes(g guard) http.Handler {
	// Authenticate before validating private request fields, as for JSON bodies.
	authenticated := g
	g = func(next func(http.ResponseWriter, *http.Request, protocol.Name)) http.HandlerFunc {
		return authenticated(func(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
			if !s.query(w, r) {
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), heldKey{}, heldBy{caller.String(), credentialOf(r)}))
			next(w, r, caller)
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /identity", s.identity)
	mux.HandleFunc("GET /status", g(s.status))
	mux.HandleFunc("POST /records/export", g(s.exportRecords))
	mux.HandleFunc("POST /records/import", g(s.importRecords))
	mux.HandleFunc("POST /runner/backup-keys", g(s.runnerBackupKeys))
	mux.HandleFunc("POST /register", g(s.audited("register", s.register)))
	mux.HandleFunc("POST /unregister", g(s.audited("unregister", s.unregister)))
	mux.HandleFunc("POST /manage", g(s.audited("manage", s.manage)))
	mux.HandleFunc("POST /owner", g(s.audited("transfer-daemon-owner", s.owner)))
	mux.HandleFunc("GET /accounts", g(s.accounts))
	mux.HandleFunc("POST /lock", g(s.lockTake))
	mux.HandleFunc("POST /try-lock", g(s.lockTake))
	mux.HandleFunc("POST /release", g(s.lockRelease))
	mux.HandleFunc("POST /release-force", g(s.audited("release --force", s.lockReleaseForce)))
	mux.HandleFunc("POST /extend", g(s.lockExtend))
	mux.HandleFunc("GET /holders", g(s.lockHolders))
	mux.HandleFunc("GET /schedule", g(s.scheduleGet))
	mux.HandleFunc("GET /schedule/list", g(s.scheduleList))
	mux.HandleFunc("POST /schedule/add", g(s.scheduleAdd))
	mux.HandleFunc("POST /schedule/edit", g(s.scheduleEdit))
	mux.HandleFunc("POST /schedule/enable", g(s.scheduleEnable(true)))
	mux.HandleFunc("POST /schedule/disable", g(s.scheduleEnable(false)))
	mux.HandleFunc("POST /schedule/run", g(s.scheduleRun))
	mux.HandleFunc("POST /schedule/delete", g(s.scheduleDelete))
	mux.HandleFunc("GET /kv", g(s.kvGet))
	mux.HandleFunc("GET /kv/list", g(s.kvList))
	mux.HandleFunc("POST /kv/set", g(s.kvSet))
	mux.HandleFunc("POST /kv/delete", g(s.kvDelete))
	mux.HandleFunc("POST /kv/inc", g(s.kvInc))
	mux.HandleFunc("POST /kv/json", g(s.kvJSON))
	mux.HandleFunc("PUT /bigfile", g(s.bigPut))
	mux.HandleFunc("GET /bigfile", g(s.bigGet))
	mux.HandleFunc("GET /bigfile/list", g(s.bigList))
	mux.HandleFunc("POST /bigfile/delete", g(s.bigDelete))
	mux.HandleFunc("POST /account", g(s.audited("account-map", s.account)))
	mux.HandleFunc("GET /groups", g(s.groups))
	mux.HandleFunc("GET /users", g(s.users))
	mux.HandleFunc("POST /user", g(s.audited("user", s.user)))
	mux.HandleFunc("POST /user/github-refresh", g(s.audited("github-refresh", s.githubRefresh)))
	mux.HandleFunc("POST /profile", g(s.audited("profile", s.profile)))
	mux.HandleFunc("POST /user/state", g(s.audited("user-state", s.userState)))
	mux.HandleFunc("POST /user/key", g(s.audited("user-key", s.userKey)))
	mux.HandleFunc("POST /identity/remove", g(s.audited("remove-identity", s.removeIdentity)))
	mux.HandleFunc("GET /activity", g(s.activity))
	mux.HandleFunc("GET /activity/days", g(s.activityDays))
	mux.HandleFunc("POST /group", g(s.audited("group", s.group)))
	mux.HandleFunc("GET /ls", g(s.ls))
	mux.HandleFunc("GET /inactive", g(s.inactive))
	mux.HandleFunc("GET /lookup", g(s.lookup))
	mux.HandleFunc("GET /manages", g(s.manages))
	mux.HandleFunc("GET /recent", g(s.recent))
	mux.HandleFunc("GET /names", g(s.names))
	mux.HandleFunc("POST /subscribe", g(s.audited("subscribe", s.subscribe)))
	mux.HandleFunc("POST /deliver-to/remove", g(s.audited("remove-recipient", s.removeRecipient)))
	mux.HandleFunc("POST /configure", g(s.audited("configure", s.configure)))
	mux.HandleFunc("GET /config", g(s.config))
	mux.HandleFunc("POST /secret", g(s.audited("set-secret", s.setSecret)))
	mux.HandleFunc("GET /secret", g(s.secret))
	mux.HandleFunc("GET /may-send", g(s.maySend))
	mux.HandleFunc("POST /send", g(s.send))
	mux.HandleFunc("GET /consume", g(s.consume))
	mux.HandleFunc("POST /token", g(s.token))
	mux.HandleFunc("GET /debug", g(s.debugLog))
	mux.HandleFunc("POST /debug", g(s.audited("debug-log", s.debugLog)))
	mux.HandleFunc("POST /session", g(s.session))
	mux.HandleFunc("DELETE /session", g(s.endSession))
	// Enrolment needs no credential, because it is
	// where a credential comes from — requiring one would be a circle. It is
	// safe for the same reason: the signature *is* the credential, and only a
	// realm somebody vouches for can be enrolled into at all.
	// See docs/02-access.md#proving-possession.
	mux.HandleFunc("POST /enrol", func(w http.ResponseWriter, r *http.Request) {
		if s.query(w, r) {
			s.audited("enrol", s.enrol)(w, r, protocol.Name{})
		}
	})
	// The API has no page, and a person who typed its address into a browser
	// wants the dashboard. `{$}` is the exact root and nothing below it: a
	// mistyped route stays the 404 it is, rather than becoming a redirect
	// that hides it.
	//
	// Permanent, because it is: this root will never grow a page of its own.
	// The cost is that a browser may stop asking, so moving the dashboard
	// afterwards is a thing to clear from a cache rather than to announce.
	// See docs/05-discovery.md#where-it-listens.
	if s.dash != "" {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, s.dash, http.StatusMovedPermanently)
		})
	}
	return s.logged(bodyDeadline(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// ServeMux hands HEAD to every GET route, but a consume takes a message
		// that a HEAD answer cannot carry: a probe must not cost one.
		if r.Method == http.MethodHead && r.URL.Path == "/consume" {
			w.Header().Set("Allow", http.MethodGet)
			answer(w, http.StatusMethodNotAllowed, "no_route", http.StatusText(http.StatusMethodNotAllowed))
			return
		}
		_, pattern := mux.Handler(r)
		if pattern == "" {
			// ServeMux retains method detection and Allow; only its error body changes.
			mux.ServeHTTP(&routeFailure{ResponseWriter: w}, r)
			return
		}
		mux.ServeHTTP(w, r)
	})))
}

// bodyWait is how long a caller has to send a request's body. The server's
// header deadline does not reach the body, so without one a caller — on the
// TCP port before any credential — could dribble a body and hold the
// connection forever. For a bigfile upload it is the longest the body may
// stall between two reads instead (bigPutBudget).
var bodyWait = 30 * time.Second

// bigPutRate is the slowest steady upload, in bytes a second, that PUT
// /bigfile promises to finish: a 32 MiB value on a 64 KiB/s link takes 512 s,
// which no fixed 30 s deadline allows (Plans/issues/2026-11/2026-11-01.md E1).
var bigPutRate int64 = 64 << 10

// bigPutBudget is the whole time a bigfile upload of length bytes may take: the
// stall allowance plus the time the slowest promised rate needs for its bytes.
// A length that is not declared counts as the largest value.
func bigPutBudget(length int64) time.Duration {
	if length < 0 || length > core.BigMaxValue {
		length = core.BigMaxValue
	}
	return bodyWait + time.Duration(length)*time.Second/time.Duration(bigPutRate)
}

// bodyDeadline bounds reads without reading before authentication. Each
// handler retains its size limit; completing the body lifts the deadline so
// a long poll or lock wait that follows is not cut short. A bigfile upload
// has an idle deadline that each read moves forward, inside a total budget.
func bodyDeadline(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			rc := http.NewResponseController(w)
			now := time.Now()
			_ = rc.SetReadDeadline(now.Add(bodyWait))
			// Do not read before authentication or impose the largest route's
			// allocation on every request. Handlers retain their own limits.
			body := &deadlineBody{ReadCloser: r.Body, controller: rc, remaining: r.ContentLength}
			if r.Method == http.MethodPut && r.URL.Path == "/bigfile" {
				body.idle, body.end = bodyWait, now.Add(bigPutBudget(r.ContentLength))
			}
			r.Body = body
		}
		next.ServeHTTP(w, r)
	})
}

// Clear the connection deadline as soon as the body ends, before a handler
// starts a long wait. Keep it for unread bodies so the server's drain is bounded.
// With idle set, a read that brings bytes moves the deadline to idle from now,
// never past end.
type deadlineBody struct {
	io.ReadCloser
	controller *http.ResponseController
	remaining  int64
	idle       time.Duration
	end        time.Time
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.remaining -= int64(n)
	switch {
	case err == io.EOF || b.remaining == 0:
		_ = b.controller.SetReadDeadline(time.Time{})
	case b.idle > 0 && n > 0:
		next := time.Now().Add(b.idle)
		if next.After(b.end) {
			next = b.end
		}
		_ = b.controller.SetReadDeadline(next)
	}
	return n, err
}

func (s *Server) badBody(w http.ResponseWriter, err error) {
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		w.Header().Set("Connection", "close")
		s.refuse(w, http.StatusRequestTimeout, "malformed", "the request body did not arrive in time")
		return
	}
	s.refuse(w, http.StatusBadRequest, "malformed", "bad json: "+err.Error())
}

// auth reads the caller out of the token, which is the whole of it: a token
// backs one principal, so there is nothing to cross-check and nothing on the
// wire to be somebody else with. See docs/02-access.md#what-a-call-carries.
func (s *Server) auth(next func(http.ResponseWriter, *http.Request, protocol.Name)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, pair, known := s.tokens.Credential(r.Header.Get(HeaderToken))
		if !known {
			s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
			return
		}
		// A stored principal was a name when it was issued; parsing it back is
		// cheap and keeps every handler taking a Name rather than a string.
		name, err := protocol.ParseName(who)
		if err != nil {
			s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
			return
		}
		// Who the credential was issued for, against who the name is now: a
		// credential left over from a name's previous holder answers for
		// nothing (docs/02-access.md#what-a-call-carries).
		if err := s.bus.CheckCredential(name.String(), pair); err != nil {
			s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
			return
		}
		noteCaller(r, name)
		if err := s.bus.Authenticate(name.String()); err != nil {
			s.reply(w, nil, err)
			return
		}
		next(w, r, name)
	}
}

// socketTokenKey marks a local-socket request whose caller a token made.
type socketTokenKey struct{}

// onSocket is the local path: the account at the other end is known from
// which socket the connection arrived on, so nothing has to be sent and
// there is nothing to set up. The socket is a credential of the same kind as
// a token, not an exemption from having one.
// See docs/02-access.md#local-socket.
func (s *Server) onSocket(who func() (protocol.Name, error)) guard {
	return func(next func(http.ResponseWriter, *http.Request, protocol.Name)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			me, err := who()
			if err != nil {
				s.reply(w, nil, err)
				return
			}
			// The socket speaks for its account's principal. A token of an
			// Agent that principal owns makes the request that Agent's, so a
			// runner serves on this one socket; any other token, or none,
			// leaves it the principal's (docs/02-access.md#local-socket).
			if agent, ok := s.ownAgent(me, r.Header.Get(HeaderToken)); ok {
				me = agent
				r = r.WithContext(context.WithValue(r.Context(), socketTokenKey{}, true))
			}
			noteCaller(r, me)
			if err := s.bus.Authenticate(me.String()); err != nil {
				s.reply(w, nil, err)
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), localSocketKey{}, true))
			next(w, r, me)
		}
	}
}

// ownAgent is the Agent a token names, when the token is sound and that
// Agent is owner's own. It grants nothing new: owner could have asked for the
// token over the same socket.
func (s *Server) ownAgent(owner protocol.Name, token string) (protocol.Name, bool) {
	if token == "" {
		return protocol.Name{}, false
	}
	// Only an Agent can be owned by somebody else: a user's own record is
	// always its user's, so the ownership test below is the whole check.
	who, pair, known := s.tokens.Credential(token)
	if !known {
		return protocol.Name{}, false
	}
	name, err := protocol.ParseName(who)
	if err != nil || s.bus.CheckCredential(name.String(), pair) != nil {
		return protocol.Name{}, false
	}
	if o, ok := s.bus.OwnerOf(name.String()); !ok || o != owner.String() {
		return protocol.Name{}, false
	}
	return name, true
}

// credentialOf is the token or session a request was authenticated with, for
// the places that check it again as they act: none when the local socket
// alone made the caller.
func credentialOf(r *http.Request) string {
	if local, _ := r.Context().Value(localSocketKey{}).(bool); local {
		if byToken, _ := r.Context().Value(socketTokenKey{}).(bool); !byToken {
			return ""
		}
	}
	return r.Header.Get(HeaderToken)
}

// sessionHook runs between a sign-in's authentication and its session's
// start; tests use it to change credentials in between.
var sessionHook func()

// session turns the credential a person already holds into a shorter-lived
// one for a browser. The dashboard forwards what was typed once and keeps
// nothing of its own: the session lives here, in the process that holds state,
// so restarting the web child logs nobody out.
// See docs/05-discovery.md#signing-in.
func (s *Server) session(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	// A local account socket authenticates without a token. Establish its
	// current principal pair before a session starts referring to that token.
	if _, err := s.bus.IssueFor(caller.String(), caller.String(), s.tokens.IssuePair); err != nil {
		s.reply(w, nil, err)
		return
	}
	if sessionHook != nil {
		sessionHook()
	}
	id, err := s.tokens.StartSession(caller.String(), credentialOf(r))
	if errors.Is(err, auth.ErrCredentialGone) {
		s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
		return
	}
	if err != nil {
		oops(w, err)
		return
	}
	ok(w, struct {
		Session string `json:"session"`
		Idle    string `json:"idle"`
	}{id, auth.IdleLife.String()})
}

// endSession drops the credential it arrived with. Nothing checks whose it
// was: holding it is the whole of the claim, and signing out is the holder's.
func (s *Server) endSession(w http.ResponseWriter, r *http.Request, _ protocol.Name) {
	s.tokens.EndSession(r.Header.Get(HeaderToken))
	ok(w, struct {
		Ended bool `json:"ended"`
	}{true})
}

// token hands out a principal's credential, or rotates it. The daemon's
// owner may ask for any name; anyone else only for a name they already own,
// which is how a runner gets the credential for a script agent it started.
// See docs/02-access.md#getting-a-token.
func (s *Server) token(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in tokenRequest
	if !s.read(w, r, &in) {
		return
	}
	want, err := protocol.ParseName(in.Name)
	if err != nil {
		s.refuse(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	// The credential is checked again when the token is read or rotated:
	// the body arrives after the headers were authenticated, and a credential
	// that stopped working meanwhile gets nothing.
	issue := s.tokens.IssuePairFor(caller.String(), credentialOf(r))
	op := "issue-token"
	if in.Rotate {
		issue, op = s.tokens.RotatePairFor(caller.String(), credentialOf(r)), "rotate-token"
	}
	// A credential minted for another name is a secret reached through
	// authority, so it is audited, with the name only and whatever the
	// outcome (docs/constitution.md#-registry-record). Fetching your own is
	// not: a runner does it on every start.
	if want != caller {
		sw := &statusWriter{ResponseWriter: w}
		w = sw
		defer func() {
			s.logs().Audit(ports.AuditEntry{Actor: caller.String(), Operation: op, Target: want.String(), Result: result(sw.status()), ClientIP: clientIP(r)})
		}()
	}
	// Issued to somebody, never to nobody, and never to somebody who has
	// stopped being the one entitled to it. This is the operation that filled
	// the directory with names answering for nothing: a credential was minted
	// for a name the daemon held nothing else for, and the credential alone
	// let it call. Register the name, or create it as a user, first.
	//
	// Who may have it is asked in the registry rather than here, because here
	// it could only be asked before the mint and answered about a moment that
	// had passed: a record changes hands, and a caller that owned the name
	// when it asked would be handed the new owner's credential. The registry
	// decides and is still holding while the store is written.
	// See docs/02-access.md#getting-a-token.
	tok, err := s.bus.IssueFor(caller.String(), want.String(), issue)
	if errors.Is(err, auth.ErrCredentialGone) {
		s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
		return
	}
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	ok(w, map[string]string{"name": want.String(), "token": tok})
}

// tokenRequest is the body token decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type tokenRequest struct {
	Name   string `json:"name"`
	Rotate bool   `json:"rotate,omitempty"`
}

// status also answers "who am I" — the one question a caller on its own
// socket cannot answer for itself, because it never stated a name.
// See docs/02-access.md#local-socket.
func (s *Server) status(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	ok(w, s.statusResult(caller))
}

// nodeStatus is the answer of GET /status, shared with `status --json` on #bus.
type nodeStatus struct {
	core.Status
	You           string `json:"you"`
	Administrator bool   `json:"administrator,omitempty"`
	DaemonOwner   bool   `json:"daemon_owner,omitempty"`
	// Today and how many days, today included, the activity days keep
	// (docs/05-discovery.md#activity-history): what a range is clamped to.
	Today    int `json:"today"`
	KeptDays int `json:"activity_days_kept"`
}

func (s *Server) statusResult(caller protocol.Name) nodeStatus {
	return nodeStatus{Status: s.bus.StatusFor(caller.String()), You: caller.String(), Administrator: s.bus.IsAdministrator(caller.String()), DaemonOwner: caller.String() == s.bus.DaemonOwner(),
		Today: int(s.bus.Today()), KeptDays: core.KeepDays}
}

// subscribe takes the caller itself off a 📣 channel's Deliver-To list.
// Putting a name on is the channel manager's, a settings edit, and taking
// somebody else off is POST /deliver-to/remove; there is no third name here,
// because what this changes is the caller's own inbox.
//
// The field is `channel`, not `topic`: a channel is the record subscribed to,
// while an envelope's `topic` is a label on one message. One word for each.
// See docs/03-records-channel.md and docs/04-messaging.md#push-and-pull.
func (s *Server) subscribe(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in subscribeRequest
	if !s.read(w, r, &in) {
		return
	}
	rec, err := s.bus.Subscribe(caller.String(), in.Channel, !in.Off)
	s.reply(w, rec, err)
}

// subscribeRequest is the body subscribe decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type subscribeRequest struct {
	Channel string `json:"channel"`
	Off     bool   `json:"off,omitempty"`
}

func (s *Server) unregister(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in unregisterRequest
	if !s.read(w, r, &in) {
		return
	}
	// The credential goes with the address, in the same operation. Keeping it
	// was how a removed name stayed reclaimable and protected from takeover;
	// that protection is [R1.3's](../../Plans/R1.3/README.md#removed-names),
	// and paying for it here cost a credential per throwaway address forever.
	//
	// Whether the name is a person, and so keeps its credential, is the
	// registry's to answer while it still holds — asked out here it was
	// answered after the record it depends on had already gone.
	// Registry removal and lock cleanup share the acquisition mutex, so no
	// old waiter can grant and no new registration can inherit the holds.
	name, _ := protocol.ParseName(in.Name)
	err := s.locks.Change(func() error {
		return s.bus.Unregister(in.Name, caller.String())
	}, func(record string) bool { return record == name.String() })
	s.reply(w, nil, err)
}

// unregisterRequest is the body unregister decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type unregisterRequest struct{ Name string }

func (s *Server) register(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in protocol.Record
	if !s.read(w, r, &in) {
		return
	}
	// The Owner is whoever registers, or the User an Agent registering acts
	// for; a transfer is a settings edit (docs/constitution.md#authority-rules).
	// One stated otherwise is refused, not quietly replaced.
	if in.Owner != "" {
		stated, err := protocol.ParseName(in.Owner)
		actsFor, _ := s.bus.ActsFor(caller.String())
		if err != nil || stated != caller && stated.String() != actsFor {
			s.reply(w, nil, fmt.Errorf("%w: a registration's owner is who registers it, %s; a transfer is manage --owner", core.ErrNotOwner, caller))
			return
		}
	}
	in.Owner = caller.String()
	// An agent this call created comes back with its credential, which is
	// how an Agent starts one for its User (docs/02-access.md#getting-a-token).
	// The credential is checked again before an agent that would come with
	// its token is created, and again as the token is minted.
	via := credentialOf(r)
	rec, tok, err := s.bus.RegisterIssuing(in, r.Header.Get("If-None-Match") == "*",
		s.tokens.IssuePairFor(caller.String(), via), func() error { return s.tokens.Recheck(caller.String(), via) })
	if errors.Is(err, auth.ErrCredentialGone) {
		s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
		return
	}
	if err != nil || tok == "" {
		s.reply(w, rec, err)
		return
	}
	ok(w, struct {
		protocol.Record
		Token string `json:"token"`
	}{rec, tok})
}

// configure stores a record's configuration (an agent's, a service's or a group's). The body carries the name and
// the configuration itself, which stays opaque all the way down: it is only
// checked for being JSON. See docs/03-records-agent.md#configuring-a-template.
func (s *Server) configure(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in configureRequest
	if !s.read(w, r, &in) {
		return
	}
	rec, err := s.bus.Configure(in.Name, caller.String(), in.Config)
	s.reply(w, rec, err)
}

// configureRequest is the body configure decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type configureRequest struct {
	Name   string          `json:"name"`
	Config json.RawMessage `json:"config"`
}

// setSecret stores a record's secret. The body carries the name and the
// secret, an env file core checks for basic syntax and stores as written.
// See docs/03-records-service.md#secrets.
func (s *Server) setSecret(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in setSecretRequest
	if !s.read(w, r, &in) {
		return
	}
	// The answer is the redacted record, so setting a secret hands back its
	// digest and never the bytes that were just sent.
	rec, err := s.bus.SetSecret(in.Name, caller.String(), in.Secret)
	s.reply(w, rec, err)
}

// setSecretRequest is the body setSecret decodes: a named type, so the capability
// list's drift check reads its members (capability_fields_test.go).
type setSecretRequest struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

// secret hands one back to the record's Owner and Maintainers, and an Agent its
// own (docs/constitution.md#-private-values). No listing and no
// record answer carries it, so this is the only route to the bytes.
func (s *Server) secret(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	value, err := s.bus.Secret(r.URL.Query().Get("name"), caller.String())
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	// Written as a plain body, not wrapped in JSON: a credential goes into a
	// shell or an environment, and re-quoting it is a chance to mangle it.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(value))
}

// config hands one back. A listing never carries a configuration, so this is
// the only route to it: the record's Owner and Maintainers, and an Agent its own.
func (s *Server) config(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	cfg, err := s.bus.Config(r.URL.Query().Get("name"), caller.String())
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	if len(cfg) == 0 {
		cfg = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	// cfg is the stored bytes; append() would write the newline into their
	// spare capacity, which two concurrent readers then race on.
	w.Write(cfg)
	w.Write([]byte{'\n'})
}

// lookup answers about one name. A caller asking "am I registered?" would
// otherwise pull the whole registry down to find out: List plus its JSON is
// milliseconds and megabytes at ten thousand records, while this is a map
// read. See docs/03-records.md.
func (s *Server) lookup(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	name := r.URL.Query().Get("name")
	rec, known := s.lookupRecord(caller, name)
	if !known {
		s.refuse(w, http.StatusNotFound, "not_found", "no such name: "+name)
		return
	}
	ok(w, rec)
}

// lookupRecord is the answer of GET /lookup, shared with `ls <name> --json` on #bus.
func (s *Server) lookupRecord(caller protocol.Name, name string) (protocol.Record, bool) {
	rec, known := s.bus.Lookup(caller.String(), name)
	if !known {
		return rec, false
	}
	if at, has := s.tokens.LastUsed([]string{rec.Name})[rec.Name]; has {
		rec.LastUsed = &at
	}
	return rec, true
}

// manages says whether one name may manage a record the caller can see, by
// the daemon's own rule. See docs/09-daemon-api.md#registry.
func (s *Server) manages(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	q := r.URL.Query()
	yes, err := s.bus.Manages(caller.String(), q.Get("who"), q.Get("name"))
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	ok(w, map[string]bool{"manages": yes})
}

// enrol is both halves of it: with no signature it hands back the nonce to
// sign, with one it checks the answer. Two calls because the bus has to be
// the one that says what gets signed — a challenge the caller chose proves
// nothing. See docs/01-identity-and-authority.md#registration.
func (s *Server) enrol(w http.ResponseWriter, r *http.Request, _ protocol.Name) {
	var in struct {
		Name      string `json:"name"`
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
	}
	if !s.read(w, r, &in) {
		return
	}
	if in.Signature == "" {
		nonce, err := s.bus.Challenge(in.Name)
		if err != nil {
			s.reply(w, nil, err)
			return
		}
		ok(w, struct {
			Name      string `json:"name"`
			Nonce     string `json:"nonce"`
			Namespace string `json:"namespace"`
		}{in.Name, nonce, protocol.SigNamespace})
		return
	}
	rec, err := s.bus.Enrol(in.Nonce, in.Signature)
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	// The credential comes with it: being enrolled and being able to speak
	// as the name are the same thing, and the proof that was just checked is
	// what a token would otherwise be asked for.
	// See docs/02-access.md#getting-a-token.
	token, err := s.tokens.Issue(rec.Name)
	if err != nil {
		s.reply(w, nil, err)
		return
	}
	ok(w, struct {
		protocol.Record
		Token string `json:"token"`
	}{rec, token})
}

// recent is who has been talking to whom, for the dashboard. Bodies never
// reach it — they are struck out where the ring is written, not here.
// Each caller sees what it was party to; the daemon Owner sees the node
// (core/recent.go).
// See docs/05-discovery.md#dashboard.
func (s *Server) recent(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	ok(w, s.bus.Recent(caller.String()))
}

// names answers what this caller holds a credential for — their own name and
// the records they own — each with a fingerprint rather than the credential
// itself. Only ever your own: asking about somebody else's credentials is a
// question with no good answer. See docs/02-access.md#token-lifetime.
func (s *Server) names(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	held := s.tokens.Holds(s.bus.Owned(caller.String()))
	// Who it belongs to and what it is for. The registry knows, the
	// credential store does not, and a name list that cannot tell a person
	// from a service cannot be read (docs/05-discovery.md#dashboard).
	for i := range held {
		// A person first, and whatever they have registered second: an
		// identity may also hold a record of its own, and calling that a
		// service would put the one row this rule never touches under the
		// same word as the rows it does.
		if s.bus.IsPerson(held[i].Name) {
			held[i].Owner, held[i].Kind = held[i].Name, "person"
		} else if rec, known := s.bus.Lookup(caller.String(), held[i].Name); known {
			held[i].Owner, held[i].Kind = rec.Owner, rec.Kind
		} else {
			// Owned, credentialed, but nothing registered under it: an
			// address that was removed without its credential going too,
			// which is what this release stops happening.
			held[i].Owner, held[i].Kind = caller.String(), "unregistered"
		}
	}
	ok(w, held)
}

// ls answers the listing most recently active first: each record carries
// when its credential last authenticated a call, and those never used follow
// by name (docs/05-discovery.md#what-a-listing-answers).
func (s *Server) ls(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	recs, err := s.listRecords(caller, r.URL.Query())
	if err != nil {
		// Its only error is a tag filter it cannot read: the caller's, so counted like any refusal.
		s.refuse(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	ok(w, recs)
}

// listRecords is shared by HTTP and #bus, with the original caller in both.
func (s *Server) listRecords(caller protocol.Name, query url.Values) ([]protocol.Record, error) {
	recs := s.bus.List(caller.String(), query.Get("kind"))
	if query.Has("tag") {
		labels, none, err := protocol.TagFilter(query.Get("tag"))
		if err != nil {
			return nil, err
		}
		filtered := recs[:0]
		for _, rec := range recs {
			switch {
			case none:
				if len(rec.Tags) == 0 {
					filtered = append(filtered, rec)
				}
			case len(labels) > 0 && protocol.HasEveryTag(rec.Tags, labels):
				filtered = append(filtered, rec)
			}
		}
		recs = filtered
	}
	names := make([]string, len(recs))
	for i := range recs {
		names[i] = recs[i].Name
	}
	used := s.tokens.LastUsed(names)
	for i := range recs {
		if at, has := used[recs[i].Name]; has {
			recs[i].LastUsed = &at
		}
	}
	sort.SliceStable(recs, func(i, j int) bool {
		a, b := recs[i].LastUsed, recs[j].LastUsed
		if (a == nil) != (b == nil) {
			return a != nil
		}
		if a != nil && !a.Equal(*b) {
			return a.After(*b)
		}
		return recs[i].Name < recs[j].Name
	})
	return recs, nil
}

// inactive is the web face's one read-only view of inactive records
// (docs/constitution.md#common-record-fields).
func (s *Server) inactive(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	ok(w, s.bus.Inactive(caller.String()))
}

// maySend shares Send's admission checks, but records no refusal or activity.
// With `who` it answers for that name instead of the caller, true or false,
// only for a target the caller can see (docs/09-daemon-api.md#checking-permission-to-send).
func (s *Server) maySend(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	_, forWho := q["who"]
	if err != nil || len(q["name"]) != 1 || r.ContentLength != 0 || len(r.TransferEncoding) != 0 ||
		forWho && (len(q["who"]) != 1 || q.Get("who") == "") {
		answer(w, http.StatusBadRequest, "malformed", "may-send wants one name query, an optional who, and no body")
		return
	}
	if forWho {
		yes, who, err := s.bus.MaySendAs(caller.String(), q.Get("who"), q.Get("name"))
		if err != nil {
			dryRefusal(w, err)
			return
		}
		// The answer identifies the principal whose permission was checked.
		ok(w, struct {
			MaySend bool   `json:"may_send"`
			Who     string `json:"who"`
		}{yes, who})
		return
	}
	if err = s.bus.MaySend(caller.String(), q.Get("name")); err != nil {
		dryRefusal(w, err)
		return
	}
	ok(w, map[string]bool{"may_send": true})
}

// dryRefusal answers a may-send refusal as /send would, without the counter a
// real refusal moves.
func dryRefusal(w http.ResponseWriter, err error) {
	for _, c := range codes {
		if errors.Is(err, c.err) {
			answer(w, c.code, c.kind, err.Error())
			return
		}
	}
	oops(w, err)
}

func (s *Server) send(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	var in protocol.Envelope
	if !s.read(w, r, &in) {
		return
	}
	in.From = caller.String()
	e, err := s.bus.SendResult(in)
	if err != nil {
		s.bus.RecordRefusal(in.To)
	}
	s.reply(w, e, err)
}

// consume long-polls an inbox. Which one, and whether it is filtered, is
// `inbox` selects the queue. Without it the caller reads its own. `topic` and
// `tag` only filter messages inside that queue; neither ever resolves a record
// name (docs/04-messaging.md#inbox-selection-and-filters).
//
// `share` says this reader is one of a pool, which is the only thing that
// lets a second unfiltered read wait beside it
// (docs/04-messaging.md#one-reader-per-inbox).
func (s *Server) consume(w http.ResponseWriter, r *http.Request, caller protocol.Name) {
	q := r.URL.Query()
	topic, tag := q.Get("topic"), q.Get("tag")
	filtered := topic != "" || tag != ""
	inbox := q.Get("inbox")
	if !q.Has("inbox") {
		inbox = caller.String()
	}

	// A wait that is no duration is refused, as a lock's is, rather than
	// read as the default: `wait=5` stalling 30 s tells the caller nothing.
	wait := 30 * time.Second
	if v := q.Get("wait"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			s.reply(w, nil, core.ErrWait)
			return
		}
		wait = min(d, maxWait)
	}
	// `host` is where the reader says it is: a label for a listing, refused by
	// name when it is not a hostname (docs/04-messaging.md#one-reader-per-inbox).
	host := q.Get("host")
	if q.Has("host") {
		if err := core.CheckHost(host); err != nil {
			s.bus.RecordRefusal(inbox)
			s.reply(w, nil, err)
			return
		}
	}
	// `asks=only` takes only messages that carry an ask and leaves the rest
	// queued for the ordinary reader; any other value is refused by name.
	asksOnly := false
	if q.Has("asks") {
		if err := core.CheckAsks(q.Get("asks")); err != nil {
			s.bus.RecordRefusal(inbox)
			s.reply(w, nil, err)
			return
		}
		asksOnly = true
	}
	// `confirm` is a reader that confirms: its value is the message its
	// session has, and `take=none` beside it confirms that alone
	// (docs/04-messaging.md#confirmed-hand-over). It is for the one
	// unfiltered reader that does not share, and refused on any other read.
	if q.Has("confirm") && (filtered || asksOnly || q.Has("share") || q.Has("original_to")) {
		s.bus.RecordRefusal(inbox)
		s.reply(w, nil, fmt.Errorf("%w: confirm goes with an unfiltered read that does not share, not with topic, tag, original_to, share or asks", core.ErrBadName))
		return
	}
	if q.Has("take") {
		if q.Get("take") != "none" || filtered || asksOnly || q.Has("share") || q.Has("original_to") {
			s.bus.RecordRefusal(inbox)
			s.reply(w, nil, fmt.Errorf("%w: take has no value but none, and does not go with topic, tag, original_to, share or asks", core.ErrBadName))
			return
		}
		if !q.Has("confirm") {
			s.look(w, r, caller, inbox, wait)
			return
		}
		if err := s.bus.Confirm(caller.String(), inbox, q.Get("confirm")); err != nil {
			s.bus.RecordRefusal(inbox)
			s.reply(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	if q.Has("confirm") {
		ctx = core.WithConfirm(ctx, q.Get("confirm"))
	}
	if host != "" {
		ctx = core.WithHost(ctx, host)
	}
	if asksOnly {
		ctx = core.WithAsksOnly(ctx)
	}
	// The bus asks before it hands this poll a message: a caller that has
	// closed its end takes nothing.
	ctx = core.WithAlive(ctx, func() bool { return !peerGone(r) })
	if id := q.Get("call"); id != "" {
		ctx = core.WithCallID(ctx, id)
	}

	delivery, err := s.bus.ConsumeAddressed(ctx, caller.String(), inbox, topic, tag, q.Get("original_to"), filtered, q.Has("share"))
	if err == nil && peerGone(r) {
		// The caller closed its end while the message was on its way: nobody
		// is there to take it, so it goes back for the next reader.
		s.bus.Requeue(delivery)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if errors.Is(err, core.ErrNoReaders) {
		// The original send was accepted. An early end to the caller's
		// wait is neither a refusal of that send nor an empty poll.
		answer(w, http.StatusConflict, "no_readers", err.Error())
		return
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		s.bus.RecordRefusal(inbox)
	}
	// Only the deadline running out means "nothing arrived", and it is the
	// error itself that says so — not whether ctx happens to be expired,
	// which it always is once wait=0s. Every other refusal is a real answer
	// the caller has to hear: turning an unknown name into 204 told a
	// reader to keep polling an inbox that will never exist.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if delivery.Again {
		w.Header().Set(AgainHeader, "1")
	}
	s.reply(w, delivery.Envelope, err)
}

// look answers `take=none` without `confirm`: it waits until a message is
// queued, answers 200 with no body, and leaves it there
// (docs/04-messaging.md#waiting-without-taking).
func (s *Server) look(w http.ResponseWriter, r *http.Request, caller protocol.Name, inbox string, wait time.Duration) {
	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	err := s.bus.Look(core.WithAlive(ctx, func() bool { return !peerGone(r) }), caller.String(), inbox)
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		s.bus.RecordRefusal(inbox)
		s.reply(w, nil, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// AgainHeader marks a message that its confirming reader was handed before.
const AgainHeader = "Agent-Bus-Again"

// codes is the one place a refusal becomes a status. A handler that decides
// this for itself is a handler that will disagree with the next one, and the
// message belongs to whoever knew what went wrong — core, not here.
var codes = []struct {
	err  error
	code int
	// What `status` counts this as. The kinds are the ones the dashboard
	// shows (docs/05-discovery.md#what-it-shows); everything a caller simply
	// got wrong is one kind, because "you sent nonsense" is one answer
	// however many ways there are to send it.
	kind string
}{
	{core.ErrProfile, http.StatusBadRequest, "malformed"},
	{core.ErrInactive, http.StatusForbidden, "suspended"},
	// Counted as a credential refusal, not as a second reason: the caller is
	// being told the same thing a bad token is told, which is that what they
	// presented does not make them anybody.
	{core.ErrNoPrincipal, http.StatusUnauthorized, "credential"},
	{core.ErrBadName, http.StatusBadRequest, "malformed"},
	{core.ErrOverflow, http.StatusBadRequest, "malformed"},
	{core.ErrKind, http.StatusBadRequest, "malformed"},
	{core.ErrConfig, http.StatusBadRequest, "malformed"},
	{core.ErrSecret, http.StatusBadRequest, "malformed"},
	{core.ErrEnv, http.StatusBadRequest, "malformed"},
	{core.ErrNoSecret, http.StatusNotFound, "not_found"},
	{core.ErrReceipt, http.StatusBadRequest, "malformed"},
	{core.ErrTTL, http.StatusBadRequest, "malformed"},
	{core.ErrWait, http.StatusBadRequest, "malformed"},
	{core.ErrAsk, http.StatusBadRequest, "malformed"},
	{core.ErrBound, http.StatusBadRequest, "malformed"},
	{core.ErrNotOwner, http.StatusForbidden, "acl"},
	{core.ErrExists, http.StatusPreconditionFailed, "name-taken"},
	{core.ErrBusy, http.StatusConflict, "busy"},
	// A declared state is the owner's decision, not a fault and not an
	// absence: back off, or stop (Plans/R1.2/records.md#down-and-retired).
	{core.ErrDown, http.StatusConflict, "down"},
	{core.ErrRetired, http.StatusGone, "retired"},
	{core.ErrPrivate, http.StatusForbidden, "acl"},
	{core.ErrNotAllow, http.StatusForbidden, "acl"},
	{held, http.StatusConflict, "busy"},
	{locks.ErrNotHeld, http.StatusNotFound, "not_found"},
	{locks.ErrTooMany, http.StatusRequestEntityTooLarge, "malformed"},
	{selfTake, http.StatusConflict, "busy"},
	{core.ErrPersonal, http.StatusBadRequest, "malformed"},
	{core.ErrDirectoryBusy, http.StatusTooManyRequests, "busy"},
	{core.ErrEnrol, http.StatusForbidden, "enrolment"},
	{core.ErrNoRemoval, http.StatusBadRequest, "malformed"},
	{core.ErrRange, http.StatusBadRequest, "malformed"},
	{core.ErrKVAbsent, http.StatusNotFound, "not_found"},
	{core.ErrKVPresent, http.StatusPreconditionFailed, "name-taken"},
	{core.ErrKVValue, http.StatusBadRequest, "malformed"},
	{core.ErrKVType, http.StatusBadRequest, "malformed"},
	{core.ErrKVLimit, http.StatusRequestEntityTooLarge, "malformed"},
	{core.ErrSchedule, http.StatusBadRequest, "malformed"},
	{core.ErrScheduleLimit, http.StatusRequestEntityTooLarge, "malformed"},
	{core.ErrScheduleNoStore, http.StatusServiceUnavailable, "unavailable"},
	{core.ErrBigAbsent, http.StatusNotFound, "not_found"},
	{core.ErrBigValue, http.StatusBadRequest, "malformed"},
	{core.ErrBigNoStore, http.StatusServiceUnavailable, "unavailable"},
	{ports.ErrBigTooLarge, http.StatusRequestEntityTooLarge, "malformed"},
	{ports.ErrBigFull, http.StatusRequestEntityTooLarge, "malformed"},
	{core.ErrUnknown, http.StatusNotFound, "not_found"},
	// Not 503: a full inbox is the sender outrunning the reader, not the
	// service being unavailable — and 503 is the service's own answer for
	// that (Plans/R1.2/records.md#coming-back-in-a-moment-is-not-one-of-them).
	{core.ErrFull, http.StatusTooManyRequests, "full"},
	// A mount that could not carry a message: the remote bus behind it, not
	// this daemon, is what failed (Plans/R1.0-Release/federation.md#one-way-first).
	{core.ErrUpstream, http.StatusBadGateway, "upstream"},
	{core.ErrTwoReads, http.StatusConflict, "second-reader"},
}

// Reasons is the closed set of refusal reasons, sorted
// (docs/05-discovery.md#refusals). A status answer carries only the reasons
// that have happened, and a face showing refusals has to know which zeros to
// draw: a supported reason absent from a successful status is a measured zero,
// not a gap in observation. Derived from the table above so the two cannot
// drift — a reason added there appears here without being named twice.
// authority is issued directly by local-socket checks, outside that table.
func Reasons() []string {
	seen := map[string]bool{"authority": true}
	out := []string{"authority"}
	for _, c := range codes {
		if !seen[c.kind] {
			seen[c.kind] = true
			out = append(out, c.kind)
		}
	}
	sort.Strings(out)
	return out
}

// Refusal says whether this daemon refuses with kind under status
// (docs/05-discovery.md#refusals): a pair of the table above, or one of the
// refusals a route issues without it. A mount reads a remote's 4xx as the
// remote's own refusal only under such a pair.
func Refusal(status int, kind string) bool {
	for _, c := range codes {
		if c.code == status && c.kind == kind {
			return true
		}
	}
	for _, c := range outside {
		if c.code == status && c.kind == kind {
			return true
		}
	}
	return false
}

// outside are the refusals routes issue without the table above.
var outside = []struct {
	code int
	kind string
}{
	{http.StatusForbidden, "authority"},
	{http.StatusRequestTimeout, "malformed"},
	{http.StatusNotImplemented, "malformed"},
	{http.StatusNotFound, "no_route"},
	{http.StatusMethodNotAllowed, "no_route"},
}

// reply answers with v, or with the status this error maps to. An error no
// row claims is ours, not the caller's, so it is a 500 — and is not counted
// as a refusal, because refusing a caller and failing them are different
// things to be told about.
func (s *Server) reply(w http.ResponseWriter, v any, err error) {
	if err == nil {
		ok(w, v)
		return
	}
	var retry interface{ RetryAfter() time.Duration }
	if errors.As(err, &retry) {
		seconds := int64((retry.RetryAfter() + time.Second - 1) / time.Second)
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	}
	for _, c := range codes {
		if errors.Is(err, c.err) {
			s.refuse(w, c.code, c.kind, err.Error())
			return
		}
	}
	oops(w, err)
}

// read applies the shared request schema policy: an unknown member, a
// duplicate one and an invalid type are refused.
func (s *Server) read(w http.ResponseWriter, r *http.Request, v any) bool {
	const limit = protocol.MaxJSONRequestBytes
	if r.ContentLength > limit {
		s.refuse(w, http.StatusBadRequest, "malformed", fmt.Sprintf("JSON request body is %d bytes; limit is %d bytes", r.ContentLength, limit))
		return false
	}
	if err := decodeRequest(http.MaxBytesReader(w, r.Body, limit), v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.refuse(w, http.StatusBadRequest, "malformed", fmt.Sprintf("JSON request body is at least %d bytes; limit is %d bytes", tooLarge.Limit+1, tooLarge.Limit))
		} else {
			s.badBody(w, err)
		}
		return false
	}
	return s.stillHeld(w, r)
}

// heldKey marks an authenticated request with who it stands for and the
// credential that made it so.
type heldKey struct{}

type heldBy struct{ caller, via string }

// stillHeld checks a request's credential again once its body is in: the body
// can arrive long after the headers were authenticated, and a credential that
// stopped working meanwhile gets nothing done. One lookup under a read lock.
// A request no credential made — the socket's own, an enrolment — passes.
func (s *Server) stillHeld(w http.ResponseWriter, r *http.Request) bool {
	h, ok := r.Context().Value(heldKey{}).(heldBy)
	if !ok || s.tokens.Recheck(h.caller, h.via) == nil {
		return true
	}
	s.refuse(w, http.StatusUnauthorized, "credential", "bad token")
	return false
}

// Kept as a call-site name for narrow operations; their field policy is shared.
func (s *Server) readStrict(w http.ResponseWriter, r *http.Request, v any) bool {
	return s.read(w, r, v)
}

func ok(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// refuse counts an endpoint's refusal once, then writes it. Handlers must use
// this rather than the bare answer writer for caller errors. Router rejections
// and internal failures do not count (docs/05-discovery.md#refusals).
// The reason cannot be inferred from the status: 403 and 409 each cover
// several distinct reasons.
func (s *Server) refuse(w http.ResponseWriter, code int, reason, msg string) {
	s.bus.Refuse(reason)
	answer(w, code, reason, msg)
}

// oops is the other half: ours rather than the caller's, always 500, never
// counted. Refusing a caller and failing them are different things to be told
// about.
func oops(w http.ResponseWriter, err error) {
	answer(w, http.StatusInternalServerError, "", err.Error())
}

func answer(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	body := map[string]string{"error": msg}
	if kind != "" {
		body["kind"] = kind
	}
	json.NewEncoder(w).Encode(body)
}

// routeFailure changes only ServeMux's unmatched-path/method errors, without
// counting them as endpoint refusals or changing its Allow header.
type routeFailure struct {
	http.ResponseWriter
	failed bool
}

func (w *routeFailure) WriteHeader(code int) {
	if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.failed = true
	w.Header().Del("Content-Length")
	answer(w.ResponseWriter, code, "no_route", http.StatusText(code))
}
func (w *routeFailure) Write(p []byte) (int, error) {
	if w.failed {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}
