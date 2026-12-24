package ports

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Upstream holds the daemon's outbound connections to its upstream mounts
// (Plans/R1.0-Release/federation.md#the-mount-record). Core decides which
// mounts exist and are usable; the upstream only connects to those, to each
// one's own address, and to nothing else. Each fetch of a held mount's remote
// listing, and each answer its user receives there under the mount's tag,
// reaches core through the functions the daemon assembles the upstream with
// (core's MountListed and MountAnswered), from the upstream's own goroutine
// and never from inside Hold or Forward.
type Upstream interface {
	// Hold replaces the set of mounts to keep connected: a new or changed
	// mount is dialled, and one no longer in the set is closed and stays
	// closed. It returns at once and never calls back into core, which calls
	// it holding its lock.
	Hold([]Mount)
	// State is a held mount's connection, by prefix; offline for any other.
	State(prefix string) MountState
	// Forward sends one message to a held mount's remote as the mount's
	// user, marked as relayed, and returns once the remote accepted it,
	// refused it, or ctx ended. A mount that is not held, or whose connection
	// is down, fails at once and sends nothing. accepted is called with the
	// remote's id for the message before any answer to it is handed on
	// (Options.Answered of the adapter), so an answer never arrives ahead of
	// its question; an error from accepted is Forward's. Any other error
	// wraps ErrNotSent, ErrRefused or ErrOutcomeUnknown, in this daemon's
	// words, never the remote's. Never called holding core's lock.
	Forward(ctx context.Context, m Mount, out Outbound, accepted func(id string) error) error
	// KV does one key-value operation on a held mount's remote record, and
	// Lock one lock operation, as the mount's user, through the remote's
	// own client routes: one round trip each, bounded by ctx and the probe
	// timeout, never sent again. They fail as Forward does: at once, sending
	// nothing, for a mount not held or down, and otherwise with ErrNotSent,
	// a Refusal or ErrOutcomeUnknown. Never called holding core's lock.
	KV(ctx context.Context, m Mount, op KVOp) (KVReply, error)
	Lock(ctx context.Context, m Mount, op LockOp) error
}

// KVOp is one key-value operation on a remote record, as the remote's
// key-value routes take it: Op is one of the KVOp constants, Record the
// remote name, and the rest the operation's own arguments (Ops the JSON
// operations, as written).
type KVOp struct {
	Op, Record, Name, How string
	Kind                  KVKind
	Value                 KVValue
	N                     int64
	Ops                   json.RawMessage
}

// The key-value operations a mount carries.
const (
	KVOpGet    = "get"
	KVOpSet    = "set"
	KVOpDelete = "delete"
	KVOpInc    = "inc"
	KVOpJSON   = "json"
	KVOpList   = "list"
)

// KVReply is what the remote answered a key-value operation: the value a
// get or an inc read, whether a delete found its name, a JSON operation's
// results as written, and a listing's names by kind.
type KVReply struct {
	Value   KVValue
	Deleted bool
	Results json.RawMessage
	List    map[KVKind][]KVEntry
}

// LockOp is one lock operation on a remote record as the mount's user: Op
// is one of the LockOp constants. A take never waits on the remote.
type LockOp struct {
	Op, Record, Name string
	TTL              time.Duration
}

// The lock operations a mount carries: never a forced release.
const (
	LockOpTake    = "take"
	LockOpExtend  = "extend"
	LockOpRelease = "release"
)

// Refusal is a remote's own refusal of an operation a mount carried: its
// status and kind, and never its words. It is ErrRefused.
type Refusal struct {
	Status int
	Kind   string
}

func (Refusal) Error() string { return ErrRefused.Error() }
func (Refusal) Unwrap() error { return ErrRefused }

// A forward that fails says which of three it was, so a caller knows whether
// to send again: nothing left this daemon, the remote refused it, or the
// remote may have taken it.
var (
	ErrNotSent        = errors.New("nothing was sent")
	ErrRefused        = errors.New("the remote refused it")
	ErrOutcomeUnknown = errors.New("the outcome is unknown: the remote may have taken it")
)

// Outbound is one message forwarded through a mount: the remote name it goes
// to, its body or ask, its topic, its ttl as the caller wrote it, and how
// long the remote has to answer, 0 for a message that waits for nothing.
// Reply is the topic its answer comes back under, to the mount's user with
// the mount's tag: a nonce core makes for each message that waits for an
// answer, "" for one that waits for nothing. The remote hears the mount's
// user as its sender, and nothing else of the local caller: no local name,
// id or tag.
type Outbound struct {
	To, Body, Topic, Ask, TTL, Reply string
	Wait                             time.Duration
}

// Answer is one message the mount's user received on the remote under the
// mount's own tag: its topic, the remote id it names (re), its body, its
// receipt and whether it carries an ask. Core decides whether it answers
// anything this bus forwarded; nothing else of it is read.
type Answer struct {
	Topic, Re, Body, Receipt string
	Ask                      bool
}

// Mount is one usable mount: its prefix, the remote's https:// address, the
// pinned fingerprint or "" for the system's roots, and the remote user's
// token, which goes nowhere but the remote. Gen is the mount record's own
// ID, never handed out again, so a mount deleted and created anew is another
// mount and a listing fetched for the old one is not the new one's. Inc is
// core's count of the mount's incarnations: it changes whenever anything
// else held for the prefix does, so a connection retired and dialled again
// is never taken for the one before. MaxBytes caps one listing's body; 0 is
// the upstream's default.
type Mount struct {
	Prefix, Addr, Pin, Token string
	Gen                      uint32
	Inc                      uint64
	MaxBytes                 int
}

// MountState is whether a mount's connection is up.
type MountState string

const (
	MountOnline  MountState = "online"
	MountOffline MountState = "offline"
)

// Listed is one record of a mount's remote listing, as the mount's user may
// see it: its remote name, kind, description and reader count. It is the
// remote's word; core decides what of it is shown, and under which name.
type Listed struct {
	Name, Kind, Descr string
	Readers           int
}
