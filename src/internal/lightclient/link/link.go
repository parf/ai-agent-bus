// Package link is the protocol between a session's connector and the user's
// backend, over the backend's private Unix socket.
//
// Everything travels in frames, and a frame in pieces of at most MaxPiece
// bytes, the last one marked. The pieces of one frame are never interleaved
// with anything else in that direction, so a reader may pass them on as they
// come or collect them, and holds no more than one piece unless it chooses to.
//
//	connector                          backend
//	Attach (token, name, bus)    ->
//	                             <-    Attached, or Refused and the end
//	State ...                    ->    what the last backend left here
//	Restored                     ->
//	Message                      ->    one JSON-RPC message, without its newline
//	                             <-    Answer, Message: the answer to one request
//	                             <-    Message alone: a whole notification, in one piece
//	                             <-    Deliver, State ..., Message: one delivery
//	Confirm                      ->    written to the runtime, state kept
//	                             <-    State: a change outside a delivery
//	                             <-    Stopping: a planned stop
//	Quiet                        ->    no more messages, except to cancel a request
//	                             <-    Bye: everything in hand is finished
//	Detach                       ->    the runtime is gone
//
// Every inbox message comes as a delivery, and every answer after an Answer,
// so a connector knows what a message is, whose request it ends and how long
// it is before its first byte, without reading JSON.
package link

import (
	"encoding/json"
	"fmt"
)

// Level is this build's protocol level. Attach, Attached and Refused, and the
// piece header, keep their form in every level: they are how two levels tell
// each other apart.
const Level = 1

const (
	// MaxPiece bounds one piece, and so what a reader must hold.
	MaxPiece = 32 << 10
	// MaxMessage bounds one collected JSON-RPC message. The daemon's own
	// request cap is 1 MiB; JSON escapes and resources may take several.
	MaxMessage = 16 << 20
)

// Handed says whether a runtime's launcher hands it its messages: all but Claude,
// which reads them from its channel. Then a delivery's message is the body of the
// launcher's /deliver and not JSON-RPC.
func Handed(runtime string) bool { return runtime != "" && runtime != "claude" }

// Type is what a frame is.
type Type uint8

const (
	TypeAttach   Type = 1  // connector: Attach
	TypeAttached Type = 2  // backend: Attached
	TypeRefused  Type = 3  // backend: Refused; the connection ends after it
	TypeState    Type = 4  // both: one Change
	TypeRestored Type = 5  // connector: the state is complete
	TypeMessage  Type = 6  // both: one JSON-RPC message
	TypeDeliver  Type = 7  // backend: Deliver; its State frames and its Message follow at once
	TypeConfirm  Type = 8  // connector: Confirm
	TypeStopping Type = 9  // backend: no new inbox message; send Quiet, then keep reading until Bye
	TypeQuiet    Type = 10 // connector: every message it sent is before this, except to cancel a request
	TypeBye      Type = 11 // backend: all in hand is done; attach to the next backend
	TypeDetach   Type = 12 // connector: the runtime is gone
	TypeAnswer   Type = 13 // backend: Answer; its Message follows at once
)

var names = map[Type]string{
	TypeAttach: "attach", TypeAttached: "attached", TypeRefused: "refused", TypeState: "state",
	TypeRestored: "restored", TypeMessage: "message", TypeDeliver: "deliver", TypeConfirm: "confirm",
	TypeStopping: "stopping", TypeQuiet: "quiet", TypeBye: "bye", TypeDetach: "detach", TypeAnswer: "answer",
}

func (t Type) String() string {
	if n := names[t]; n != "" {
		return n
	}
	return fmt.Sprintf("type %d", uint8(t))
}

// long says whether a frame of this type may take more than one piece.
func (t Type) long() bool { return t == TypeState || t == TypeMessage }

// Secret is a credential in memory. Printing, logging or marshalling it shows
// that there is one, never what it is.
type Secret struct{ value *string } // a pointer: fmt can't call Format on a value it reaches through an unexported field

func NewSecret(value string) Secret { return Secret{&value} }

// Reveal is the credential itself.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

const hidden = "[hidden]"

func (s Secret) String() string               { return hidden }
func (s Secret) Format(f fmt.State, _ rune)   { _, _ = f.Write([]byte(hidden)) }
func (s Secret) MarshalJSON() ([]byte, error) { return json.Marshal(hidden) }

// Attach is a session presenting itself: its own name and token, and the bus
// that can say whose token it is. Nothing in it is believed before that bus
// has answered. Directories belong to the session, never to the backend.
type Attach struct {
	Level       int
	Name        string
	Token       Secret
	Addr        string // the session's own bus, never empty
	Fingerprint string // the TLS pin of that bus
	Route       Secret // an egress.Route's text: the session's proxies and certificates; empty from an older launcher
	Dir         string // the session's working directory
	BigfileDir  string
	Runtime     string // claude
	Attachment  string // random, made by a connector when it starts and shown at every attach: a message in hand goes back to it alone
	SessionID   string // the one the launcher bound the name to
	RuntimeID   string // the runtime's own now; another one after /clear, and in a fork
	Description string
	TabLabel    string
	ControlAddr string // the launcher's control endpoint, for rename, label and reset
	Control     Secret
	ResetProof  Secret // tells the launcher which session asks for a reset; empty from an older launcher
	// TakeOver replaces an attachment of the same name. Without it a second
	// one is refused.
	TakeOver bool
	// SwitchesAccount says that the launcher can start the session over on
	// another account.
	SwitchesAccount bool
}

type attachWire struct {
	Level           int    `json:"level"`
	Name            string `json:"name"`
	Token           string `json:"token"`
	Addr            string `json:"addr,omitempty"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	Route           string `json:"route,omitempty"`
	Dir             string `json:"dir,omitempty"`
	BigfileDir      string `json:"bigfile_dir,omitempty"`
	Runtime         string `json:"runtime,omitempty"`
	Attachment      string `json:"attachment"`
	SessionID       string `json:"session_id,omitempty"`
	RuntimeID       string `json:"runtime_id,omitempty"`
	Description     string `json:"description,omitempty"`
	TabLabel        string `json:"tab_label,omitempty"`
	ControlAddr     string `json:"control_addr,omitempty"`
	Control         string `json:"control_token,omitempty"`
	ResetProof      string `json:"reset_proof,omitempty"`
	TakeOver        bool   `json:"take_over,omitempty"`
	SwitchesAccount bool   `json:"switches_account,omitempty"`
}

// Attached accepts a session.
type Attached struct {
	Level   int    `json:"level"`
	Version string `json:"version"` // the backend's release
}

// Code says why a session was refused or detached.
type Code string

const (
	CodeLevel      Code = "level"       // the two sides speak different levels; Text says what to restart
	CodeProof      Code = "proof"       // the session's bus does not say this token is this name
	CodeBus        Code = "bus"         // the session's bus did not answer; try again
	CodeInUse      Code = "in_use"      // the name is attached already; try again, or take over
	CodeForked     Code = "forked"      // a fork beside its parent: the launcher has made it a name of its own; attach as that
	CodeForkFailed Code = "fork_failed" // a fork beside its parent whose launcher made it no name: this attach cannot succeed
	CodeReplaced   Code = "replaced"    // another connector took this name over; do not attach again
	CodeStopping   Code = "stopping"    // this backend is leaving; attach to the next one
	CodeFault      Code = "fault"       // this session broke the protocol or failed; attach again
)

// Retry says whether attaching again, unchanged, may succeed.
func (c Code) Retry() bool {
	return c == CodeBus || c == CodeInUse || c == CodeStopping || c == CodeFault
}

// Refused ends a connection. Text is for a person and holds no credential.
type Refused struct {
	Code Code   `json:"code"`
	Text string `json:"text"`
}

// LevelRefusal is the answer to a connector of another level.
func LevelRefusal(theirs int) Refused {
	text := fmt.Sprintf("this session's connector speaks level %d and the backend level %d: ", theirs, Level)
	if theirs < Level {
		return Refused{CodeLevel, text + "restart this session"}
	}
	return Refused{CodeLevel, text + "the running backend is older; close the sessions that use it, or stop it, and it starts again by itself"}
}

// Deliver opens one delivery: its state changes and its message follow with
// nothing between them. The connector keeps the changes only when the whole
// message is written to the runtime, and only then confirms Seq.
type Deliver struct {
	Seq  uint64 `json:"seq"`  // from 1
	Size int    `json:"size"` // of the message, exactly
}

// Answer opens the answer to one request. With a Seq the connector confirms it
// once the whole message is written to the runtime, as it does a delivery.
type Answer struct {
	ID   json.RawMessage `json:"id"`            // the request's, as the connector sent it
	Size int             `json:"size"`          // of the message, exactly
	Seq  uint64          `json:"seq,omitempty"` // from the same count as Deliver's
}

type Confirm struct {
	Seq uint64 `json:"seq"`
}
