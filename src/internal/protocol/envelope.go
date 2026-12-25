package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// MaxJSONRequestBytes bounds a standard daemon JSON request, including its
// envelope and escaping. Endpoints with their own body limits set those separately.
const MaxJSONRequestBytes = 1 << 20

// SendResult is the acceptance returned only to the sender. Readers counts
// waiting reads before delivery. A destination without a single local inbox
// has no count.
type SendResult struct {
	Envelope
	Readers *int `json:"readers,omitempty"`
}

func NoReadWaiting(name string) string { return "no read is waiting on " + name + " now" }

// Envelope is what the bus reads, counts and routes. The body is carried but
// not interpreted; from R1 it is ciphertext.
// See docs/02-access.md#trust-boundary.
type Envelope struct {
	ID    string    `json:"message_id"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	Topic string    `json:"topic,omitempty"`
	Tag   string    `json:"tag,omitempty"`
	Body  string    `json:"body"`
	At    time.Time `json:"at"`

	// A receipt is an ordinary message that happens to say something about
	// another one: ack = got it, done = finished. Both come from the
	// receiver, carry the original topic and tag so the sender's wait matches
	// them, and name the message they are about.
	// See docs/04-messaging.md#receipts.
	Receipt string `json:"receipt,omitempty"` // "", "ack" or "done"
	Re      string `json:"re,omitempty"`      // the message_id this is about
	// Ask asks the receiver about itself rather than giving it work: help
	// for methods, help-config for Configuration, help-secret for environment
	// declarations, mcp for tools. The body is empty;
	// no body text is reserved, so an agent that knows nothing of asks sees
	// a message with no input (docs/constitution.md#agent-self-description).
	Ask string `json:"ask,omitempty"` // "", "help", "help-config", "help-secret", "help-json", "image", "mcp" or "status"
	// Roles are what the sender holds toward the record it addressed, worked
	// out by the daemon at the send — owner and maintainer, for now — and
	// passed through every forward unchanged. A sender never states them
	// (Plans/R1.0-Release/roles.md#roles-are-for-agents).
	Roles []string `json:"roles,omitempty"`
	// Relayed says the text is passed on, not the sender's own. A sender may
	// state it, and the message and its copies keep it; what the daemon
	// writes itself has none (docs/09-daemon-api.md#send-and-consume).
	Relayed bool `json:"relayed,omitempty"`

	// ReplyTo sends the answer somewhere other than back to the sender. The
	// default route needs no field — the sender's own name with this topic
	// and tag — so this is set only when the answer belongs to a third
	// party. Its agent must be REGISTERED when the request is accepted:
	// an answer that cannot be routed is a fact the requester should learn
	// now, not when it bounces.
	// See docs/04-messaging.md#reply-routing.
	ReplyTo *ReplyTo `json:"reply_to,omitempty"`
	// Schedule says this message is a schedule's firing, sent by #bus on its
	// creator's behalf; the daemon stamps it and refuses it from a sender
	// (Plans/R1.0-Release/cron-in-core.md#firing).
	Schedule *ScheduleStamp `json:"schedule,omitempty"`
	// OriginalTo names the destination a forwarded or published message came
	// through, and Forwards counts its forwarding steps; both are the
	// daemon's, never a caller's (docs/constitution.md#-channels).
	OriginalTo string `json:"original_to,omitempty"`
	Forwards   int    `json:"forwards,omitempty"`

	// TTL is how long this message is worth delivering, stated by the
	// sender; the receiver's queue bounds it. A question nobody should
	// answer late sets one.
	// See docs/04-messaging.md#message-ttl.
	TTL string `json:"ttl,omitempty"`

	// Expires is when the daemon will stop delivering it, worked out once
	// at accept from the two TTLs. Absolute, so the queue compares rather
	// than parses — the sender states a duration, the bus keeps a moment.
	Expires time.Time `json:"expires,omitempty"`

	// Wait is how long the caller will wait for an answer, and Deadline is
	// the moment that lands on, worked out at accept the way Expires is.
	// It travels so that an agent can see the answer is already too late
	// and not do the work at all.
	//
	// It is the CALLER's, which is what makes it a second pair rather than
	// a spelling of the TTL: the receiver's queue bounds a TTL and does not
	// bound this, and the bus never acts on it — a message whose caller has
	// gone is still delivered, because only the agent knows whether the
	// work is worth doing for somebody else.
	// See docs/04-messaging.md#request-and-reply.
	Wait     string    `json:"wait,omitempty"`
	Deadline time.Time `json:"deadline,omitempty"`
}

// TooLate says the caller has stopped waiting. No deadline means no answer
// was promised by any moment, which is not the same as a deadline that has
// passed — so a message without one is never too late.
func (e Envelope) TooLate(now time.Time) bool {
	return !e.Deadline.IsZero() && now.After(e.Deadline)
}

// IsAnswer says this answers a message and asks for nothing back: it names one
// in re and states no reply-to. A person's Reply in a chat names a message too,
// but states where its answer goes, so it is a request.
func (e Envelope) IsAnswer() bool {
	return e.Receipt == "" && e.Re != "" && e.ReplyTo == nil
}

// ReplyTo is a route, not a promise: registered says the name owns a queue,
// never that anything is reading it.
// See docs/04-messaging.md#reply-routing.
type ReplyTo struct {
	// Name, not Service: what an answer goes to is a name with a queue
	// here, and a service is the external case that has none.
	// See docs/03-records-service.md#it-has-no-queue-here.
	Name  string `json:"name"`
	Topic string `json:"topic,omitempty"`
	Tag   string `json:"tag,omitempty"`
}

// MaintainerList is the resource's explicit management grants, encoded as an array.
type MaintainerList []string

func (m *MaintainerList) UnmarshalJSON(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 || strings.TrimSpace(string(data))[0] != '[' {
		return fmt.Errorf("maintainers must be an array of names")
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return fmt.Errorf("maintainers must be an array of names: %w", err)
	}
	*m = many
	return nil
}

// NoOwnerID is the owner_id of a stored record whose owner was no User when
// owner IDs were first kept: no User ever has it, so such a record is always
// incorrect (docs/constitution.md#persistence-and-loading).
const NoOwnerID = ^uint32(0)

// Record is one registered name, of one of the record kinds. Registering is
// pushing a description; the thing itself need not know the bus exists.
// See docs/03-records.md#record-kinds.
type Record struct {
	// ID is the internal registry_id: stable, persisted, never reused and
	// never the public identity, so it is on no answer
	// (docs/constitution.md#common-record-fields).
	ID uint32 `json:"-"`
	// OwnerID is the owning User's internal user_id, kept beside Owner so a
	// User recreated under a vanished one's name is not taken for it. Like ID
	// it is persisted and on no answer; 0 is a record written without one
	// (docs/constitution.md#common-record-fields).
	OwnerID uint32 `json:"-"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`           // one of Kinds; a closed set
	Addr    string `json:"addr,omitempty"` // host:port, a path, a URL

	// Proto says HOW to call this, where Addr says where. Empty is the
	// answer for almost everything: no protocol means one of the four kinds
	// with a queue here — send to its name and the daemon delivers to its
	// inbox. A service names a protocol the *caller* speaks directly: a hint
	// in the registry, not something the daemon implements or checks.
	// /etc/services is the suggested vocabulary and cannot be more than
	// that — it is outdated and incomplete, and much of what gets
	// registered here is not in it.
	// See docs/03-records-service.md#how-to-call-it.
	Proto string `json:"protocol,omitempty"`

	Tags  []string `json:"tags,omitempty"`  // record classification, not message correlation
	Descr string   `json:"descr,omitempty"` // what ls and the MCP catalog show

	// Script is what `agent-bus run` serves an 👾 with: the command line it
	// runs per message, written by the runner each time it starts and shown
	// read-only, so a listing says what is behind the name. Informational: the
	// daemon runs nothing and routes on nothing here. On an agent alone
	// (docs/06-dedicated-runner.md#script-agents).
	Script string `json:"script,omitempty"`
	// Roles is an 👾's list of the roles it understands, for its Owner and
	// administrators to know what to assign. Informational: nothing is
	// validated against it (Plans/R1.0-Release/roles.md#roles-are-for-agents).
	Roles []string `json:"roles,omitempty"`
	Full  string   `json:"overflow,omitempty"` // ring or strict; strict if unset

	// TTL and Bound are the queue's, declared on the record like overflow:
	// how long anything in it is worth keeping, and how much of it there
	// may be. Both unset take the daemon's defaults. A message may ask for
	// less than TTL and never for more.
	// See docs/03-records-channel.md#the-two-channel-kinds.
	TTL   string `json:"ttl,omitempty"`
	Bound int    `json:"bound,omitempty"`

	Owner       string         `json:"owner"`
	Maintainers MaintainerList `json:"maintainers,omitempty"`
	// Status is active, down or retired; empty reads as active. A declared
	// state is listed and refuses a send in its own words
	// (Plans/R1.2/records.md#down-and-retired).
	Status string    `json:"status,omitempty"`
	At     time.Time `json:"at"`
	// Created is when the record was first stored; At is when it last was.
	// Both are the system's, never a caller's.
	Created time.Time `json:"created_at,omitzero"`

	// Allow is the record ACL: who may see and use this. It is a field on
	// the record, not something inside Config, because the daemon enforces
	// it and will not read a private configuration. `*` means anyone who
	// can authenticate; empty means only record authority and the record's
	// own agent. `@owner` means the direct Owner and the Owner's agents; it is
	// resolved at use time rather than stored as a group.
	// See docs/02-access.md#acl.
	Allow       []string   `json:"allow,omitempty"`
	ParsedAllow *ParsedACL `json:"-"` // derived; immutable, rebuilt on writes and restore

	// Subs is the Deliver-To list: on a 📣, every recipient of a copy of each
	// publication; on an 👾 or 📮, its one forwarding slot. It is a field of
	// the record, not of a connection, so it survives a restart, and a
	// recipient that is down keeps its backlog in its own inbox. Written by
	// the record's managers in a settings edit; a recipient may take itself
	// off with Subscribe. See docs/04-messaging.md#deliver-to.
	Subs []string `json:"subs,omitempty"`

	// Config is what an agent template was configured with. It is opaque:
	// the bus checks that it is JSON and never reads inside — no server,
	// user, mailbox or credential is looked for. It leaves the daemon for
	// one caller only, the record it belongs to; every other answer
	// carries ConfigSHA in its place.
	// See docs/03-records-agent.md#configuring-a-template.
	Config json.RawMessage `json:"config,omitempty"`

	// ConfigSHA is what a query gets instead: enough to see that a record
	// is configured, that a write landed, and that two are the same, without
	// handing the configuration to anyone.
	ConfigSHA string `json:"config_sha,omitempty"`

	// Secret is a private value of an 👾, 📡 or 👥: an env file, checked for
	// basic syntax and stored as written (docs/constitution.md#-private-values).
	// Unlike Config it exists to be read back — by the record's Owner and
	// Maintainers, and an Agent its own, never through its allow list. Every
	// answer that is not that read carries SecretSHA in its place.
	// See docs/03-records-service.md#secrets.
	Secret string `json:"secret,omitempty"`

	// SecretSHA is what every other answer gets: enough to see that a
	// service has a credential, that a write landed, and that two hosts
	// hold the same one, without handing it out.
	SecretSHA string `json:"secret_sha,omitempty"`

	// Resource is a 📚 card's MCP descriptor, on that kind alone
	// (docs/03-records-resource.md#what-a-resource-is).
	Resource *Resource `json:"resource,omitempty"`

	// Live state, filled in on the way out of a query and never stored:
	// a registry record says a name exists, while these fields report what
	// the daemon observes now. A registration is only a
	// description — "there is a MySQL on host:port" registers fine and
	// nothing on this bus answers for it — so "is it in the registry?" and
	// "can I call it through the daemon?" are different questions.
	// See docs/05-discovery.md#what-a-listing-answers.
	CanManage   bool `json:"can_manage,omitempty"`
	CanTransfer bool `json:"can_transfer,omitempty"`
	// RouteAllowed says whether a one-slot deliver_to is usable now: its
	// destination is live and still lists this record. A configured route is
	// not always an allowed one (docs/constitution.md#-channels).
	RouteAllowed *bool `json:"route_allowed,omitempty"`
	Readers      *int  `json:"readers,omitempty"` // all outstanding reads, filtered and unfiltered together; nil means unobserved
	// Hosts are the machines that read it in the last two minutes, as they
	// stated themselves: a label for a pool, never an input to anything.
	// HostsCut says more than the bound read in that time.
	Hosts    []ReaderHost `json:"hosts,omitempty"`
	HostsCut bool         `json:"hosts_cut,omitempty"`
	Queued   int          `json:"queued,omitempty"` // messages waiting in it
	In       int          `json:"in,omitempty"`     // accepted for it since the daemon started
	Out      int          `json:"out,omitempty"`    // handed to a reader of it since then
	// Loss, per inbox rather than per daemon: a total tells an operator that
	// something is losing work, and not which name to go and look at.
	Dropped int `json:"dropped,omitempty"` // lost to its overflow, or skipped while off, since then
	Expired int `json:"expired,omitempty"` // outlived their TTL in it since then
	// How long the message at the head of its queue has been waiting. A
	// backlog nobody reads is what an incident looks like, and a count alone
	// cannot say whether that queue is busy or stalled.
	Oldest string `json:"oldest,omitempty"`
	// AtBound says the queue is at the limit it is allowed, so the next
	// message is refused or something is lost. The daemon answers it because
	// a record that declares no bound takes the daemon's, and a reader has
	// no way to know what that is.
	AtBound bool `json:"at_bound,omitempty"`
	// LastUsed is when the name's credential last authenticated a call:
	// what tells a session someone is in from one left behind. Nil when the
	// name holds no credential or it has never been used.
	LastUsed *time.Time `json:"last_used,omitempty"`
}

// AccountMapping says which bus principal one local OS account's private
// socket authenticates as. It is configuration, never a credential: the
// socket's ownership is the credential. See docs/07-setup.md#local-users.
type AccountMapping struct {
	Account   string `json:"account"`
	Principal string `json:"principal"`
}

// AccountMappings is the administrative view of the durable map. A change is
// persisted immediately but listeners belong to the supervisor, so the view
// says when a full daemon restart is still needed to apply it.
type AccountMappings struct {
	Mappings        []AccountMapping `json:"mappings"`
	RestartRequired bool             `json:"restart_required"`
}

// Public is what a record looks like to anyone but the record's own agent: the
// configuration replaced by a digest of it. Every answer that carries a
// record goes through here — a listing, a lookup, a registration and the
// answer to configuring one — because leaving it out has already been the
// same omission twice.
//
// The digest is what makes a query useful without exposing anything
// (ConfigSHA says what it answers).
//
// It is over the bytes AS STORED, which the bus has already compacted, so
// reformatting a configuration file does not look like changing it — and
// `sha256sum cfg.json` will not match one that has whitespace in it. Being a
// digest of the bytes, a SHORT, GUESSABLE configuration is recoverable by
// trying candidates; the answer to that is sealing, not a longer hash.
// See docs/03-records-agent.md#configuring-a-template.
func (r Record) Public() Record {
	r.Tags = append([]string(nil), r.Tags...)
	r.ParsedAllow = nil
	if len(r.Config) > 0 {
		sum := sha256.Sum256(r.Config)
		r.ConfigSHA = hex.EncodeToString(sum[:])
		r.Config = nil
	}
	// The secret leaves by its own read and by nothing else. Redacting here
	// is what makes every listing, lookup and page safe by construction
	// rather than by each of them remembering.
	// See docs/03-records-service.md#secrets.
	if len(r.Secret) > 0 {
		sum := sha256.Sum256([]byte(r.Secret))
		r.SecretSHA = hex.EncodeToString(sum[:])
		r.Secret = ""
	}
	return r
}

// Receipt values. A closed set: anything else is not a receipt.
// See docs/04-messaging.md#receipts.
const (
	ReceiptAck  = "ack"
	ReceiptDone = "done"
)

// Ask values. A closed set, like receipts: an agent decides what it is
// asked by this field alone. See docs/constitution.md#agent-self-description.
const (
	AskStatus     = "status"
	AskHelp       = "help"
	AskMCP        = "mcp"
	AskHelpConfig = "help-config"
	AskHelpSecret = "help-secret"
	AskHelpJSON   = "help-json"
	AskImage      = "image" // the agent's picture, in base64 (Plans/R1.2/agent-images.md#how-the-web-gets-it)
)

// What a full queue does, declared per record, inboxes included.
// See docs/04-messaging.md#overflow.
const (
	OverflowStrict = "strict" // refuse the send, and say so
	OverflowRing   = "ring"   // drop the oldest to make room
)

// Record kinds: a closed set, so the daemon answers what a record is rather
// than a reader inferring it. A queue and a pub/sub topic are kinds of their
// own, which is why no separate mode is stored.
// See docs/03-records.md#record-kinds.
const (
	KindUser    = "user"    // the queue a person reads
	KindAgent   = "agent"   // the queue an agent reads
	KindQueue   = "queue"   // a queue created to be shared
	KindPubSub  = "pubsub"  // copied to every recipient on its Deliver-To list, keeps nothing
	KindService = "service" // something external, not on this bus
	// KindResource is a card for data an MCP client may read: information, not
	// a service and not an Agent. It has no queue
	// (docs/03-records-resource.md#what-a-resource-is).
	KindResource = "resource"
	// KindGroup is a named list of actors, whose allow list is its
	// membership (docs/constitution.md#-group). It has no queue.
	KindGroup = "group"
)

// Kinds is the whole set, in the order an error message should name them.
var Kinds = []string{KindUser, KindAgent, KindQueue, KindPubSub, KindService, KindGroup, KindResource}

// ValidKind reports whether the daemon knows this kind. An empty kind is not
// one: a caller that states nothing is given the default before it gets here.
func ValidKind(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// KindNames lists the set for a refusal, so a caller is told what it may say.
func KindNames() string { return strings.Join(Kinds, ", ") }

// Resource is the MCP descriptor a 📚 card carries, named as the latest MCP
// specification names it, so the face passes it on one to one
// (docs/constitution.md#external-protocols). With Template set, URI is an
// RFC 6570 template and the face lists it as uriTemplate. Source is who
// answers a read: an Agent, or a Service of protocol mcp; an https:// card
// may name none, and the face fetches it itself.
type Resource struct {
	URI         string          `json:"uri"`
	Template    bool            `json:"template,omitempty"`
	Name        string          `json:"name,omitempty"` // the MCP name; the record's name when empty
	Title       string          `json:"title,omitempty"`
	MimeType    string          `json:"mimeType,omitempty"`
	Size        int64           `json:"size,omitempty"`
	Icons       json.RawMessage `json:"icons,omitempty"`
	Annotations json.RawMessage `json:"annotations,omitempty"`
	Source      string          `json:"source,omitempty"`
}

// ReaderHost is one machine that read a name's inbox, and when it last did.
type ReaderHost struct {
	Name     string    `json:"name"`
	LastRead time.Time `json:"last_read"`
}

// ScheduleStamp names the schedule a message fired from: its id, its creator,
// the slot it fired for, how late it fired and how many slots it passed over.
type ScheduleStamp struct {
	ID     string    `json:"id"`
	By     string    `json:"by"`
	Slot   time.Time `json:"slot"`
	LateBy string    `json:"late_by,omitempty"`
	Missed int       `json:"missed,omitempty"`
}
