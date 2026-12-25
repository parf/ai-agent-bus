// Package mcp is the Model Context Protocol as far as one Claude session uses
// it: the handshake, tools, resources and cancellation. A Server belongs to one
// session and is given everything it may reach; the package keeps nothing in
// common between two of them, reads no environment and knows no bus.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"

	"github.com/parf/ai-agent-bus/internal/version"
)

// versions are what a runtime may ask for, the newest first: it is the answer
// to any other. A later one is left out on purpose. Claude drops the channel,
// and so every pushed message, of a server that agrees to 2026-07-28.
var versions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

// Latest is the newest version this package speaks, and Speaks says whether it
// speaks v.
var Latest = versions[0]

func Speaks(v string) bool { return slices.Contains(versions, v) }

// Tool is one tool's handler. Its text and schema are the catalogue's, found by
// its name. An error is told to the model as ErrorText says it.
type Tool struct {
	Name string
	Call func(context.Context, Args) (Result, error)
}

// Resources answers the resource methods. An *Error reaches the runtime as it is.
type Resources interface {
	List(context.Context) ([]any, error)
	Templates(context.Context) ([]any, error)
	Read(ctx context.Context, uri string) (any, error)
}

type Options struct {
	Name      string // the session's own bus name
	TabLabel  string // the recommended one, or empty
	Handed    bool   // the launcher hands messages on: no channel, and none is announced
	Tools     []Tool
	Resources Resources // nil: the session is offered none
	// Refuse says why no tool may be used now, or nothing. It may be nil.
	Refuse func() string
	Log    func(format string, args ...any) // may be nil
}

type Server struct {
	o       Options
	tools   map[string]Tool
	listing json.RawMessage
	hello   map[string]any

	mu    sync.Mutex
	calls map[string]*call
	ended []string // ids cancelled before their request was seen
}

type call struct{ cancel context.CancelFunc }

// earlyMost bounds the cancelled ids a server remembers, and the length of one.
const earlyMost, idMost = 64, 256

func New(o Options) (*Server, error) {
	s := &Server{o: o, tools: map[string]Tool{}, calls: map[string]*call{}}
	if s.o.Log == nil {
		s.o.Log = func(string, ...any) {}
	}
	for _, t := range o.Tools {
		if _, twice := s.tools[t.Name]; twice || t.Call == nil || !slices.Contains(Names(), t.Name) {
			return nil, fmt.Errorf("%s: not a tool of the catalogue, given twice, or without a handler", t.Name)
		}
		s.tools[t.Name] = t
	}
	offered := []json.RawMessage{}
	for _, t := range catalogue.tools {
		if _, ok := s.tools[t.name]; ok {
			offered = append(offered, t.raw)
		}
	}
	s.listing = encode(map[string]any{"tools": offered})
	capabilities := map[string]any{"tools": struct{}{}}
	if !o.Handed {
		// Without this Claude refuses the connection of a channel, not only its messages.
		capabilities["experimental"] = map[string]any{"claude/channel": struct{}{}}
	}
	if o.Resources != nil {
		capabilities["resources"] = struct{}{}
	}
	s.hello = map[string]any{"capabilities": capabilities, "instructions": instructions(o.Name, o.TabLabel, !o.Handed),
		"serverInfo": map[string]string{"name": "agent-bus", "version": version.String}}
	return s, nil
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method json.RawMessage `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Respond answers one message, or returns nil for one that gets no answer: a
// notification, or a request that was cancelled. Requests may come at the same
// time. The handshake and notifications wait for nothing.
func (s *Server) Respond(ctx context.Context, line []byte) []byte {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		if json.Valid(line) {
			return refused(nil, &Error{Code: InvalidRequest, Message: "Invalid Request"})
		}
		return refused(nil, &Error{Code: ParseError, Message: "Parse error"})
	}
	id := m.ID
	if string(id) == "null" {
		id = nil
	}
	if m.Method == nil { // an answer to something: this server asks nothing
		return nil
	}
	var method string
	if json.Unmarshal(m.Method, &method) != nil {
		return refused(id, &Error{Code: InvalidRequest, Message: "Invalid Request"})
	}
	if id == nil {
		if method == "notifications/cancelled" {
			s.cancelled(m.Params)
		}
		return nil
	}
	ctx, end, ok := s.begin(ctx, key(id))
	defer end()
	if !ok {
		return nil
	}
	result, err := s.handle(ctx, method, m.Params)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			e = &Error{Code: InternalError, Message: err.Error()}
		}
		return refused(id, e)
	}
	return encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

// Notice makes a text into a notification the session sees, or nil when it sees none.
func (s *Server) Notice(text string) []byte {
	if s.o.Handed {
		return nil
	}
	return encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/claude/channel",
		"params": map[string]any{"content": "agent-bus: " + text, "meta": map[string]string{"from": "agent-bus"}}})
}

// key is one spelling of an id, the one a cancellation names too.
func key(id json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, id) != nil {
		return ""
	}
	return b.String()
}

// begin notes a request, so that it can be cancelled. ok is false for one that
// was cancelled already: a caller may take up a request after its cancellation,
// and it must do nothing then.
func (s *Server) begin(parent context.Context, id string) (ctx context.Context, end func(), ok bool) {
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.Index(s.ended, id); i >= 0 {
		s.ended = slices.Delete(s.ended, i, i+1)
		return ctx, cancel, false
	}
	c := &call{cancel}
	s.calls[id] = c
	return ctx, func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.calls[id] == c {
			delete(s.calls, id)
		}
	}, ctx.Err() == nil
}

func (s *Server) cancelled(params json.RawMessage) {
	var p struct {
		ID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.ID) == 0 {
		return
	}
	id := key(p.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.calls[id]; c != nil {
		c.cancel()
	} else if len(id) <= idMost {
		if len(s.ended) == earlyMost {
			s.ended = slices.Delete(s.ended, 0, 1)
		}
		s.ended = append(s.ended, id)
	}
}

func (s *Server) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		if !Speaks(p.Version) {
			p.Version = Latest
		}
		hello := map[string]any{"protocolVersion": p.Version}
		for k, v := range s.hello {
			hello[k] = v
		}
		return hello, nil
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return s.listing, nil
	case "tools/call":
		var p struct {
			Name *string          `json:"name"`
			Args *json.RawMessage `json:"arguments"`
		}
		args := Args{}
		if json.Unmarshal(params, &p) != nil || p.Name == nil ||
			p.Args != nil && (json.Unmarshal(*p.Args, &args) != nil || args == nil) {
			return nil, &Error{Code: InvalidParams, Message: "Invalid tools/call request: it needs a name, and its arguments are an object"}
		}
		return s.call(ctx, *p.Name, args), nil
	}
	if s.o.Resources == nil {
		return nil, &Error{Code: MethodNotFound, Message: "Method not found"}
	}
	return s.resource(ctx, method, params)
}

// resource answers one resource method. A fault in it is this request's answer,
// and ends nothing else.
func (s *Server) resource(ctx context.Context, method string, params json.RawMessage) (_ any, err error) {
	defer func() {
		if fault := recover(); fault != nil {
			s.fault(method, fault)
			err = &Error{Code: InternalError, Message: method + " failed inside the client"}
		}
	}()
	switch method {
	case "resources/list":
		list, err := s.o.Resources.List(ctx)
		return map[string]any{"resources": some(list)}, err
	case "resources/templates/list":
		list, err := s.o.Resources.Templates(ctx)
		return map[string]any{"resourceTemplates": some(list)}, err
	case "resources/read":
		var p struct {
			URI *string `json:"uri"`
		}
		if json.Unmarshal(params, &p) != nil || p.URI == nil {
			return nil, &Error{Code: InvalidParams, Message: "Invalid resources/read request: it needs a uri"}
		}
		return s.o.Resources.Read(ctx, *p.URI)
	}
	return nil, &Error{Code: MethodNotFound, Message: "Method not found"}
}

func some(list []any) []any {
	if list == nil {
		return []any{}
	}
	return list
}

// fault logs what a recovered panic was, and where. Its value may hold what a
// peer or the model wrote, so only its type is told.
func (s *Server) fault(in string, value any) {
	s.o.Log("fault in %s: %T\n%s", in, value, debug.Stack())
}

// call runs one tool. A fault in it is this call's answer, and ends nothing else.
func (s *Server) call(ctx context.Context, name string, args Args) (r Result) {
	defer func() {
		if fault := recover(); fault != nil {
			s.fault(name, fault)
			r = Fail("Error: " + name + " failed inside the client; its outcome is unknown, check before repeating")
		}
	}()
	if s.o.Refuse != nil {
		if why := s.o.Refuse(); why != "" {
			return Fail("Error: " + why)
		}
	}
	t, ok := s.tools[name]
	if !ok {
		return Fail("unknown tool " + name)
	}
	if ctx.Err() != nil {
		return Result{}
	}
	r, err := t.Call(ctx, args)
	if err != nil {
		return Fail(ErrorText(err))
	}
	return r
}

const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
)

// Error is a JSON-RPC one.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func refused(id json.RawMessage, e *Error) []byte {
	if id == nil {
		id = json.RawMessage("null")
	}
	return encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": e})
}

// encode writes one line of JSON as a runtime reads it, <, > and & as they are.
func encode(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return refused(nil, &Error{Code: InternalError, Message: "the answer could not be written: " + strings.ToValidUTF8(err.Error(), "?")})
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}
