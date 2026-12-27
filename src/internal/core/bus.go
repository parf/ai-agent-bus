// Package core is the domain: the registry and the inboxes. It touches
// nothing outside itself — no HTTP, no files, no clock beyond time.Now.
// See src/MODULES.md.
package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/parf/ai-agent-bus/internal/activity"
	"github.com/parf/ai-agent-bus/internal/eventlog"
	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
	"github.com/parf/ai-agent-bus/internal/subscription"
)

// Bounds. A queue that grows without limit is a memory leak with a friendly
// name. What happens at the bound is the receiver's choice, and it
// refuses unless it asked for a ring — see docs/04-messaging.md#overflow.
const maxQueue = 1000

var (
	ErrProfile  = errors.New("invalid user profile")
	ErrInactive = errors.New("user access is suspended")
	// Held a credential, and the daemon holds nothing else for the name: no
	// profile and no record of its own. That is not a state to recover from,
	// it is nobody (docs/02-access.md#what-a-call-carries).
	ErrNoPrincipal = errors.New("that credential answers for nobody")
	// ErrStaleCredential is a credential whose User/Agent pair is not who
	// the name is now: refused as if it did not exist.
	ErrStaleCredential = errors.New("that credential no longer answers for that name")
	ErrUnknown         = errors.New("no such name")
	ErrTwoReads        = errors.New("inbox already has a reader, and neither asked to share it")
	ErrBadName         = errors.New("bad name")
	ErrReceipt         = errors.New(`a receipt is "ack" or "done"`)
	ErrFull            = errors.New("the receiver's queue is full")
	ErrOverflow        = protocol.ErrOverflow
	ErrKind            = errors.New("that record does not fit its kind")
	ErrConfig          = errors.New("a configuration is JSON")
	ErrTTL             = protocol.ErrTTL
	ErrWait            = errors.New("a wait is a duration, like 30s")
	ErrAsk             = errors.New(`an ask is "help", "help-config", "help-secret", "help-json", "image", "mcp" or "status", with an empty body, on a message that is no receipt`)
	ErrBound           = errors.New("a bound is a positive number of messages")
	ErrNotOwner        = errors.New("that record belongs to someone else")
	ErrExists          = errors.New("that name is already registered")
	ErrBusy            = errors.New("that conflicts with the current state")
	// A record declared down or retired: its owner's decision, answered in its
	// own words, never as no such name and never as a fault
	// (Plans/R1.2/records.md#down-and-retired).
	ErrDown     = errors.New("that record is down: out of service, back eventually; back off, roughly one retry an hour")
	ErrRetired  = errors.New("that record is retired: gone for good; stop sending to it")
	ErrPrivate  = errors.New("a configuration is private to the record it belongs to")
	ErrSecret   = errors.New("a secret is stored on an agent, a service or a group and on no other kind")
	ErrNoSecret = errors.New("that record holds no secret")
	ErrNotAllow = errors.New("not on that record's allow list")
	ErrPersonal = errors.New("a personal record's allow and maintainers name only its owner and the owner's agents")
	ErrEnrol    = errors.New("enrolment")
	// A group is retired by emptying its membership
	// (docs/01-identity-and-authority.md#groups), so there is no removal to
	// ask for. A request that asks anyway is refused rather than read as a
	// membership change: emptying a group leaves every record that names it
	// alone, and unmapping the name would not have.
	ErrNoRemoval = errors.New("a group is retired by emptying its membership; there is no removal")
	// Every internal ID has been handed out once; none is ever reused.
	ErrExhausted = errors.New("no internal IDs are left to give a new entity")
)

// canon normalises a name so that "  x@y " and "x@y" are the same inbox.
// It lives here, not in a face, so every face gets the same answer.
func canon(s string) (string, error) {
	// A Group's name is "@" and a name by the same rules, trimmed and
	// lower-cased like any other (docs/constitution.md#-group).
	if t := strings.ToLower(strings.TrimSpace(s)); strings.HasPrefix(t, "@") {
		if !groupName(t) {
			return "", fmt.Errorf("%w: invalid group name %q", ErrBadName, s)
		}
		return t, nil
	}
	n, err := protocol.ParseName(s)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrBadName, err)
	}
	// Already canonical is the common case, and costs nothing to answer.
	if n.Is(s) {
		return s, nil
	}
	return n.String(), nil
}

// waiter is one blocked consume. A filtered waiter takes only the message it
// is waiting for; the unfiltered reader takes anything else.
//
// share is how the daemon tells a worker pool from an accidental second
// reader: a pool says so. See docs/04-messaging.md#one-reader-per-inbox.
type waiter struct {
	topic, tag string
	// addressed is a read of one address's messages: the runner's
	// read for one agent it serves (docs/04-messaging.md#inbox-selection-and-filters).
	addressed string
	filtered  bool
	// asks is an asks-only read (asks_only.go): it takes only messages with an ask.
	asks bool
	// looks is a wait that takes nothing (look.go).
	looks bool
	share bool
	ch    chan protocol.Envelope
	// ctx is the poll that waits: once it is cancelled — the reader went
	// away — the waiter takes nothing, and what it was handed goes back.
	ctx context.Context
	// alive, when the poll carries one (WithAlive), says the reader is still
	// there before the context has heard that it is not.
	alive func() bool
}

type aliveKey struct{}

// WithAlive gives a poll a way to ask whether its reader is still connected,
// which a transport knows a moment before the request's context does. A
// message is not handed to a reader that says it is gone.
func WithAlive(ctx context.Context, alive func() bool) context.Context {
	return context.WithValue(ctx, aliveKey{}, alive)
}

// gone is a waiter whose reader cancelled its poll. A wait that merely ran
// out is not gone: its reader is still there to be handed a message.
func (w *waiter) gone() bool {
	return errors.Is(w.ctx.Err(), context.Canceled) || (w.alive != nil && !w.alive())
}

// purgeGone drops the waiters whose readers cancelled, so a message is never
// handed to one.
func (in *inbox) purgeGone() {
	for i := 0; i < len(in.waiters); {
		if in.waiters[i].gone() {
			in.removeWaiter(i)
			continue
		}
		i++
	}
}

type inbox struct {
	// The registered spelling for reply timers. Cleared when removal commits,
	// so a late handover can tell this inbox is gone without resolving a name.
	name string

	// What has been through it, since the daemon started. Observed, like
	// the rest of the live state: counted here and attached on the way out,
	// never taken from a caller. A queue that is drained and one nobody
	// ever wrote to both read as empty, and these tell them apart.
	in, out int
	refused int
	// Its own loss, not the daemon's, for the reason protocol.Record.Dropped
	// gives.
	dropped, expired int

	queue   []protocol.Envelope
	waiters []*waiter
	// kept is the message its confirming reader was handed last (kept.go).
	kept *keptMessage
	// Reader transitions are recorded under the delivery lock.
	zeroReadersSince time.Time
	readerChanged    chan struct{}
	// holds are the replies it keeps for its own filtered reader (reply_hold.go).
	holds []*hold
	// hosts are the machines that read it lately, by when (reader_hosts.go); hostsCut is when the last one was forgotten for the bound.
	hosts    map[string]time.Time
	hostsCut time.Time
	// taken are the reservations a filtered read ended, by the reply it took.
	taken map[string]*hold
	// days is its durable days in progress, today and yesterday
	// (activity_days.go).
	days activity.Ledger
	// act is its last day of traffic, differenced from the counters above at
	// each ten-minute boundary (activity.go).
	act activity.Ring
}

type Bus struct {
	events      *eventlog.Engine
	subEngines  map[uint32]*subscription.Engine // one per source record; guarded by mu
	subFallback subMemory                       // the subscriptions of an unbound embedded bus
	store       ports.Store
	// big holds bigfiles, bound at start (big.go).
	big ports.BigStore
	// bigCause, bigReopen and bigTried are why bigfiles are refused and how
	// to try again (big.go).
	bigCause  error
	bigReopen func() (ports.BigStore, error)
	bigTried  time.Time
	// journal is where conceptual errors and warnings are reported
	// (docs/constitution.md#errors-and-alerts).
	journal ports.Journal
	// upstream holds the usable mounts' connections (holdMounts), and
	// mountRefused the reason each unusable one was last journalled for.
	// held is what it was last told to hold, by prefix; listed each held
	// mount's last listing, local name to reader count; and mountSaid the
	// lines its listing last journalled (MountListed).
	upstream     ports.Upstream
	mountRefused map[string]string
	held         map[string]ports.Mount
	// heldConfig is the Configuration each held mount had when holdMounts
	// last gave it its incarnation.
	heldConfig map[string]string
	// forwards are the messages each mount carried that wait for an answer,
	// by prefix and the reply topic each call's answer comes back under, and
	// forwarding how many more are on their way there (forward.go). They live
	// in memory only: after a restart a late answer answers nothing. mounted
	// counts the incarnations holdMounts gives the mounts it holds
	// (ports.Mount.Inc). spent are the reply topics of calls that are over,
	// each until its call's deadline; remotes the remote's id for each call,
	// waiting or over, to its reply topic, until the same; and expiry each
	// mount's deadlines of all three, one per key, earliest first. Tick
	// forgets what is over each minute, a gone mount's included.
	forwards   map[string]map[string]*forwarded
	forwarding map[string]int
	spent      map[string]map[string]time.Time
	remotes    map[string]map[string]remoteCall
	expiry     map[string]*deadlines
	mounted    uint64
	// leases are the remote locks each mount's user may hold for a local
	// holder, by prefix and lock (mount_locks.go), and leaseExpiry their
	// ends, one per lease, earliest first. They live in memory only, as
	// locks do.
	leases      map[string]map[string]*lease
	leaseExpiry map[string]*deadlines
	listed      map[string]map[string]int
	mountSaid   map[string]map[string]bool
	// staging is the undo log of the management write in progress (commit.go).
	staging *staged
	// creds is the face's credential index, bound at start (credentials.go).
	creds ports.CredentialIndex
	// ignored names the stored records this start ignored (snapshot.go).
	ignored map[string]bool
	// corrupt names the stored credentials this start ignored, so the issue
	// that replaces one is reported rather than silently repairing it
	// (credentials.go).
	corrupt map[string]bool
	// flushed is each queue's counters as last saved, so a queue flush writes
	// only what moved since (snapshot.go).
	flushed map[string]queueMark
	// flushing serialises queue flushes, which write without b.mu. inFlight
	// names the queues one is writing, nil when none is, and overtaken those
	// of them a commit changed meanwhile, so the flush puts them right
	// afterwards rather than leaving its older copy on disk (snapshot.go).
	flushing  sync.Mutex
	inFlight  map[string]bool
	overtaken map[string]bool
	// nextRecordID and nextUserID are the next internal IDs; they only grow,
	// so an ID is never reused (docs/constitution.md#common-record-fields).
	// recordByID and userByID are the derived indexes, rebuilt on load.
	nextRecordID, nextUserID uint32
	recordByID               map[uint32]string
	userByID                 map[uint32]string
	idsExhausted             bool
	accounts                 map[string]string
	// activeAccounts is what the supervisor actually opened for this run.
	// accounts may move ahead after a durable administrative edit; the
	// difference is the precise "restart required" fact returned to callers.
	activeAccounts map[string]string
	// ignoredAccounts are stored mappings this start ignored because their
	// principal is no User or Agent (snapshot.go): not served, still removable.
	ignoredAccounts map[string]string
	// unservedAccounts are the accounts whose sockets this start does not
	// serve, the ignored ones: a later edit mapping one again changes the
	// stored map but not the listener, so it still needs the restart.
	unservedAccounts  map[string]bool
	accountsRestored  bool
	accountRestoreErr error
	users             map[string]protocol.User
	mu                sync.Mutex
	// node is the node-wide refusals' day, the daemon Owner's Refused series
	// (activity.go). clock is the time as the bus reads it; a test moves it.
	node  activity.Ring
	clock func() time.Time
	// repeated is when each message-rate warning was last written and how
	// many of it were held back since (commit.go).
	repeated map[string]*repeat
	// prunedOn is the day old activity days were last dropped, and
	// nodeDays the node's own refusals in progress (activity_days.go).
	prunedOn activity.Date
	nodeDays activity.Ledger
	records  map[string]protocol.Record
	// schedMu serialises schedule adds, so the owner caps count once;
	// schedWake tells the engine a schedule changed.
	schedMu      sync.Mutex
	schedWake    chan struct{}
	schedStarted bool
	schedExpired []expiredFiring
	admin        string
	// ownerRestored means a current snapshot, rather than setup, supplied
	// admin. ownerRestoreErr is retained until startup validates that durable
	// authority before serving anything.
	ownerRestored   bool
	ownerRestoreErr error

	// How many calls were refused, and for what. Counted because a bus that
	// is quiet and one that is refusing everything look identical from
	// outside — see docs/05-discovery.md#what-it-shows.
	refused map[string]int
	// Whether the snapshot this run read back was written by a graceful
	// stop. Logged once at start is not enough: whoever comes to look at a
	// gap in the work arrives long after the log line scrolled away.
	unclean bool
	inboxes map[string]*inbox
	// fanouts counts the 📣 channels the send being routed has passed
	// through (fanout).
	fanouts int
	started time.Time
	// What the bus has seen lately, bodies struck out — the dashboard's
	// only source. See docs/05-discovery.md#dashboard.
	recent []protocol.Envelope
	// Which realms are backed by a directory, what verifies a signature,
	// and the challenges outstanding. See docs/01-identity-and-authority.md#registration.
	dirs             map[string]ports.Directory
	github           ports.ProfileDirectory
	sigs             ports.Signatures
	pending          map[string]challenge
	directoryCache   map[directoryLookupKey]directoryLookupResult
	profileCache     map[string]profileLookupResult
	directoryFetches []directoryFetch
	directoryEpoch   uint64
}

func New() *Bus {
	return &Bus{
		accounts:       map[string]string{},
		activeAccounts: map[string]string{},
		records:        map[string]protocol.Record{},
		ignored:        map[string]bool{},
		users:          map[string]protocol.User{},
		refused:        map[string]int{},
		inboxes:        map[string]*inbox{},
		flushed:        map[string]queueMark{},
		nextRecordID:   1,
		nextUserID:     1,
		recordByID:     map[uint32]string{},
		schedWake:      make(chan struct{}, 1),
		userByID:       map[uint32]string{},
		started:        time.Now(),
		clock:          time.Now,
	}
}

// Register states a record. A name in a realm a directory backs cannot be
// created this way — it has to be enrolled, or the first caller to ask for a
// name would become it. See docs/01-identity-and-authority.md#registration.
// onBus reports whether a record has a queue here. Four of the seven kinds,
// user, agent, queue and pubsub, are names something on this bus sends to; a
// service is reached at its own address by whoever wants it, a group is a list
// and a resource is a card, so nothing is delivered to them, nothing is
// consumed from them, and they never have a queue to hold, bound or expire.
// See docs/03-records.md#record-kinds.
func onBus(r protocol.Record) bool {
	return r.Kind != protocol.KindService && r.Kind != protocol.KindGroup && r.Kind != protocol.KindResource
}

// validateKind is what every stored record must satisfy, whichever path
// stores it. A service describes something this bus does not run, so it has to
// say where that thing is and how to reach it: without both, the record is a
// name with nothing behind it and no way to find out. For the same reason it
// carries no queue settings and no delivery switch — there is no queue for
// them to be about.
// See docs/03-records.md#record-kinds.
func validateKind(r protocol.Record) error {
	if !protocol.ValidKind(r.Kind) {
		return fmt.Errorf("%w: %q is not one of %s", ErrKind, r.Kind, protocol.KindNames())
	}
	if err := validStatus(r.Status); err != nil {
		return err
	}
	// An Agent's name begins with "#" and nothing else's does, so the name
	// alone says the kind (docs/constitution.md#actors-and-ascii-textarea-syntax).
	// Neither is completed, guessed or tolerated.
	if agent := protocol.IsAgentName(r.Name); r.Kind == protocol.KindAgent && !agent {
		return fmt.Errorf("%w: an agent's name begins with #, and %s does not", ErrKind, r.Name)
	} else if r.Kind != protocol.KindAgent && agent {
		return fmt.Errorf("%w: only an agent's name begins with #, and %s is a %s", ErrKind, r.Name, r.Kind)
	}
	// A Group's name begins with "@" and nothing else's does. A Group is a
	// list of actors and nothing more: no queue, no address, no delivery of
	// its own (docs/constitution.md#-group).
	if group := strings.HasPrefix(r.Name, "@"); r.Kind == protocol.KindGroup && !group {
		return fmt.Errorf("%w: a group's name begins with @, and %s does not", ErrKind, r.Name)
	} else if r.Kind != protocol.KindGroup && group {
		return fmt.Errorf("%w: only a group's name begins with @, and %s is a %s", ErrKind, r.Name, r.Kind)
	}
	// A User's own record is its User's, and carries neither allow nor
	// maintainers: who reaches it follows the User delivery rule
	// (docs/constitution.md#common-record-fields).
	if r.Kind == protocol.KindUser {
		if strings.Contains(r.Name, "/") {
			return fmt.Errorf("%w: a user's name is user or user@team, and %s has a template part", ErrKind, r.Name)
		}
		if r.Owner != "" && r.Owner != r.Name {
			return fmt.Errorf("%w: a user record belongs to its own user", ErrKind)
		}
		if len(r.Allow) != 0 || len(r.Maintainers) != 0 {
			return fmt.Errorf("%w: a user record has no allow list and no maintainers", ErrKind)
		}
	}
	if r.Kind == protocol.KindGroup {
		if reservedTerm(r.Name) {
			return fmt.Errorf("%w: %s is a runtime term, never a stored group", ErrBadName, r.Name)
		}
		if r.Addr != "" || r.Proto != "" || r.TTL != "" || r.Bound != 0 || r.Full != "" {
			return fmt.Errorf("%w: a group holds no queue and no address", ErrKind)
		}
		// The protected group has no Maintainers and is never Personal:
		// its membership is the daemon Owner's alone (docs/constitution.md#-group).
		if r.Name == AdministratorsGroup && (len(r.Maintainers) != 0 || r.IsPersonal()) {
			return fmt.Errorf("%w: %s has no maintainers and is never personal", ErrNotOwner, AdministratorsGroup)
		}
		// A prefix reserves the name for its User, and a Personal group
		// must carry its owner's (docs/constitution.md#-group).
		prefix, prefixed := groupOwner(r.Name)
		if prefixed && r.Owner != "" && prefix != r.Owner {
			return fmt.Errorf("%w: %s is reserved for %s", ErrNotOwner, r.Name, prefix)
		}
		if r.IsPersonal() && !prefixed {
			return fmt.Errorf("%w: a personal group is named @<owner>/<name>, and %s is not", ErrKind, r.Name)
		}
	}
	// Deliver-To is what a 📣 does instead of holding a queue: its list is who
	// receives a copy. An 👾 or 📮 forwards through one slot instead.
	// See docs/04-messaging.md#deliver-to.
	// deliver_to: a list on a 📣, one slot on an 👾 or 📮, and nothing on any
	// other kind (docs/constitution.md#common-record-fields).
	// script says what `agent-bus run` serves an agent with, and nothing
	// else is served by one (docs/06-dedicated-runner.md#script-agents).
	// An address and a protocol say where something outside the bus is
	// reached, which only a 📡 is; everything else is sent to by name
	// (docs/constitution.md#common-record-fields).
	if r.Kind != protocol.KindService && (r.Addr != "" || r.Proto != "") {
		return fmt.Errorf("%w: a %s is sent to by name, so it takes no address or protocol; only a service does", ErrKind, r.Kind)
	}
	if err := validRoles(r); err != nil {
		return err
	}
	if r.Script != "" && r.Kind != protocol.KindAgent {
		return fmt.Errorf("%w: a %s runs no script; only an agent is served by one", ErrKind, r.Kind)
	}
	switch r.Kind {
	case protocol.KindPubSub:
		// A 📣 keeps nothing, so it has no queue for a TTL, capacity or
		// overflow policy to be about: each recipient's own inbox applies
		// its own (docs/constitution.md#common-record-fields).
		if r.TTL != "" || r.Bound != 0 || r.Full != "" {
			return fmt.Errorf("%w: a pubsub keeps nothing, so it takes no TTL, capacity or overflow policy", ErrKind)
		}
	case protocol.KindAgent, protocol.KindQueue:
		if len(r.Subs) > 1 {
			return fmt.Errorf("%w: a %s's deliver_to holds one destination, not %d", ErrKind, r.Kind, len(r.Subs))
		}
	default:
		if len(r.Subs) != 0 {
			return fmt.Errorf("%w: a %s delivers to nobody, so it carries no deliver_to", ErrKind, r.Kind)
		}

	}
	if err := validResource(r); err != nil {
		return err
	}
	// config and secret are private values of the kinds the field table gives
	// them, and of no other (docs/constitution.md#-private-values).
	if !holdsPrivate(r.Kind) {
		if r.Secret != "" || r.SecretSHA != "" {
			return fmt.Errorf("%w: a %s holds no secret", ErrKind, r.Kind)
		}
		if len(r.Config) > 0 || r.ConfigSHA != "" {
			return fmt.Errorf("%w: a %s holds no configuration", ErrKind, r.Kind)
		}
	}
	// The target state is checked as the write was: a stored secret that is
	// not an env file, or a configuration that is not compact JSON, is one no
	// write of this version produced, and no legacy exception is loaded.
	if r.Secret != "" {
		if err := validEnv(r.Secret); err != nil {
			return err
		}
	}
	if len(r.Config) > 0 {
		if err := configSize(r.Config); err != nil {
			return err
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, r.Config); err != nil || !bytes.Equal(compact.Bytes(), r.Config) {
			return fmt.Errorf("%w: a stored configuration must be compact JSON", ErrConfig)
		}
	}
	if r.Kind != protocol.KindService {
		return nil
	}
	if r.Addr == "" || r.Proto == "" {
		return fmt.Errorf("%w: a service needs an address and a protocol", ErrKind)
	}
	if r.TTL != "" || r.Bound != 0 || r.Full != "" {
		return fmt.Errorf("%w: a service has no queue here, so it takes no TTL, capacity or overflow policy", ErrKind)
	}
	return nil
}

// The generated roles: what the sender is to the record it addressed.
const (
	RoleOwner      = "owner"
	RoleMaintainer = "maintainer"
)

// validRoles checks an Agent's list of the roles it understands: on an 👾
// alone, each a valid name, each once.
func validRoles(r protocol.Record) error {
	if len(r.Roles) == 0 {
		return nil
	}
	if r.Kind != protocol.KindAgent {
		return fmt.Errorf("%w: a %s is told no roles; only an agent lists the ones it understands", ErrKind, r.Kind)
	}
	seen := map[string]bool{}
	for _, role := range r.Roles {
		if !protocol.ValidRole(role) {
			return fmt.Errorf("%w: a role is lowercase letters, digits and _, not %q", ErrKind, role)
		}
		if role == protocol.RoleSecrets {
			return fmt.Errorf("%w: %s is AgentBus's reserved ACL role, not an application role", ErrKind, role)
		}
		if seen[role] {
			return fmt.Errorf("%w: %s is listed twice", ErrKind, role)
		}
		seen[role] = true
	}
	return nil
}

// rolesOf is what from holds toward rec: its Owner, one of its Maintainers.
// Caller holds b.mu.
func (b *Bus) rolesOf(from string, rec protocol.Record) []string {
	var roles []string
	if from == rec.Owner {
		roles = append(roles, RoleOwner)
	}
	if b.maintains(from, rec) {
		roles = append(roles, RoleMaintainer)
	}
	return b.assignedRoles(from, rec, roles)
}

// unwritten refuses a registration stating a field registration does not
// write: a field is refused, never stored and ignored
// (docs/constitution.md#common-record-fields). Status has its edit, the
// private values their verbs, the times and counters are the daemon's own.
func unwritten(r protocol.Record) error {
	var stated []string
	for field, set := range map[string]bool{
		"status": r.Status != "", "config": len(r.Config) > 0, "config_sha": r.ConfigSHA != "",
		"secret": r.Secret != "", "secret_sha": r.SecretSHA != "",
		"at": !r.At.IsZero(), "created_at": !r.Created.IsZero(), "last_used": r.LastUsed != nil,
		"can_manage": r.CanManage, "can_transfer": r.CanTransfer, "route_allowed": r.RouteAllowed != nil,
		"readers": r.Readers != nil, "queued": r.Queued != 0, "in": r.In != 0, "out": r.Out != 0,
		"dropped": r.Dropped != 0, "expired": r.Expired != 0, "oldest": r.Oldest != "", "at_bound": r.AtBound,
		"hosts": len(r.Hosts) > 0, "hosts_cut": r.HostsCut,
	} {
		if set {
			stated = append(stated, field)
		}
	}
	if len(stated) == 0 {
		return nil
	}
	sort.Strings(stated)
	return fmt.Errorf("%w: a registration does not write %s", ErrKind, strings.Join(stated, ", "))
}

// holdsPrivate says whether a kind carries config and secret: an Agent, a
// Service and a Group do, and nothing else (docs/constitution.md#common-record-fields).
func holdsPrivate(kind string) bool {
	return kind == protocol.KindAgent || kind == protocol.KindService || kind == protocol.KindGroup
}

// mayReadPrivate is who reads a record's private values — its configuration
// and its secret: the record's Owner and Maintainers, and an Agent its own.
// The allow list grants use, never the private values
// (docs/constitution.md#-private-values). Caller holds b.mu.
func (b *Bus) mayReadPrivate(caller string, r protocol.Record) bool {
	return b.mayWritePrivate(caller, r) || r.Kind == protocol.KindAgent && caller == r.Name
}

// mayReadByRole is the fallback reader of private values, asked only after
// mayReadPrivate refused: an ACL entry naming caller, or a stored Group that
// has caller as a member (nested included), with the reserved role secrets.
// It reads and never writes; a mount and the daemon's own record take none
// (docs/02-access.md#acl). Caller holds b.mu.
func (b *Bus) mayReadByRole(caller string, r protocol.Record) bool {
	if r.ParsedAllow == nil || isMount(r.Name) || r.Name == DaemonAgent || !holdsPrivate(r.Kind) {
		return false
	}
	for _, g := range r.ParsedAllow.Grants {
		if !slices.Contains(g.Roles, protocol.RoleSecrets) {
			continue
		}
		if g.Actor == caller || groupName(g.Actor) && !reservedTerm(g.Actor) && b.member(caller, g.Actor) {
			return true
		}
	}
	return false
}

// readsPrivate is the one read of private values, for Secret, Config and the
// digests: today's Owner, Maintainer and own-Agent check, then the
// secrets-role fallback, asked only after that refused. Caller holds b.mu.
func (b *Bus) readsPrivate(caller string, r protocol.Record) bool {
	return b.mayReadPrivate(caller, r) || b.mayReadByRole(caller, r)
}

// answer is a record as caller is told it: public, and carrying the digests
// of its private values only for who may read those values — a digest of a
// short value is the value to anyone who tries candidates
// (issues/done/2026-10/2026-10-17.md#A16). Caller holds b.mu.
func (b *Bus) answer(caller string, r protocol.Record) protocol.Record {
	// The daemon Owner reads the bus setup (Config), so sees its digest too.
	read := b.readsPrivate(caller, r) || r.Name == DaemonAgent && caller == b.admin
	r = r.Public()
	if !read {
		r.ConfigSHA, r.SecretSHA = "", ""
	}
	return r
}

// mayWritePrivate is who sets them: the record's Owner and Maintainers, and
// nobody else — not the Agent itself, not the daemon Owner by office. A mount
// is the one record whose private values are the office's.
// Caller holds b.mu.
func (b *Bus) mayWritePrivate(caller string, r protocol.Record) bool {
	// A mount's are the daemon Owner's, and nobody else's (mountGate).
	if isMount(r.Name) {
		return b.mountGate(caller, r) == nil
	}
	return r.Name != DaemonAgent && (caller == r.Owner || b.maintains(caller, r))
}

func (b *Bus) Register(r protocol.Record) (protocol.Record, error) {
	return b.register(r, false, false, ports.DirectoryProfile{}, nil)
}

// RegisterNew claims a name without replacing even the caller's own record.
func (b *Bus) RegisterNew(r protocol.Record) (protocol.Record, error) {
	return b.register(r, false, true, ports.DirectoryProfile{}, nil)
}

// RegisterIssuing is Register, or RegisterNew when createOnly, that also
// answers the new agent's credential when, and only when, this call created
// the record and the caller is an Agent creating it for its User. Creating is
// the one moment nobody else can hold the name, so an Agent can start an agent
// without ever holding its User's own credential, and a re-registration —
// anyone's, of anything that exists — collects nothing. A User has /token for
// a record they own, so their registering mints no credential nobody asked for
// (docs/02-access.md#getting-a-token).
//
// mint must only touch the credential store, never call back into Bus: it runs
// under the hold the record was created in, after the commit that cleared
// whatever credential the name held, so what it mints is new.
//
// check, when given, runs under the same hold before anything is created, on
// the registrations that would answer a credential: its error refuses the
// call and leaves nothing behind. Like mint, it never calls back into Bus.
func (b *Bus) RegisterIssuing(r protocol.Record, createOnly bool, mint func(string, ports.CredentialPair) (string, error), check func() error) (protocol.Record, string, error) {
	iss := &issue{mint: mint, check: check}
	rec, err := b.register(r, false, createOnly, ports.DirectoryProfile{}, iss)
	return rec, iss.token, err
}

// issue is a registration's request for the credential of the agent it
// creates; register fills token.
type issue struct {
	mint  func(string, ports.CredentialPair) (string, error)
	check func() error
	token string
}

func (b *Bus) register(r protocol.Record, enrolled, createOnly bool, profile ports.DirectoryProfile, iss *issue) (protocol.Record, error) {
	name, err := canon(r.Name)
	if err != nil {
		return protocol.Record{}, err
	}
	if err := localName(name); err != nil {
		return protocol.Record{}, err
	}
	if err := unwritten(r); err != nil {
		return protocol.Record{}, err
	}
	if name == DaemonAgent {
		return protocol.Record{}, fmt.Errorf("%w: #bus is daemon-owned", ErrNotOwner)
	}
	r.Name = name
	r.Tags, err = protocol.NormalizeTags(r.Tags)
	if err != nil {
		return protocol.Record{}, fmt.Errorf("%w: %v", ErrBadName, err)
	}
	if owner, err := canon(r.Owner); err == nil {
		r.Owner = owner
	}
	// A caller that states nothing gets the external case: registering by
	// hand is how a thing that is not on this bus gets described, and every
	// caller that means another kind says so.
	// See docs/03-records.md#record-kinds.
	if r.Kind == "" {
		r.Kind = protocol.KindService
		if protocol.IsAgentName(name) {
			r.Kind = protocol.KindAgent
		}
	}
	// The face puts the caller in Owner. What is stored is the User the
	// caller is or acts for: every record is owned by a User, and an Agent
	// that creates one gains no authority over it by doing so
	// (docs/constitution.md#-registry-record). A registration that names
	// nobody is a User's own name registering itself.
	caller := r.Owner
	if caller == "" {
		caller = name
	}
	// An overflow policy is about a queue, so only a record that has one gets
	// the default. A service stating one is a caller error, which validateKind
	// below is where it is told.
	if r.Full == "" && onBus(r) && r.Kind != protocol.KindPubSub {
		r.Full = protocol.OverflowStrict
	}
	if r.Full != "" {
		if err := protocol.ValidateQueueOverflow(r.Full); err != nil {
			return protocol.Record{}, fmt.Errorf("%w, not %q", err, r.Full)
		}
	}
	// A card's optional JSON is stored compact, as a configuration is.
	if r.Resource != nil {
		d := *r.Resource
		d.Icons, d.Annotations = compactJSON(d.Icons), compactJSON(d.Annotations)
		r.Resource = &d
	}
	// The shape alone here, before the lock: whose it is, and so whether a
	// user record is its own, is known only once the owner is resolved, and
	// a name somebody else holds is refused for that first.
	shape := r
	if shape.Kind == protocol.KindUser {
		shape.Owner = shape.Name
	}
	if err := validateKind(shape); err != nil {
		return protocol.Record{}, err
	}
	if err := mountShape(shape); err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	// Enrolment is the one caller that legitimately registers a name the
	// daemon does not yet know — it has just proved the realm's key for it
	// (docs/02-access.md#proving-possession) — and it says so here rather
	// than through a clause in mayOwn that every other caller could reach.
	if enrolled {
		r.Owner = name
	} else {
		owner, err := b.ownerFor(caller)
		if err != nil {
			return protocol.Record{}, err
		}
		if err := b.mayOwn(owner, name); err != nil {
			return protocol.Record{}, err
		}
		r.Owner = owner
	}
	if err := b.mountGate(caller, r); err != nil {
		return protocol.Record{}, err
	}
	if err := b.secondSpelling(name); err != nil {
		return protocol.Record{}, err
	}
	_, existed := b.records[name]
	if createOnly && existed {
		return protocol.Record{}, ErrExists
	}
	// Refusing a *new* name in a vouched-for realm is what turns "the owner
	// of a record may have its credential" from a hole into a rule: you
	// become the name by proving you hold its key, not by asking first.
	// See docs/01-identity-and-authority.md#registration.
	if _, known := b.records[name]; !known && !enrolled {
		if err := b.vouchedFor(name); err != nil {
			return protocol.Record{}, err
		}
	}
	// Registering refreshes a description. It is not a way to take a record
	// over or to throw its configuration away: an agent registers itself on
	// every start, and that must not destroy what it was configured with.
	// See docs/03-records-agent.md#configuring-a-template.
	//
	// A registration also never carries either half of a configuration:
	// the bytes have one write path and this is not it, and the digest is
	// derived from them (protocol.Record.Public), so accepting one from a
	// caller would let anyone claim any setup — which is what the digest
	// exists to detect.
	// The same applies to the live fields: they are what the daemon
	// observes, attached to an answer on the way out, so a caller stating
	// them would be claiming a reader it does not have.
	if err := protocol.ValidateQueueTTL(r.TTL); err != nil {
		return protocol.Record{}, fmt.Errorf("%w, not %q", err, r.TTL)
	}
	if r.Bound < 0 {
		return protocol.Record{}, fmt.Errorf("%w, not %d", ErrBound, r.Bound)
	}
	// A registration carries neither half of either private field: not the
	// bytes, and not the digest, which is derived from them and would
	// otherwise let anyone claim any setup or any credential. Each has one
	// verb that writes it. See docs/03-records-service.md#secrets.
	// Deliver-To may come with a registration: creating a 📣 and saying who
	// it delivers to is one act, and whoever registers the name owns it.
	// Checked here rather than in validateKind because the list is checked
	// against the registry, which needs the lock.
	// See docs/04-messaging.md#deliver-to.
	if len(r.Subs) > 0 {
		var kept []string
		if old, known := b.record(name); known {
			kept = old.Subs
		}
		list, err := b.normalizeDeliverTo(r.Subs, r, caller, kept)
		if err != nil {
			return protocol.Record{}, err
		}
		r.Subs = list
	}
	if r.Allow != nil {
		allow, err := b.normalizeAllow(r.Allow, r)
		if err != nil {
			return protocol.Record{}, err
		}
		var kept []string
		if old, known := b.record(name); known {
			kept = old.Allow
		}
		if err := secretsWherePrivate(allow, kept, r.Kind); err != nil {
			return protocol.Record{}, err
		}
		r.Allow = allow
	}
	r.Config, r.ConfigSHA = nil, ""
	r.Secret, r.SecretSHA = "", ""
	// A registration states no status: a new record is active, and an
	// existing one keeps its own.
	r.Status = ""
	clearLiveRecord(&r)
	// Publishing a name is open to anyone; changing one that exists belongs
	// to its owner, and to the record itself — an agent registering on
	// every start is not a stranger to its own name, and it is the only
	// other principal that could hold that name's credential.
	// See docs/01-identity-and-authority.md#ownership.
	if old, known := b.record(name); known {
		// An inactive record keeps its name reserved: nothing registers over
		// it, and only a status edit brings it back
		// (docs/constitution.md#common-record-fields).
		if !b.live(old) {
			return protocol.Record{}, fmt.Errorf("%w: %s is reserved by an inactive record", ErrExists, name)
		}
		// A record's kind is what it is for good: a registration cannot turn
		// a user's own record, or anything else, into another kind
		// (docs/constitution.md#authority-rules).
		if old.Kind != r.Kind {
			return protocol.Record{}, fmt.Errorf("%w: %s is a %s, and a registration does not change a kind", ErrExists, name, old.Kind)
		}
		if old.Owner != "" && !b.manages(caller, old) {
			return protocol.Record{}, fmt.Errorf("%w: %s is %s's", ErrNotOwner, name, old.Owner)
		}
		r.Config = old.Config
		// Kept for the same reason a configuration is: an agent refreshing
		// its metadata on every start must not lose its credential.
		r.Secret = old.Secret
		r.Owner = old.Owner
		// Deliver-To follows the ACL's rule rather than the configuration's:
		// a re-registration that states no list keeps the one the record has,
		// and one that states a list replaces it. Only a manager reaches this
		// branch at all, so an explicit replacement is a manager's act.
		if r.Subs == nil {
			r.Subs = old.Subs
		}
		// Maintainers are the Owner's to replace, through a settings edit; a
		// registration stating other ones is refused, not quietly kept.
		if r.Maintainers != nil && !slices.Equal(r.Maintainers, old.Maintainers) {
			return protocol.Record{}, fmt.Errorf("%w: a registration does not change %s's maintainers; manage does", ErrKind, name)
		}
		r.Maintainers, r.Status = append(protocol.MaintainerList(nil), old.Maintainers...), old.Status
		// Personal is the owner's classification. An agent refreshes its own
		// metadata on every start and cannot clear or set that owner choice.
		r.Tags = slices.DeleteFunc(r.Tags, func(tag string) bool { return tag == "personal" })
		// Starts add provenance without replacing owner labels or classification.
		r.Tags, _ = protocol.NormalizeTags(append(append([]string(nil), old.Tags...), r.Tags...))
		// Metadata refreshes must not erase grants. Explicit ACLs still replace
		// the policy; Manage can clear it deliberately.
		if r.Allow == nil {
			r.Allow = old.Allow
		}
		// A refresh that states no roles keeps the list the Agent has.
		if r.Roles == nil {
			r.Roles = old.Roles
		}
	} else if len(r.Maintainers) > 0 {
		// Initial grants are part of creating the record, but only its User
		// Owner (or the daemon Owner) may assign them. An Agent creating a
		// record for its Owner gains no assignment authority.
		if caller != r.Owner && caller != b.admin {
			return protocol.Record{}, ErrNotOwner
		}
		maintainers, err := b.normalizeMaintainers(r.Maintainers, r)
		if err != nil {
			return protocol.Record{}, err
		}
		r.Maintainers = maintainers
	}
	if err := validateKind(r); err != nil {
		return protocol.Record{}, err
	}
	if err := b.validatePersonal(r); err != nil {
		return protocol.Record{}, err
	}
	r.At = time.Now()

	issues := iss != nil && !existed && r.Kind == protocol.KindAgent && caller != r.Owner
	if issues && iss.check != nil {
		if err := iss.check(); err != nil {
			return protocol.Record{}, err
		}
	}
	if enrolled {
		user := b.users[name]
		user.Name = name
		parsed, _ := protocol.ParseName(name)
		if parsed.Realm == "github" {
			for other, existing := range b.users {
				if other != name && existing.GithubUser == parsed.Local {
					return protocol.Record{}, fmt.Errorf("%w: GitHub login already belongs to another profile", ErrProfile)
				}
			}
			user.GithubUser = parsed.Local
		}
		// The directory is a trusted source, but it does not outrank an
		// Administrator's explicit profile edit. Re-enrolment fills a blank and
		// never overwrites a non-empty person name.
		if err := b.applyGithubProfile(&user, profile, name); err != nil {
			return protocol.Record{}, err
		}
		if user.Status == "" {
			user.Status = protocol.StatusActive
		}
		b.setUser(name, user)
	}
	b.setRecord(name, r)
	if onBus(r) {
		b.ensure(name)
	}
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	// Public here, not in the face: the configuration is core's to guard,
	// and an answer that forgot to redact has already got out twice.
	if stored, ok := b.records[name]; ok {
		r = stored
	}
	if issues {
		pair, err := b.pairFor(name)
		if err == nil {
			iss.token, err = iss.mint(name, pair)
		}
		// The record stands; its User can still be issued the credential.
		if err != nil {
			return b.answer(caller, r), fmt.Errorf("%s was registered, but its credential was not issued: %w", name, err)
		}
	}
	return b.answer(caller, r), nil
}

// Configure attaches a configuration to a record, creating it if it does not
// exist yet: configuring an agent template is what produces a configured
// name. What it creates is an agent, the kind that has a queue from the moment
// it exists — a service could not be created here, having no address to be
// registered with. See docs/03-records.md#record-kinds.
//
// Configuration is opaque JSON with a compact-byte limit so it fits in the
// script environment. Credentials belong in Secret. Only the Owner and
// Maintainers may overwrite it. See
// docs/03-records-agent.md#configuring-a-template.
func (b *Bus) Configure(name, caller string, cfg json.RawMessage) (protocol.Record, error) {
	n, err := canon(name)
	if err != nil {
		return protocol.Record{}, err
	}
	if err := mountedOnly(n); err != nil {
		return protocol.Record{}, err
	}
	who, err := canon(caller)
	if err != nil {
		return protocol.Record{}, err
	}
	if !json.Valid(cfg) {
		return protocol.Record{}, fmt.Errorf("%w, and this is not", ErrConfig)
	}
	if string(bytes.TrimSpace(cfg)) == "null" {
		// null is JSON, but it reads back identically to never-configured,
		// which would make "is it configured?" unanswerable.
		return protocol.Record{}, fmt.Errorf("%w, and null is the absence of one", ErrConfig)
	}
	// Store one spelling. The digest a query gets is over what is stored
	// (protocol.Record.Public), so reformatting a configuration file must not
	// look like changing it.
	var canonical bytes.Buffer
	if err := json.Compact(&canonical, cfg); err != nil {
		return protocol.Record{}, fmt.Errorf("%w: %s", ErrConfig, err)
	}
	cfg = canonical.Bytes()
	if err := configSize(cfg); err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	if n == DaemonAgent {
		return b.configureBus(who, cfg)
	}
	n = b.resolve(n)
	r, known := b.record(n)
	// An inactive record is no such name to configure, and its name stays
	// reserved, so this is no way to create over it either.
	if known && !b.live(r) {
		return protocol.Record{}, fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if !known && isMount(n) {
		// Creating a mount is registering it, which is the daemon Owner's:
		// configuring a missing one creates nothing, for anybody.
		return protocol.Record{}, fmt.Errorf("%w: %s; a mount is registered by the daemon Owner, never created by configuring it", ErrUnknown, n)
	}
	if !known {
		// Creating here obeys what creating anywhere else obeys. This is a
		// creation path as much as registration is, and a rule only one of
		// them applied was not a rule: a name /register refused for being in
		// a vouched realm could be taken by configuring it instead, and then
		// issued a credential, with no key ever proved.
		// See docs/01-identity-and-authority.md#registration.
		if err := b.vouchedFor(n); err != nil {
			return protocol.Record{}, err
		}
		if err := localName(n); err != nil {
			return protocol.Record{}, err
		}
		// Configuring is not a second way to describe a record, only a way
		// to give one config, so this takes a bare registration's defaults.
		owner, err := b.ownerFor(who)
		if err != nil {
			return protocol.Record{}, err
		}
		r = protocol.Record{Name: n, Kind: protocol.KindAgent, Owner: owner, Full: protocol.OverflowStrict}
		if err := validateKind(r); err != nil {
			return protocol.Record{}, err
		}
	} else if !b.mayWritePrivate(who, r) {
		// Writing is the Owner's and the Maintainers' (see mayWritePrivate),
		// and a mount's the daemon Owner's, which is what its refusal says.
		if err := b.mountGate(who, r); err != nil {
			return protocol.Record{}, err
		}
		return protocol.Record{}, fmt.Errorf("%w: %s is %s's", ErrNotOwner, n, r.Owner)
	}
	if isMount(n) {
		if err := mountConfig(n, cfg); err != nil {
			return protocol.Record{}, err
		}
	}
	r.Config = cfg
	r.At = time.Now()
	if err := validateKind(r); err != nil {
		return protocol.Record{}, err
	}
	b.setRecord(n, r)
	if onBus(r) {
		b.ensure(n)
	}
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	return r.Public(), nil
}

// Config reads one back, to the record's Owner and Maintainers and to an Agent
// its own (docs/constitution.md#-private-values). It is in no listing either,
// so there is no other way to one.
func (b *Bus) Config(name, caller string) (json.RawMessage, error) {
	n, err := canon(name)
	if err != nil {
		return nil, err
	}
	who, err := canon(caller)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, known := b.served(n)
	// The order Secret uses: unseen is no such name, then the kind, then who
	// reads it. A reader may not see the record: a Group's (secrets) entry
	// grants no sight. The bus setup is the daemon Owner's to read, as to
	// write (configureBus).
	reads := known && (b.readsPrivate(who, r) || n == DaemonAgent && who == b.admin)
	if !known || !reads && !b.canSee(who, r) {
		return nil, fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if !holdsPrivate(r.Kind) {
		return nil, fmt.Errorf("%w: a %s holds no configuration", ErrConfig, r.Kind)
	}
	if !reads {
		if isMount(n) {
			return nil, mountReadRefusal(n, "configuration")
		}
		return nil, fmt.Errorf("%w: only %s may read it", ErrPrivate, n)
	}
	return r.Config, nil
}

// SetSecret stores a record's secret: an env file, checked for basic syntax
// (validEnv) and stored as written. An empty one is refused, because it reads
// back exactly like never having set one.
//
// A secret lives on an agent, a service or a group (holdsPrivate). A user,
// queue or pubsub record is only reached by sending to its name, so there is
// nothing for a credential there to unlock.
// See docs/03-records-service.md#secrets.
func (b *Bus) SetSecret(name, caller, secret string) (protocol.Record, error) {
	n, err := canon(name)
	if err != nil {
		return protocol.Record{}, err
	}
	if err := mountedOnly(n); err != nil {
		return protocol.Record{}, err
	}
	who, err := canon(caller)
	if err != nil {
		return protocol.Record{}, err
	}
	if secret == "" {
		return protocol.Record{}, fmt.Errorf("%w, and an empty one is the absence of one", ErrNoSecret)
	}
	if err := validEnv(secret); err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, known := b.served(n)
	if !known {
		return protocol.Record{}, fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if !holdsPrivate(r.Kind) {
		return protocol.Record{}, fmt.Errorf("%w: %s is %s", ErrSecret, n, r.Kind)
	}
	// Writing is the Owner's and the Maintainers', exactly as a configuration
	// is: a credential is not something any caller may overwrite.
	if !b.mayWritePrivate(who, r) {
		if err := b.mountGate(who, r); err != nil {
			return protocol.Record{}, err
		}
		return protocol.Record{}, fmt.Errorf("%w: %s is %s's", ErrNotOwner, n, r.Owner)
	}
	if isMount(n) {
		if err := mountSecret(n, secret); err != nil {
			return protocol.Record{}, err
		}
	}
	r.Secret = secret
	r.At = time.Now()
	b.setRecord(n, r)
	// Acknowledged only once it is durable: a credential the caller was told
	// was stored, and which a restart then loses, is worse than a refusal.
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	return r.Public(), nil
}

// Secret reads one back, to the record's Owner and Maintainers and to an
// Agent its own (docs/constitution.md#-private-values).
func (b *Bus) Secret(name, caller string) (string, error) {
	n, err := canon(name)
	if err != nil {
		return "", err
	}
	who, err := canon(caller)
	if err != nil {
		return "", err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, known := b.served(n)
	// Asked before the kind and before the secret exists, so a caller who may
	// not see the name learns only that — the same order Send uses. One who
	// sees it and may not read it is told it is private: the Owner, the
	// Maintainers and an Agent itself read it (docs/constitution.md#-private-values).
	reads := known && b.readsPrivate(who, r)
	if !known || !reads && !b.canSee(who, r) {
		return "", fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if !holdsPrivate(r.Kind) {
		return "", fmt.Errorf("%w: %s is %s", ErrSecret, n, r.Kind)
	}
	if !reads {
		if isMount(n) {
			return "", mountReadRefusal(n, "secret")
		}
		return "", fmt.Errorf("%w: only its Owner and Maintainers may read %s's secret", ErrPrivate, n)
	}
	if r.Secret == "" {
		return "", fmt.Errorf("%w: %s", ErrNoSecret, n)
	}
	return r.Secret, nil
}

// Lookup answers what a name is, so a face can tell a channel from a filter
// without guessing. See docs/03-records.md.
func (b *Bus) Lookup(caller, name string) (protocol.Record, bool) {
	n, err := canon(name)
	if err != nil {
		return protocol.Record{}, false
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, ok := b.entity(n)
	if !ok {
		// A record declared down or retired is listed with its state
		// (Plans/R1.2/records.md#down-and-retired).
		r, ok = b.declared(n)
	}
	// A name you may not see does not exist as far as you are concerned:
	// hiding it and refusing it are different answers, and discovery is the
	// half that hides. See docs/02-access.md#acl.
	if !ok || !b.canSee(caller, r) {
		return protocol.Record{}, false
	}
	return b.visible(caller, r), true
}

// Manages answers whether who may manage name, by the rule Manage applies,
// to a caller who may see name: an agent deciding for a sender it was
// handed asks the one authority rather than keeping a copy of its rules
// (Plans/R1.2/done/slack/README.md#subscriptions-authority-errors). A name the
// caller may not see is no such name; a who that is nobody manages nothing.
func (b *Bus) Manages(caller, who, name string) (bool, error) {
	n, err := canon(name)
	if err != nil {
		return false, err
	}
	w, err := canon(who)
	if err != nil {
		return false, err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, ok := b.served(n)
	if !ok || !b.canSee(caller, r) {
		return false, fmt.Errorf("no such name: %s (%w)", n, ErrUnknown)
	}
	return b.acting(w) == nil && b.manages(w, r), nil
}

// MaySendAs answers whether who may send to name, by the rule Send applies,
// to a caller who may see name: an agent that sends for someone else asks the
// one authority rather than keeping a copy of its rules. A name the caller may
// not see is no such name, whether it is hidden, absent or inactive; a who that
// is nobody, or inactive, may send to nothing. It records no refusal and no
// activity: the answer is not a send. It answers with who in the canonical
// form, which the caller checks to know the daemon read the who it sent.
func (b *Bus) MaySendAs(caller, who, name string) (bool, string, error) {
	n, err := canon(name)
	if err != nil {
		return false, "", err
	}
	w, err := canon(who)
	if err != nil {
		return false, "", err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, ok := b.entity(n)
	if !ok {
		// Declared down or retired is listed, so it is never no such name;
		// a send to it is refused, which is a may_send false
		// (Plans/R1.2/records.md#down-and-retired).
		r, ok = b.declared(n)
	}
	if !ok || !b.canSee(caller, r) {
		return false, "", fmt.Errorf("no such name: %s (%w)", n, ErrUnknown)
	}
	if b.acting(w) != nil {
		return false, w, nil
	}
	_, err = b.sendTarget(w, n)
	return err == nil, w, nil
}

// OwnerOf reports who owns a name, and nothing more. It is a query, not the
// first half of a decision: the answer is stale the moment the lock is
// released, so anything that acts on ownership asks under the hold it acts in
// (IssueFor is what that looks like). Deciding out here is what let a transfer
// land between the answer and the act.
func (b *Bus) OwnerOf(name string) (string, bool) {
	n, err := canon(name)
	if err != nil {
		return "", false
	}
	b.mu.Lock()
	defer b.unlock()
	r, ok := b.record(b.resolve(n))
	return r.Owner, ok
}

// withLiveness answers the question a listing is really asked: not "does
// this name exist" but "is anything serving it". The daemon knows exactly —
// an inbox with a read outstanding has something on the other end.
//
// Held state, not stored state: it is attached on the way out and never
// written back, so nothing in the registry depends on who happened to be
// connected. Caller holds the lock.
func (b *Bus) withLiveness(name string, r protocol.Record) protocol.Record {
	clearLiveRecord(&r)
	// A service has no queue, so it has no reader count either: a measured
	// zero here would be an observation of something that does not exist.
	if !onBus(r) {
		return r
	}
	// A mounted record's queue is the remote's: its readers are what the
	// last listing said, while the mount is up (mountedReaders).
	if prefix := mountPrefix(name); prefix != "" {
		readers := b.mountedReaders(prefix, name)
		r.Readers = &readers
		return r
	}
	in, ok := b.inboxes[name]
	readers := 0
	r.Readers = &readers
	if !ok {
		return r
	}
	readers = len(in.waiters)
	r.Hosts, r.HostsCut = in.listHosts(time.Now())
	r.Queued, r.In, r.Out = len(in.queue), in.in, in.out
	// Answered here rather than left to be worked out from `queued`, because
	// a record that declares no bound takes the daemon's and a reader cannot
	// know what that is (docs/05-discovery.md#what-a-listing-answers).
	r.AtBound = len(in.queue) >= boundOf(r)
	r.Dropped, r.Expired = in.dropped, in.expired
	if len(in.queue) > 0 {
		// The head is the oldest: a queue is appended to and read from the
		// front (docs/04-messaging.md#inbox-queues).
		r.Oldest = time.Since(in.queue[0].At).Round(time.Second).String()
	}
	return r
}

// clearLiveRecord keeps caller-specific and process-local observations out of
// registration and persistence. They are reconstructed from the caller and
// inbox only when an answer leaves the core.
func clearLiveRecord(r *protocol.Record) {
	r.ParsedAllow = nil
	r.CanManage, r.CanTransfer, r.RouteAllowed = false, false, nil
	r.Readers, r.Queued, r.In, r.Out = nil, 0, 0, 0
	r.Hosts, r.HostsCut = nil, false
	r.Dropped, r.Expired, r.Oldest, r.AtBound = 0, 0, "", false
	r.LastUsed = nil
}

// boundOf is how many messages a record's inbox may hold: what it declared,
// or the daemon's if it declared nothing.
func boundOf(r protocol.Record) int {
	if r.Bound == 0 {
		return maxQueue
	}
	return r.Bound
}

func (b *Bus) List(caller, kind string) []protocol.Record {
	b.mu.Lock()
	defer b.unlock()
	out := make([]protocol.Record, 0, len(b.records))
	for _, r := range b.records {
		if kind != "" && r.Kind != kind {
			continue
		}
		// Two things are held back: what the caller may not see at all,
		// and the configuration, which is nobody's but the record's — a
		// digest of it is what a query gets instead.
		// A record of a suspended User is in no listing; the web face's
		// read-only view below is the one place it shows. One declared
		// down or retired is listed with its state
		// (Plans/R1.2/records.md#down-and-retired).
		if !b.live(r) && (ownActive(r) || !b.userActive(r.Owner)) || !b.canSee(caller, r) {
			continue
		}
		out = append(out, b.visible(caller, r))
	}
	return out
}

// Inactive is the read-only view of records that are not live, for the web
// face: each shown to the actors its ACL admits, and always to the daemon
// Owner. A record declared down or retired reads as its state; one whose User
// is suspended reads `inactive`, and nothing else names it
// (docs/constitution.md#common-record-fields).
func (b *Bus) Inactive(caller string) []protocol.Record {
	b.mu.Lock()
	defer b.unlock()
	out := []protocol.Record{}
	for _, r := range b.records {
		if b.live(r) || caller != b.admin && !b.may(caller, r) {
			continue
		}
		v := b.visible(caller, r)
		// Not live but declared nothing: inactive through its User.
		if ownActive(r) {
			v.Status = protocol.StatusInactive
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// take removes one message and releases it. Shortening a slice leaves the
// vacated slot pointing at the envelope, so a drained inbox goes on holding
// every body it ever handed out; clearing the tail is what actually frees
// them. One place to get this right, because it is one line to forget.
//
// The backing array is kept — reusing a zeroed allocation is the point — but
// nothing dead stays reachable through it.
//
// Taking from the head by stepping past it instead of shifting was measured
// and rejected: it wins past a backlog of ~300 and on a full ring (2443 ns
// to 733), loses below that, and allocates 330-520 B on every message where
// this allocates none. New garbage per message is the worse trade inside a
// component that is 2.6% of the daemon's CPU.
func take(q []protocol.Envelope, i int) []protocol.Envelope {
	copy(q[i:], q[i+1:])
	q[len(q)-1] = protocol.Envelope{}
	return q[:len(q)-1]
}

// drop removes one waiter, and releases it for the same reason take does: a
// dead waiter holds a channel, and a slot that still points at it keeps that
// channel alive for as long as the inbox exists.
func drop(ws []*waiter, i int) []*waiter {
	copy(ws[i:], ws[i+1:])
	ws[len(ws)-1] = nil
	return ws[:len(ws)-1]
}

// ensure creates the inbox for a name. Every registered principal has one;
// the address outlives the process, so a message can arrive while it is down.
func (b *Bus) ensure(name string) *inbox {
	in, ok := b.inboxes[name]
	if !ok {
		in = &inbox{name: name, act: activity.Start(b.clock(), activity.Counts{})}
		b.inboxes[name] = in
	}
	return in
}

// sendTarget checks target admission with b.mu held. Both the dry run and Send
// use this path; it neither creates an inbox nor changes message counters.
func (b *Bus) sendTarget(from, to string) (protocol.Record, error) {
	// A receiver whose User is suspended is no such receiver, whoever asks:
	// the daemon owner is refused as readily as a stranger
	// (docs/constitution.md#common-record-fields). One declared down or
	// retired says so, but only to a caller its ACL admits.
	to = b.resolve(to)
	rec, known := b.entity(to)
	if !known {
		if held, ok := b.declared(to); ok {
			if err := b.mayTarget(from, held); err != nil {
				return protocol.Record{}, err
			}
			return protocol.Record{}, stateErr(held)
		}
		return protocol.Record{}, fmt.Errorf("no such receiver: %s (%w)", to, ErrUnknown)
	}
	// Sending checks the destination ACL directly, not listing visibility:
	// an ACL refusal remains a refusal even for a hidden name.
	// See docs/02-access.md#acl.
	//
	// A User's own inbox has no list of its own: an Agent may send to a User
	// exactly when that Agent's ACL admits the User — whoever may reach an
	// Agent may be answered by it — and no User sends to another
	// (docs/constitution.md#-channels).
	if rec.Kind == protocol.KindUser {
		if err := b.mayDeliverToUser(from, rec); err != nil {
			return protocol.Record{}, err
		}
	} else if err := b.mayTarget(from, rec); err != nil {
		return protocol.Record{}, err
	}
	// Asked after the ACL, so a caller who may not see the name is told that
	// and not which kind it is. See docs/03-records.md#record-kinds.
	if !onBus(rec) {
		return protocol.Record{}, fmt.Errorf("%w: %s is external — call it at %s, it is not sent to over this bus", ErrKind, to, rec.Addr)
	}
	return rec, nil
}

// answerTarget is sendTarget for #bus answering the asker itself: the asker's
// Allow is not asked, everything else is. Caller holds b.mu.
func (b *Bus) answerTarget(to string) (protocol.Record, error) {
	to = b.resolve(to)
	rec, known := b.entity(to)
	if !known {
		if held, ok := b.declared(to); ok {
			return protocol.Record{}, stateErr(held)
		}
		return protocol.Record{}, fmt.Errorf("no such receiver: %s (%w)", to, ErrUnknown)
	}
	if rec.Kind == protocol.KindUser {
		if err := b.mayDeliverToUser(DaemonAgent, rec); err != nil {
			return protocol.Record{}, err
		}
	}
	if !onBus(rec) {
		return protocol.Record{}, fmt.Errorf("%w: %s is external — call it at %s, it is not sent to over this bus", ErrKind, to, rec.Addr)
	}
	return rec, nil
}

// behalfTarget is sendTarget for #bus sending on a principal's behalf: #bus
// itself is always admitted, and the principal must be active and may send
// to the target. Caller holds b.mu.
func (b *Bus) behalfTarget(principal, to string) (protocol.Record, error) {
	if err := b.acting(principal); err != nil {
		return protocol.Record{}, fmt.Errorf("%s is not active: %w", principal, ErrNotAllow)
	}
	if _, err := b.sendTarget(principal, to); err != nil {
		return protocol.Record{}, err
	}
	return b.answerTarget(to)
}

// MaySend checks the authenticated caller's target permission without sending.
// It is not a reservation of queue capacity or validation of a message body.
func (b *Bus) MaySend(from, to string) error {
	to, err := canon(to)
	if err != nil {
		return err
	}
	from, err = canon(from)
	if err != nil {
		return err
	}
	b.mu.Lock()
	defer b.unlock()
	_, err = b.sendTarget(from, to)
	return err
}

// Send delivers one message to one inbox. A waiting consume takes it
// directly; otherwise it queues.
func (b *Bus) Send(e protocol.Envelope) (protocol.Envelope, error) {
	return b.send(e, sendOpts{})
}

// SendResult observes the same inbox to which the send delivers, under the
// delivery lock. The observation is never part of the delivered envelope.
func (b *Bus) SendResult(e protocol.Envelope) (protocol.SendResult, error) {
	var observed deliveryObservation
	sent, err := b.send(e, sendOpts{observation: &observed})
	return protocol.SendResult{Envelope: sent, Readers: observed.readers}, err
}

type deliveryObservation struct {
	inbox   string
	readers *int
}

// SendFor delivers a message #bus sends on a principal's behalf: a
// subscription copy, a scheduled message, an answer redirected by reply-to.
// Every target admits #bus, so its Allow is not asked for #bus; the principal
// must be active and may send to the target itself, checked in the same lock
// hold as the delivery, so #bus never carries anything to a target the
// principal could not reach (docs/02-access.md#answers).
func (b *Bus) SendFor(principal string, e protocol.Envelope) (protocol.Envelope, error) {
	who, err := canon(principal)
	if err != nil || who == DaemonAgent {
		return protocol.Envelope{}, fmt.Errorf("%w: #bus sends only on behalf of a named principal", ErrNotAllow)
	}
	if from, err := canon(e.From); err != nil || from != DaemonAgent {
		return protocol.Envelope{}, fmt.Errorf("%w: only #bus sends on a principal's behalf", ErrNotAllow)
	}
	return b.send(e, sendOpts{onBehalf: who})
}

// AnswerAsker sends #bus's answer to an ask that #bus consumed from its own
// inbox. #bus may answer any asker (Q323): the answer goes to the agent that
// asked without the asker's Allow naming #bus, but only to that agent, on its
// own route. An answer to any other reply address is an ordinary send, which
// that address's Allow must admit, so #bus never carries an asker's message
// to a third party. ask.From is the sender Send established from the
// caller's credential (api/server.go sets it), never a field the asker
// chose. See docs/02-access.md#answers.
func (b *Bus) AnswerAsker(ask protocol.Envelope, body string) (protocol.Envelope, error) {
	to, err := canon(ask.To)
	if err != nil || to != DaemonAgent || ask.ID == "" || ask.From == "" {
		return protocol.Envelope{}, fmt.Errorf("%w: only an ask #bus took from its own inbox has an answer from #bus", ErrNotAllow)
	}
	asker, err := canon(ask.From)
	if err != nil {
		return protocol.Envelope{}, err
	}
	back := protocol.ReplyTo{Name: asker, Topic: ask.Topic, Tag: ask.Tag}
	if ask.ReplyTo != nil {
		back = *ask.ReplyTo
	}
	answering := ""
	if name, err := canon(back.Name); err == nil && name == asker {
		answering = asker
	}
	answer := protocol.Envelope{From: DaemonAgent, To: back.Name, Topic: back.Topic, Tag: back.Tag, Re: ask.ID, Body: body}
	if answering != "" {
		return b.send(answer, sendOpts{answering: answering})
	}
	// Redirected elsewhere: the asker's own reach decides (RD186).
	return b.send(answer, sendOpts{onBehalf: asker})
}

// send is Send; answering names the asker that #bus answers through
// AnswerAsker, and is empty for every other send.
// sendOpts are the daemon's own choices for one send: answering is the asker
// #bus answers on its own route; onBehalf is the principal #bus sends for;
// guard, when set, runs first under the same lock hold and refuses the send
// with its error; stamp is the schedule a scheduled message comes from.
type sendOpts struct {
	answering, onBehalf string
	guard               func() error
	stamp               *protocol.ScheduleStamp
	observation         *deliveryObservation
}

func (b *Bus) send(e protocol.Envelope, o sendOpts) (protocol.Envelope, error) {
	sent, out, err := b.sendHere(e, o)
	if err != nil || out == nil {
		return sent, err
	}
	return b.forward(sent, out)
}

// sendHere is send up to the network: everything decided and done with b.mu
// held. A message to a mounted name comes back with what to forward, which
// send does after the lock is let go (forward.go).
func (b *Bus) sendHere(e protocol.Envelope, o sendOpts) (protocol.Envelope, *outbound, error) {
	answering, onBehalf := o.answering, o.onBehalf
	to, err := canon(e.To)
	if err != nil {
		return protocol.Envelope{}, nil, err
	}
	from, err := canon(e.From)
	if err != nil {
		return protocol.Envelope{}, nil, err
	}
	b.mu.Lock()
	defer b.unlock()
	if o.guard != nil {
		if err := o.guard(); err != nil {
			return protocol.Envelope{}, nil, err
		}
	}
	// One record, one address: the receiver is named as it is registered.
	to = b.resolve(to)
	var rec protocol.Record
	switch {
	case answering != "" && from == DaemonAgent && to == answering:
		rec, err = b.answerTarget(to)
	case onBehalf != "" && from == DaemonAgent:
		rec, err = b.behalfTarget(onBehalf, to)
	default:
		rec, err = b.sendTarget(from, to)
	}
	if err != nil {
		// An answer is a send, so the asker's Allow governs it; say so, since the
		// answerer did nothing but answer (docs/02-access.md#answers).
		if onBehalf != "" && e.Re != "" && errors.Is(err, ErrNotAllow) {
			return protocol.Envelope{}, nil, fmt.Errorf("#bus may not answer %s on %s's behalf: a redirected answer goes only where the asker may send: %w", to, onBehalf, ErrNotAllow)
		}
		if e.Re != "" && errors.Is(err, ErrNotAllow) {
			return protocol.Envelope{}, nil, fmt.Errorf("%s may not answer %s: an answer needs the receiver's Allow to name the answerer; only #bus answers any asker, and only on the asker's own route: %w", from, to, ErrNotAllow)
		}
		return protocol.Envelope{}, nil, err
	}
	// An answer that cannot be routed is the requester's problem to hear
	// about now. Registered, not live: the name owns a queue whether or not
	// anything is reading it. See docs/04-messaging.md#reply-routing.
	if e.ReplyTo != nil {
		back, err := canon(e.ReplyTo.Name)
		if err != nil {
			return protocol.Envelope{}, nil, fmt.Errorf("reply-to: %w", err)
		}
		back = b.resolve(back)
		if _, known := b.entity(back); !known {
			return protocol.Envelope{}, nil, fmt.Errorf("no such reply address: %s (%w)", back, ErrUnknown)
		}
		e.ReplyTo = &protocol.ReplyTo{Name: back, Topic: e.ReplyTo.Topic, Tag: e.ReplyTo.Tag}
	}
	// Receipts are a closed set: a caller decides whether a message is an
	// answer by looking at this field, so a third value would read as one.
	if e.Receipt != "" && e.Receipt != protocol.ReceiptAck && e.Receipt != protocol.ReceiptDone {
		return protocol.Envelope{}, nil, fmt.Errorf("%w, not %q", ErrReceipt, e.Receipt)
	}
	// Asks are a closed set too, and carry nothing: what is asked is the
	// field, never text an agent would have to recognise in its input.
	if e.Ask != "" {
		switch {
		case e.Ask != protocol.AskStatus && e.Ask != protocol.AskHelp && e.Ask != protocol.AskMCP && e.Ask != protocol.AskHelpConfig && e.Ask != protocol.AskHelpSecret && e.Ask != protocol.AskHelpJSON && e.Ask != protocol.AskImage:
			return protocol.Envelope{}, nil, fmt.Errorf("%w, not %q", ErrAsk, e.Ask)
		case e.Body != "":
			return protocol.Envelope{}, nil, fmt.Errorf("%w: this one has a body", ErrAsk)
		case e.Receipt != "":
			return protocol.Envelope{}, nil, fmt.Errorf("%w: this one is a receipt", ErrAsk)
		}
	}
	e.To, e.From = to, from
	// Provenance is the daemon's: a caller stating where a message came
	// through, or how far it travelled, grants it nothing.
	e.OriginalTo, e.Forwards = "", 0
	// A schedule stamp is the daemon's alone: only a scheduled send carries one.
	e.Schedule = nil
	if o.stamp != nil && from == DaemonAgent {
		stamp := *o.stamp
		e.Schedule = &stamp
	}
	// So are roles: worked out here, at the record the sender addressed, and
	// carried unchanged through every forward and copy
	// (Plans/R1.0-Release/roles.md#roles-are-for-agents).
	// A sender stating them is refused loudly: the error log as well as the
	// sender, since claiming a standing it was never given is no typo.
	if e.Roles != nil {
		// Counted, not echoed: the error log keeps its lines whole, so it
		// carries no text a caller can make as long as it likes.
		b.warnRepeated("%s sent to %s stating %d roles: refused, a sender states no roles", from, to, len(e.Roles))
		return protocol.Envelope{}, nil, fmt.Errorf("%w: a sender states no roles; the daemon works them out", ErrKind)
	}
	// A scheduled firing is the creator's message sent by #bus: it carries the
	// roles the creator holds on the target now, worked out at this firing like
	// may-send, so a schedule can call what its creator may (J139).
	if e.Schedule != nil {
		e.Roles = b.rolesOf(onBehalf, rec)
	} else {
		e.Roles = b.rolesOf(from, rec)
	}
	e.ID = newID()
	e.At = time.Now()
	d, err := life(rec.TTL, e.TTL)
	if err != nil {
		return protocol.Envelope{}, nil, err
	}
	e.Expires = time.Time{}
	if d > 0 {
		e.Expires = e.At.Add(d)
	}
	// The caller's deadline travels with the request. The bus works out the
	// moment, like Expires, so both ends read one clock — and then does
	// nothing with it: giving up early is the agent's call, not the
	// transport's. A caller may not state the moment itself, for the same
	// reason it may not state its own name.
	// See docs/04-messaging.md#request-and-reply.
	e.Deadline = time.Time{}
	if e.Wait != "" {
		w, err := time.ParseDuration(e.Wait)
		if err != nil || w <= 0 {
			return protocol.Envelope{}, nil, fmt.Errorf("%w, not %q", ErrWait, e.Wait)
		}
		e.Deadline = e.At.Add(w)
	}
	// A 📮 channel is an inbox with a name, so publishing to one is an
	// ordinary send. A 📣 channel keeps nothing of its own instead, and an
	// agent or queue with a route passes the message on.
	// One send is one entry in the envelope feed, however many steps and
	// copies it becomes.
	// A mounted name is the remote's: a message its caller sends it goes
	// there, once the lock is let go, and is never queued here. A copy or a
	// message #bus sends on someone's behalf is not its caller's own, and
	// deliver refuses it (Plans/R1.0-Release/federation.md#one-way-first).
	if mountPrefix(rec.Name) != "" && answering == "" && onBehalf == "" {
		out, err := b.outbound(rec, e)
		if err != nil {
			return protocol.Envelope{}, nil, err
		}
		return e, out, nil
	}
	b.fanouts = 0
	if err := b.route(rec, e, o.observation); err != nil {
		return protocol.Envelope{}, nil, err
	}
	observedInbox := ""
	if o.observation != nil {
		observedInbox = o.observation.inbox
	}
	b.reserve(e, observedInbox)
	b.note(e)
	return e, nil, nil
}

// route puts e into rec: into its inbox, or — for an 👾 or 📮 with a
// one-slot deliver_to — one forwarding step on, into the destination, which
// the source keeps no copy of and counts nothing for
// (docs/constitution.md#-channels). Every check comes before anything is
// stored, so a refusal answers the original sender with nothing changed.
// Caller holds the lock.
func (b *Bus) route(rec protocol.Record, e protocol.Envelope, observed *deliveryObservation) error {
	if rec.Kind == protocol.KindPubSub {
		_, err := b.fanout(rec, e)
		return err
	}
	if (rec.Kind == protocol.KindAgent || rec.Kind == protocol.KindQueue) && len(rec.Subs) == 1 {
		next := rec.Subs[0]
		if e.Forwards+1 > maxForwards {
			return fmt.Errorf("%w: at %s", ErrForwards, next)
		}
		// A route that was configured and has stopped working is the
		// source's Owner's to fix, not the sender's mistake: it goes to the
		// error log as well as to the sender (Q108).
		next = b.resolve(next)
		dst, ok := b.entity(next)
		if !ok {
			// A destination declared down or retired answers with its state,
			// after its ACL, as a direct send would
			// (Plans/R1.2/records.md#down-and-retired).
			if held, declared := b.declared(next); declared {
				if !b.admits(held, rec.Name) {
					b.warnRepeated("the route from %s to %s is broken: %s no longer allows %s", rec.Name, next, next, rec.Name)
					return fmt.Errorf("%s may not forward to %s: %w", rec.Name, next, ErrNotAllow)
				}
				b.warnRepeated("the route from %s to %s is broken: %s is %s", rec.Name, next, next, held.Status)
				return stateErr(held)
			}
			b.warnRepeated("the route from %s to %s is broken: %s is absent or inactive", rec.Name, next, next)
			return fmt.Errorf("no such route destination: %s, from %s (%w)", next, rec.Name, ErrUnknown)
		}
		// The destination's ACL must list the forwarding record itself:
		// neither the sender's nor the source's Owner's access stands in.
		if !b.admits(dst, rec.Name) {
			b.warnRepeated("the route from %s to %s is broken: %s no longer allows %s", rec.Name, next, next, rec.Name)
			return fmt.Errorf("%s may not forward to %s: %w", rec.Name, next, ErrNotAllow)
		}
		if err := b.rolesMayPass(rec, dst, e); err != nil {
			return err
		}
		e.Forwards++
		if e.OriginalTo == "" {
			e.OriginalTo = rec.Name
		}
		e.To = dst.Name
		// The destination's own TTL, as for a direct send.
		if d, err := life(dst.TTL, e.TTL); err == nil {
			e.Expires = time.Time{}
			if d > 0 {
				e.Expires = e.At.Add(d)
			}
		}
		return b.route(dst, e, observed)
	}
	return b.deliver(rec, b.ensure(rec.Name), e, observed)
}

// rolesMayPass refuses carrying roles from src on to dst unless src's Owner
// owns dst or maintains it: a role is a standing toward src, and it may not
// arrive at a record someone else answers for. It fails loudly — the error log
// as well as the sender — because a configured route stopped working
// (Plans/R1.0-Release/roles.md#roles-are-for-agents). Caller holds b.mu.
func (b *Bus) rolesMayPass(src, dst protocol.Record, e protocol.Envelope) error {
	if len(e.Roles) == 0 || src.Owner == dst.Owner || b.maintains(src.Owner, dst) {
		return nil
	}
	b.warnRepeated("a message holding roles %s was not passed from %s to %s: %s's Owner %s neither owns nor maintains %s", strings.Join(e.Roles, ", "), src.Name, dst.Name, src.Name, src.Owner, dst.Name)
	return fmt.Errorf("%w: %s may not pass roles on to %s, which its Owner %s neither owns nor maintains", ErrNotAllow, src.Name, dst.Name, src.Owner)
}

// admits says whether a record's allow list itself names name — the one list
// a forwarding hop is judged by (docs/constitution.md#-channels). Caller holds
// b.mu.
func (b *Bus) admits(r protocol.Record, name string) bool {
	alias := b.alias(name)
	for _, s := range useActors(r) {
		// "*" is every active User and Agent (docs/02-access.md#acl), so it
		// admits a forwarding agent and never a queue or topic source.
		if s == "*" && b.actor(name) || s == name || alias != "" && s == alias || b.member(name, s) || b.runtimeTerm(name, s, r) {
			return true
		}
	}
	return false
}

// actor says whether name speaks on the bus: a User or a live Agent.
// Caller holds b.mu.
func (b *Bus) actor(name string) bool {
	if _, user := b.users[name]; user {
		return true
	}
	name = b.resolve(name)
	r, ok := b.entity(name)
	return ok && r.Kind == protocol.KindAgent
}

// deliver puts one envelope into one inbox: into a waiter if one is there,
// into the queue otherwise, and into neither if the queue is full and its
// record said strict. It is the only door into an inbox, so a fan-out copy
// obeys the receiver's bound and overflow exactly as a send does.
// Caller holds the lock.
func (b *Bus) deliver(rec protocol.Record, in *inbox, e protocol.Envelope, observed *deliveryObservation) error {
	// A mounted name keeps no inbox here: only its caller's own send reaches
	// it, and that goes to the remote (sendHere). A copy, a route or a
	// message #bus sends on someone's behalf stops at this door.
	if mountPrefix(rec.Name) != "" {
		return fmt.Errorf("%w: %s is a mounted name: only a message its caller sends goes through the mount", ErrKind, rec.Name)
	}
	// A waiter was admitted when it began to wait, and is handed the message
	// as admitted (docs/constitution.md#authority-at-the-door).
	// A waiter that asked for this topic and tag is served ahead of the
	// unfiltered reader — otherwise a `call` loses its reply to whichever
	// reader happened to block first.
	// See docs/04-messaging.md#one-reader-per-inbox.
	// A reply its caller reserved is the exception: only a filtered reader
	// takes it, and it queues for one otherwise (reply_hold.go).
	now := time.Now()
	in.purgeGone()
	if observed != nil {
		readers := len(in.waiters)
		*observed = deliveryObservation{inbox: rec.Name, readers: &readers}
	}
	held := in.held(e, now)
	// An asks-only read is for an agent that has no reader: while an
	// unfiltered one waits, the ask goes to it, since the agent answers about
	// itself (asks_only.go).
	ordinary := in.unfilteredWaiter() != nil
	for _, filteredPass := range []bool{true, false} {
		for i, w := range in.waiters {
			if w.filtered != filteredPass {
				continue
			}
			if w.filtered && !w.takes(e) {
				continue
			}
			if w.asks && ordinary {
				continue
			}
			if held && !w.filtered {
				continue
			}
			if w.filtered {
				in.served(e, now)
			}
			in.removeWaiter(i)
			in.in, in.out = in.in+1, in.out+1 // straight through: in and out at once
			w.ch <- e
			return nil
		}
	}
	// A full queue either refuses the new message or forgets the oldest, and
	// the receiver's record says which. Refusing is the default because
	// losing a job silently is worse than failing visibly; a ring is for the
	// streams where the newest matters most (docs/04-messaging.md#overflow).
	bound := boundOf(rec)
	if len(in.queue) >= bound {
		// What has already expired is not fullness: count it as expiry and
		// see whether there is room after all.
		b.prune(in, e.At)
	}
	if len(in.queue) >= bound {
		if rec.Full != protocol.OverflowRing {
			in.refusedReply(e, now)
			return fmt.Errorf("%w: %s holds %d", ErrFull, rec.Name, len(in.queue))
		}
		in.queue = take(in.queue, 0)
		in.dropped++ // a real loss, so `status` and `ls` report it
	}
	in.queue = append(in.queue, e)
	in.in++
	in.wakeLooks(now)
	return nil
}

// fanout is what a 📣 channel does instead of holding a queue: one copy
// into each recipient's own inbox, where that recipient's bound, overflow,
// TTL and reader apply. The channel itself keeps nothing.
//
// One recipient cannot stop the channel: a copy that will not fit is counted
// as a drop and the others still go. A publisher a stopped reader can block
// is a queue, and a 📮 channel is what that caller wanted.
// Caller holds the lock.

// maxForwards is how many forwarding steps a message may take: the step that
// would go past it is refused before anything is stored
// (docs/constitution.md#-channels).
const maxForwards = 10

// ErrForwards is a message that would take one forwarding step too many.
var ErrForwards = errors.New("the message would pass through more than ten forwarding steps")

// errFanouts is a send that passed through more than ten 📣 channels in all:
// a Deliver-To loop, a configuration error that fails the whole send.
var errFanouts = fmt.Errorf("%w: the send passed through more than ten pubsub channels, a deliver-to loop", ErrForwards)

// fanout publishes e to topic. Each recipient is a branch one forwarding step
// on, answered by its own destination's rules — a 📣 recipient a further
// publication. The pubsub channel stores nothing; its in counts publications at least
// one recipient took, and its out the copies accepted
// (docs/constitution.md#pubsub-routing). Caller holds the lock.
func (b *Bus) fanout(topic protocol.Record, e protocol.Envelope) (protocol.Envelope, error) {
	// The channel's ACL is not consulted here. It says who may publish, and
	// who receives is this separate list — so a recipient goes on receiving
	// whether or not it could ever publish, and the way to stop the copies
	// is to take the name off the list.
	// See docs/04-messaging.md#deliver-to.
	//
	// Whether the caller is refused depends on whether anything gets
	// through (docs/constitution.md#common-record-fields): a copy that one
	// recipient cannot take is that recipient's own drop, written to the
	// error log, while the others still get theirs; a publication that no
	// recipient takes is refused before anything is stored or counted.
	// An inactive Group on the list grants nothing: its members take no copy
	// through it, it is no failed recipient and adds no drop, and the log says
	// so (docs/constitution.md#common-record-fields).
	for _, term := range topic.Subs {
		if r, ok := b.records[term]; ok && r.Kind == protocol.KindGroup && !b.live(r) {
			b.warnRepeated("a publication to %s ignored its deliver-to group %s, which is inactive", topic.Name, term)
		}
	}
	var failed []string
	var why []error
	// The depth limit alone bounds no width: 📣 channels listing each other
	// multiplied the copies on every step under it. So a send counts every
	// 📣 it passes through, and the eleventh fails it loudly.
	if b.fanouts++; b.fanouts > maxForwards {
		b.report(ports.Error, "a send to %s passed through more than %d pubsub channels: a deliver-to loop", topic.Name, maxForwards)
		return protocol.Envelope{}, errFanouts
	}
	delivered := 0
	for _, s := range b.deliverTo(topic) {
		sub, known := b.records[s]
		// A User reaches the list only through a Group, a User term being
		// refused on the list itself: a person is never a published copy's
		// recipient, so it is skipped, counted as no drop, and said (Q126).
		if known && sub.Kind == protocol.KindUser {
			b.warnRepeated("a publication to %s skipped %s, a User in a deliver-to group: a User is never a published copy's recipient", topic.Name, s)
			continue
		}
		// A kind that cannot receive is the snapshot case, Manage having
		// refused one since 0.6.15; a name with no record was never on the
		// list, removal taking its references with it. Neither is a
		// recipient, so neither is a failed one.
		if !known || !canReceive(sub) && sub.Kind != protocol.KindPubSub {
			continue
		}
		if !b.live(sub) {
			failed, why = append(failed, s), append(why, fmt.Errorf("%w: %s is inactive", ErrUnknown, s))
			continue
		}
		// Each branch is a forwarding step, and is answered by its own
		// destination's rules, its route included.
		if e.Forwards+1 > maxForwards {
			failed, why = append(failed, s), append(why, fmt.Errorf("%w: at %s", ErrForwards, s))
			continue
		}
		// A copy carrying roles goes only where the channel's Owner answers.
		if err := b.rolesMayPass(topic, sub, e); err != nil {
			failed, why = append(failed, s), append(why, err)
			continue
		}
		c := e
		c.To, c.Forwards = s, e.Forwards+1
		if c.OriginalTo == "" {
			c.OriginalTo = topic.Name
		}
		// The recipient's own TTL, as for a direct send and a forward hop.
		if d, err := life(sub.TTL, e.TTL); err == nil {
			c.Expires = time.Time{}
			if d > 0 {
				c.Expires = e.At.Add(d)
			}
		}
		if err := b.route(sub, c, nil); errors.Is(err, errFanouts) {
			return protocol.Envelope{}, err
		} else if err != nil {
			failed, why = append(failed, s), append(why, err)
			continue
		}
		delivered++
	}
	if delivered == 0 && len(failed) == 0 {
		// Nothing to take it is the flow broken, not a success nobody hears:
		// an empty list, or one whose every term reached no active recipient.
		if len(topic.Subs) > 0 {
			b.warnRepeated("a publication to %s had no recipient left: no deliver-to term reached an active recipient", topic.Name)
		}
		return protocol.Envelope{}, fmt.Errorf("%s has no recipient to take it (%w)", topic.Name, ErrUnknown)
	}
	if delivered == 0 && len(failed) > 0 {
		b.warnRepeated("a publication to %s reached none of its %d recipients: %s", topic.Name, len(failed), strings.Join(failed, ", "))
		return protocol.Envelope{}, fmt.Errorf("no recipient of %s took it: %w", topic.Name, why[0])
	}
	// Routing counters, neither depth nor consumption: one publication in,
	// one out per accepted copy, never again when a copy is read.
	router := b.ensure(topic.Name)
	router.in++
	router.out += delivered
	for i, s := range failed {
		// The copy that could not land is the RECIPIENT's loss: its page is
		// where that has to show, and the error log says which and why.
		b.ensure(s).dropped++
		b.warnRepeated("a copy of a publication to %s was not delivered to %s: %s", topic.Name, s, why[i])
	}
	return e, nil
}

// Subscribe takes the caller off a 📣 channel's Deliver-To list. Putting a
// name on it is the channel manager's, through Manage: delivery is no longer
// gated by the channel's ACL, so a name adding itself would be answering to
// nobody. Taking yourself off stays yours, because it is your inbox that
// fills.
// See docs/04-messaging.md#deliver-to.
func (b *Bus) Subscribe(caller, channel string, on bool) (protocol.Record, error) {
	who, err := canon(caller)
	if err != nil {
		return protocol.Record{}, err
	}
	n, err := canon(channel)
	if err != nil {
		return protocol.Record{}, err
	}
	b.mu.Lock()
	defer b.unlock()
	n = b.resolve(n)
	r, known := b.served(n)
	// A channel you may not see does not exist as far as you are concerned,
	// exactly as a lookup answers — except to a name it delivers to, which
	// would otherwise have no way to stop copies it never asked for. Being
	// on the list is not being allowed to publish.
	// See docs/02-access.md#acl.
	if !known || !(b.may(who, r) || b.receives(r, who)) {
		return protocol.Record{}, fmt.Errorf("%w: %s", ErrUnknown, n)
	}
	if r.Kind != protocol.KindPubSub {
		return protocol.Record{}, fmt.Errorf("%w: only a pubsub channel has a deliver-to list, and %s is not one", ErrKind, n)
	}
	// No write makes a pubsub at mount/*, but one stored before that rule
	// loads as it is (warnInvalidMounts): its list is still the daemon
	// Owner's alone, a recipient leaving included.
	if err := b.mountGate(who, r); err != nil {
		return protocol.Record{}, err
	}
	if on {
		return protocol.Record{}, fmt.Errorf("%w: %s decides who %s delivers to; ask to be put on its list", ErrNotOwner, r.Owner, n)
	}
	// Removing a name that is not there is a no-op, but removing a name that
	// receives through a group is not: the copies would keep arriving, so say
	// which group instead of reporting a removal that did not happen. Asked of
	// the list without the caller's own entry, which a name on it both ways
	// also has (issues/done/2026-10/2026-10-17.md#A19).
	r.Subs = drop1(r.Subs, who)
	if g := b.receivesThrough(r, who); g != "" {
		return protocol.Record{}, fmt.Errorf("%w: %s is on %s through %s, so leaving %s is what stops the copies", ErrNotOwner, who, n, g, g)
	}
	b.setRecord(n, r)
	if err := b.commit(); err != nil {
		return protocol.Record{}, err
	}
	return b.withLiveness(n, b.answer(who, r)), nil
}

// drop1 returns the list without s, in a slice of its own: the stored record
// shares its backing array with whatever a query already handed out.
func drop1(list []string, s string) []string {
	out := list[:0:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

// life is how long this message is worth delivering: what the sender asked
// for, never more than what the receiver's queue allows. Either may be
// unset; unset on both means it waits until consumed.
// See docs/04-messaging.md#message-ttl.
func life(queue, msg string) (time.Duration, error) {
	var q, m time.Duration
	var err error
	if queue != "" {
		q, _ = time.ParseDuration(queue) // validated at Register
	}
	if msg != "" {
		if m, err = time.ParseDuration(msg); err != nil || m <= 0 {
			return 0, fmt.Errorf("%w, not %q", ErrTTL, msg)
		}
	}
	switch {
	case m == 0:
		return q, nil
	case q == 0 || m < q:
		return m, nil
	default:
		// Asking for longer than the queue keeps is not an error — the queue
		// simply does not keep it that long. The receiver owns its retention
		// the same way it owns its overflow.
		return q, nil
	}
}

// prune drops what has outlived its moment, counting it apart from overflow.
// It runs where the queue is already being walked, so the hot path pays for
// nothing it was not already doing.
func (b *Bus) prune(in *inbox, now time.Time) {
	if len(in.queue) == 0 {
		return
	}
	kept := in.queue[:0]
	for _, e := range in.queue {
		if !e.Expires.IsZero() && now.After(e.Expires) {
			in.expired++
			// A schedule's message expiring unread is its holder's to hear
			// about; the engine reports it outside this lock.
			if e.Schedule != nil && len(b.schedExpired) < 1000 {
				b.schedExpired = append(b.schedExpired, expiredFiring{id: e.Schedule.ID, target: e.To})
			}
			continue
		}
		kept = append(kept, e)
	}
	for i := len(kept); i < len(in.queue); i++ {
		in.queue[i] = protocol.Envelope{}
	}
	in.queue = kept
}

// Consume takes one message, at-most-once: it is handed over and gone.
// A filter waits for one topic+tag; an unfiltered read takes the next of
// anything, and there may be only one of those at a time unless the readers
// asked to share the inbox.
// See docs/04-messaging.md#one-reader-per-inbox.
func (b *Bus) Consume(ctx context.Context, name, topic, tag string, filtered, share bool) (protocol.Envelope, error) {
	return b.ConsumeAs(ctx, name, name, topic, tag, filtered, share)
}

func (b *Bus) ConsumeAs(ctx context.Context, caller, name, topic, tag string, filtered, share bool) (protocol.Envelope, error) {
	d, err := b.ConsumeAddressed(ctx, caller, name, topic, tag, "", filtered, share)
	return d.Envelope, err
}

// Delivery keeps the exact inbox a poll took from until the transport has
// checked its reader. Only the envelope crosses the wire.
type Delivery struct {
	protocol.Envelope
	inbox *inbox
	// Again says that this message was handed out before and not confirmed
	// (kept.go).
	Again bool
}

// ConsumeAddressed is ConsumeAs that may also take only the messages sent to
// one address: a forwarded message's original_to, or the to of one that was
// not forwarded (Plans/R1.0-Release/runner-implementation.md#many-names-into-one-inbox).
func (b *Bus) ConsumeAddressed(ctx context.Context, caller, name, topic, tag, addressed string, filtered, share bool) (Delivery, error) {
	name, err := canon(name)
	if err != nil {
		return Delivery{}, err
	}
	if name == DaemonAgent && caller != DaemonAgent {
		return Delivery{}, ErrNotAllow
	}
	if addressed != "" {
		if addressed, err = canon(addressed); err != nil {
			return Delivery{}, err
		}
		filtered = true
	}
	// An asks-only read is a filtered one: it may wait beside the unfiltered
	// reader and never makes it, or is made, a second reader.
	asksOnly, _ := ctx.Value(asksOnlyKey{}).(bool)
	if asksOnly {
		filtered = true
	}
	b.mu.Lock()
	// An inbox belongs to a registered name. Creating one for whoever asks
	// would let any caller name leave a permanent entry behind — and the
	// wait could never end anyway, because Send refuses an unknown
	// receiver, so nothing can ever arrive in it.
	name = b.resolve(name)
	rec, known := b.served(name)
	if !known {
		b.unlock()
		return Delivery{}, fmt.Errorf("no inbox for %s: register it first (%w)", name, ErrUnknown)
	}
	if err := b.authorizeConsume(caller, rec); err != nil {
		b.unlock()
		return Delivery{}, err
	}
	// After the ACL, for the same reason Send asks in that order.
	if !onBus(rec) {
		b.unlock()
		return Delivery{}, fmt.Errorf("%w: %s is external and has no queue here to read", ErrKind, name)
	}
	in := b.ensure(name)
	// A reader that is already gone takes nothing, not even what is queued.
	if alive, _ := ctx.Value(aliveKey{}).(func() bool); alive != nil && !alive() {
		b.unlock()
		return Delivery{}, context.Canceled
	}
	// Never handed to a consumer: the check is here, where the message would
	// otherwise be handed over. See docs/04-messaging.md#message-ttl.
	b.prune(in, time.Now())

	host, _ := ctx.Value(hostKey{}).(string)
	now := time.Now()
	if !filtered {
		if e, again := b.fromKept(in, ctx, share, now); again {
			b.unlock()
			return Delivery{e, in, true}, nil
		}
	}
	for i, e := range in.queue {
		// A reply kept for its caller's filtered reader stays queued past
		// an unfiltered one (reply_hold.go).
		if !filtered && in.held(e, now) {
			continue
		}
		if !filtered || (selects(topic, tag, addressed, e) && (!asksOnly || e.Ask != "")) {
			if filtered {
				in.served(e, now)
			}
			in.queue = take(in.queue, i)
			in.out++
			if host != "" {
				in.noteHost(host, time.Now())
			}
			if _, asks := confirming(ctx); asks && !filtered && !share {
				in.kept = &keptMessage{e, now}
			}
			b.unlock()
			return Delivery{Envelope: e, inbox: in}, nil
		}
	}
	if filtered && caller == name {
		if n := in.replyRefused(topic, tag, now); n > 0 {
			b.unlock()
			return Delivery{}, ownInboxFull{name, n}
		}
	}
	// A reader that cancelled is no reader: its waiter must not make this one
	// a second reader, nor take the next message.
	in.purgeGone()
	// Two unfiltered readers are a pool when they both said so, and a bug
	// otherwise — a session's CLI reading the queue its push adapter is
	// reading. Asking is what tells the daemon which it has, and it costs a
	// worker one word. Either side declining keeps the old refusal: a reader
	// that wants the inbox to itself still gets it.
	// See docs/04-messaging.md#one-reader-per-inbox.
	if !filtered {
		for _, w := range in.waiters {
			if !w.filtered && !(share && w.share) {
				b.unlock()
				return Delivery{}, ErrTwoReads
			}
		}
	}
	w := &waiter{topic: topic, tag: tag, addressed: addressed, filtered: filtered, asks: asksOnly, share: share, ch: make(chan protocol.Envelope, 1), ctx: ctx}
	w.alive, _ = ctx.Value(aliveKey{}).(func() bool)
	in.addWaiter(w)
	// An admitted waiter states its host when it begins and again when it
	// ends, so a full pool whose places are all taken stays listed.
	if host != "" {
		in.noteHost(host, time.Now())
		defer b.touchHost(in, host)
	}
	callID, _ := ctx.Value(callIDKey{}).(string)
	var call *hold
	if callID != "" && caller == name && filtered && topic != "" && tag != "" {
		for _, h := range in.holds {
			if h.requestID == callID && h.topic == topic && h.tag == tag && h.destination != "" {
				call = h
				break
			}
		}
	}
	b.unlock()

	if call != nil {
		return b.waitCallReply(ctx, in, w, call)
	}
	d, err := b.waitReply(ctx, in, w)
	if err == nil {
		b.keep(ctx, d, filtered, share)
	}
	return d, err
}

func (b *Bus) waitReply(ctx context.Context, in *inbox, w *waiter) (Delivery, error) {
	select {
	case e := <-w.ch:
		return b.handed(in, w, e, ctx)
	case <-ctx.Done():
		// A send may have handed us a message just as the wait expired. Settle
		// that race under the same lock a send holds: either we take what was
		// delivered, or we remove the waiter so nothing can be delivered to it.
		if e, delivered := b.settle(in, w); delivered {
			return b.handed(in, w, e, ctx)
		}
		return Delivery{}, ctx.Err()
	}
}

// handed returns a cancelled poll's message to its inbox in arrival order.
// A wait that merely timed out still has its reader and keeps the message.
func (b *Bus) handed(in *inbox, w *waiter, e protocol.Envelope, ctx context.Context) (Delivery, error) {
	d := Delivery{Envelope: e, inbox: in}
	if !w.gone() {
		return d, nil
	}
	b.Requeue(d)
	// A reader the transport says is gone may have a context that has not
	// heard: it still gets an error, never an empty message as a success.
	if err := ctx.Err(); err != nil {
		return Delivery{}, err
	}
	return Delivery{}, context.Canceled
}

// Requeue returns an undelivered message to its original inbox. The caller's
// spelling may be an alias, and even the registered name may now belong to
// somebody else. A removed inbox takes its in-flight messages with it.
func (b *Bus) Requeue(d Delivery) {
	b.mu.Lock()
	defer b.unlock()
	in, e := d.inbox, d.Envelope
	if in == nil || in.name == "" || e.ID == "" {
		return
	}
	if d.Again {
		return // it is still kept, and handed out again at the next read
	}
	if in.kept != nil && in.kept.ID == e.ID {
		b.unkeep(in)
	}
	in.out--
	now := time.Now()
	b.restore(in.name, in, e, now)
	in.purgeGone()
	held := in.held(e, now)
	ordinary := in.unfilteredWaiter() != nil
	for _, filteredPass := range []bool{true, false} {
		for i, w := range in.waiters {
			if w.filtered != filteredPass || (w.filtered && !w.takes(e)) || (w.asks && ordinary) || (held && !w.filtered) {
				continue
			}
			if w.filtered {
				in.served(e, now) // delivered: its reservation ends, as at a send
			}
			in.removeWaiter(i)
			in.out++
			w.ch <- e
			return
		}
	}
	in.notifyReaderWatch() // a call's request can become pending again
	// Back where its arrival puts it, so what a filtered read skipped over is
	// not jumped.
	at := 0
	for at < len(in.queue) && !in.queue[at].At.After(e.At) {
		at++
	}
	in.queue = slices.Insert(in.queue, at, e)
	in.wakeLooks(now)
}

// selects says whether a filtered read takes e. Each filter names one field
// and an absent one matches anything, so `--topic X` alone takes a tagged
// message on X (docs/04-messaging.md#inbox-selection-and-filters).
func selects(topic, tag, addressed string, e protocol.Envelope) bool {
	return (topic == "" || e.Topic == topic) && (tag == "" || e.Tag == tag) &&
		(addressed == "" || addressedTo(e) == addressed)
}

// addressedTo is the address a sender wrote: original_to once forwarded.
func addressedTo(e protocol.Envelope) string {
	if e.OriginalTo != "" {
		return e.OriginalTo
	}
	return e.To
}

// settle removes a waiter, unless a message reached it first — in which case
// it returns that message. Nothing is dropped in between.
func (b *Bus) settle(in *inbox, w *waiter) (protocol.Envelope, bool) {
	b.mu.Lock()
	defer b.unlock()
	select {
	case e := <-w.ch:
		return e, true
	default:
	}
	in.deleteWaiter(w)
	return protocol.Envelope{}, false
}

type Status struct {
	Up string `json:"up"`
	// Realm is the bus setup's default realm for new automatic names, absent
	// when none is saved (Plans/R1.0-Release/daemon-configuration.md).
	Realm   string `json:"realm,omitempty"`
	Records int    `json:"records"` // live records on the node
	Queued  int    `json:"queued"`
	Waiting int    `json:"waiting"`
	Dropped int    `json:"dropped"` // lost to overflow since start
	Expired int    `json:"expired"` // outlived their TTL since start
	// Absent unless it has something to say: a first start has no previous
	// stop to have been clean or otherwise.
	Unclean bool `json:"unclean,omitempty"` // the last run did not stop cleanly
	// Refusals by kind, and only the kinds that have happened. A reason
	// with a zero beside it is noise on every other node.
	Refused map[string]int `json:"refused,omitempty"`
	// Records by kind, node-wide, and every kind of the closed set whether or
	// not the node holds one. A total alone cannot say which of the four
	// listings grew, and an absent kind here would read as an older daemon
	// rather than as a node with none of them.
	// See docs/03-records.md#record-kinds.
	Kinds map[string]int `json:"kinds"`
	// Records inactive only because their owning User is, and the messages
	// they hold. Node-wide, so it is answered to the daemon Owner and the
	// Administrators — who can reactivate that User — and absent for anybody
	// else, which a face must read as unobserved rather than as none.
	// See docs/05-discovery.md#overview-and-diagnostics.
	OwnerInactive *OwnerInactive `json:"owner_inactive,omitempty"`
}

// OwnerInactive counts what an inactive User's reactivation would bring back:
// records whose own status is active, owned by a User who is not, other than
// that User's own record.
type OwnerInactive struct {
	Records  int `json:"records"`
	Messages int `json:"messages"`
}

// Uptime reads only the process start time, immutable after New. Public node
// identity must not scan private inbox state to obtain this one value.
func (b *Bus) Uptime() string { return time.Since(b.started).Round(time.Second).String() }

func (b *Bus) Status() Status {
	b.mu.Lock()
	defer b.unlock()
	return b.status()
}

// StatusFor is Status as caller may read it: the owner-inactive count only to
// the daemon Owner and an active Administrator.
func (b *Bus) StatusFor(caller string) Status {
	b.mu.Lock()
	defer b.unlock()
	s := b.status()
	if caller == b.admin || b.isAdministrator(caller) {
		s.OwnerInactive = b.ownerInactive()
	}
	return s
}

// ownerInactive is the count behind OwnerInactive. Caller holds b.mu.
func (b *Bus) ownerInactive() *OwnerInactive {
	out := &OwnerInactive{}
	for name, r := range b.records {
		// A record owned by no User is a leftover, not a suspension.
		if _, isUser := b.users[r.Owner]; !isUser || b.userActive(r.Owner) || !ownActive(r) || name == r.Owner {
			continue
		}
		out.Records++
		if in := b.inboxes[name]; in != nil {
			out.Messages += len(in.queue)
		}
	}
	return out
}

// status is the node-wide answer. Caller holds b.mu.
func (b *Bus) status() Status {
	s := Status{
		Up:    b.Uptime(),
		Realm: busRealm(b.records[DaemonAgent].Config),
		Kinds: map[string]int{},
	}
	for _, kind := range protocol.Kinds {
		s.Kinds[kind] = 0
	}
	// Inactive records are no entities, so the node counts only the live.
	for _, r := range b.records {
		if b.live(r) {
			s.Kinds[r.Kind]++
			s.Records++
		}
	}
	// Summed, not counted a second time: the node's total has one home, and
	// it is the inboxes that lost the work.
	for _, in := range b.inboxes {
		s.Queued += len(in.queue)
		s.Waiting += len(in.waiters)
		s.Dropped += in.dropped
		s.Expired += in.expired
	}
	s.Unclean = b.unclean
	if len(b.refused) > 0 {
		s.Refused = make(map[string]int, len(b.refused))
		for k, n := range b.refused {
			s.Refused[k] = n
		}
	}
	return s
}

// Owned lists the names this caller is answerable for: the records they own,
// and their own name, which holds a credential whether or not anything is
// registered under it. It is the registry half of the dashboard's my-names
// view — the credential half is the token store's
// (docs/05-discovery.md#what-it-shows).
func (b *Bus) Owned(caller string) []string {
	b.mu.Lock()
	defer b.unlock()
	out := []string{caller}
	for name, r := range b.records {
		if name != caller && r.Owner == caller && b.live(r) {
			out = append(out, name)
		}
	}
	return out
}

// Refuse records that a call was turned away, and for what reason. The face
// calls it because one of the kinds — a credential that is not one — is
// refused before core is ever reached
// (docs/02-access.md#what-a-call-carries).
func (b *Bus) Refuse(kind string) {
	b.mu.Lock()
	defer b.unlock()
	b.refused[kind]++
}

func newID() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Leave room for the environment variable name below the OS exec limit.
const maxConfigBytes = 64 * 1024

func configSize(compact []byte) error {
	if len(compact) > maxConfigBytes {
		return fmt.Errorf("%w: compact configuration exceeds %d bytes (64 KiB)", ErrConfig, maxConfigBytes)
	}
	return nil
}
