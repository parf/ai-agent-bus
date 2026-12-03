package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/parf/ai-agent-bus/internal/ports"
)

// A mount carries key-value and lock operations on a mounted record to the
// remote's own client routes, as the mount's user: checked here, done there
// (Plans/R1.0-Release/federation.md#one-way-first). Nothing here is new to
// the remote: each is the route any client of it calls
// (docs/09-daemon-api.md#key-value, #locks).

// The remote's key-value and lock routes. A take is always the remote's
// try-lock: a mount never waits on the remote.
const (
	kvGetPath    = "/kv"
	kvSetPath    = "/kv/set"
	kvDeletePath = "/kv/delete"
	kvIncPath    = "/kv/inc"
	kvJSONPath   = "/kv/json"
	kvListPath   = "/kv/list"
	takePath     = "/try-lock"
	extendPath   = "/extend"
	releasePath  = "/release"
)

// maxKVAnswer bounds one key-value answer: a value at its limit, every byte
// escaped, with its envelope (internal/api's kvBody); maxLockAnswer bounds a
// lock's. A listing is bounded as the mount's listing is.
const (
	maxKVAnswer   = 6*(512<<10) + 64<<10
	maxLockAnswer = 64 << 10
)

// KV does one key-value operation on a held mount's remote record as its
// user (ports.Upstream). An answer that is not what the route answers is
// unknown: the remote may have done it.
func (u *Upstream) KV(ctx context.Context, m ports.Mount, op ports.KVOp) (ports.KVReply, error) {
	unknown := forwardFailure{failProtocol, ports.ErrOutcomeUnknown}
	switch op.Op {
	case ports.KVOpGet:
		q := url.Values{"record": {op.Record}, "name": {op.Name}, "kind": {string(op.Kind)}}
		raw, err := u.call(ctx, m, http.MethodGet, kvGetPath, q, nil, maxKVAnswer)
		if err != nil {
			return ports.KVReply{}, err
		}
		var got struct {
			Value       json.RawMessage `json:"value"`
			ValueBase64 *string         `json:"value_base64"`
		}
		if json.Unmarshal(raw, &got) != nil {
			return ports.KVReply{}, unknown
		}
		v, ok := kvValue(op.Kind, got.Value, got.ValueBase64)
		if !ok {
			return ports.KVReply{}, unknown
		}
		return ports.KVReply{Value: v}, nil
	case ports.KVOpSet:
		in := map[string]any{"record": op.Record, "kind": op.Kind, "name": op.Name, "how": op.How}
		switch {
		case op.Kind == ports.KVInt:
			in["value"] = json.RawMessage(strconv.FormatInt(op.Value.Int, 10))
		case op.Kind == ports.KVJSON:
			in["value"] = json.RawMessage(op.Value.Bytes)
		case utf8.Valid(op.Value.Bytes):
			in["value"] = string(op.Value.Bytes)
		default:
			in["value_base64"] = base64.StdEncoding.EncodeToString(op.Value.Bytes)
		}
		_, err := u.call(ctx, m, http.MethodPost, kvSetPath, nil, in, maxKVAnswer)
		return ports.KVReply{}, err
	case ports.KVOpDelete:
		in := map[string]any{"record": op.Record, "kind": op.Kind, "name": op.Name}
		raw, err := u.call(ctx, m, http.MethodPost, kvDeletePath, nil, in, maxKVAnswer)
		if err != nil {
			return ports.KVReply{}, err
		}
		var got struct {
			Deleted *bool `json:"deleted"`
		}
		if json.Unmarshal(raw, &got) != nil || got.Deleted == nil {
			return ports.KVReply{}, unknown
		}
		return ports.KVReply{Deleted: *got.Deleted}, nil
	case ports.KVOpInc:
		in := map[string]any{"record": op.Record, "name": op.Name, "n": op.N}
		raw, err := u.call(ctx, m, http.MethodPost, kvIncPath, nil, in, maxKVAnswer)
		if err != nil {
			return ports.KVReply{}, err
		}
		var got struct {
			Value json.RawMessage `json:"value"`
		}
		if json.Unmarshal(raw, &got) != nil {
			return ports.KVReply{}, unknown
		}
		v, ok := kvValue(ports.KVInt, got.Value, nil)
		if !ok {
			return ports.KVReply{}, unknown
		}
		return ports.KVReply{Value: v}, nil
	case ports.KVOpJSON:
		in := map[string]any{"record": op.Record, "name": op.Name, "ops": op.Ops}
		raw, err := u.call(ctx, m, http.MethodPost, kvJSONPath, nil, in, maxKVAnswer)
		if err != nil {
			return ports.KVReply{}, err
		}
		var got struct {
			Results json.RawMessage `json:"results"`
		}
		if json.Unmarshal(raw, &got) != nil || len(got.Results) == 0 {
			return ports.KVReply{}, unknown
		}
		return ports.KVReply{Results: got.Results}, nil
	case ports.KVOpList:
		limit := m.MaxBytes
		if limit <= 0 {
			limit = maxListing
		}
		raw, err := u.call(ctx, m, http.MethodGet, kvListPath, url.Values{"record": {op.Record}}, nil, limit)
		if err != nil {
			return ports.KVReply{}, err
		}
		list, ok := kvListing(raw)
		if !ok {
			return ports.KVReply{}, unknown
		}
		return ports.KVReply{List: list}, nil
	}
	return ports.KVReply{}, forwardFailure{failProtocol, ports.ErrNotSent}
}

// kvValue reads a value as the remote writes one of kind: an int as a
// number, a JSON value as the object itself, a string as a JSON string or,
// when its bytes are not UTF-8, as base64.
func kvValue(kind ports.KVKind, raw json.RawMessage, b64 *string) (ports.KVValue, bool) {
	if b64 != nil {
		b, err := base64.StdEncoding.DecodeString(*b64)
		return ports.KVValue{Bytes: b}, err == nil && kind == ports.KVString && len(raw) == 0
	}
	switch kind {
	case ports.KVInt:
		n, err := strconv.ParseInt(string(raw), 10, 64)
		return ports.KVValue{Int: n}, err == nil
	case ports.KVJSON:
		raw = bytes.TrimSpace(raw)
		return ports.KVValue{Bytes: raw}, len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
	}
	var text *string
	if json.Unmarshal(raw, &text) != nil || text == nil {
		return ports.KVValue{}, false
	}
	return ports.KVValue{Bytes: []byte(*text)}, true
}

// kvListing reads one record's listing: each kind's names, each with its
// size and preview, read as a value of that kind is.
func kvListing(raw []byte) (map[ports.KVKind][]ports.KVEntry, bool) {
	var got struct {
		Values map[ports.KVKind][]struct {
			Name          string          `json:"name"`
			Size          int             `json:"size"`
			Preview       json.RawMessage `json:"preview"`
			PreviewBase64 *string         `json:"preview_base64"`
		} `json:"values"`
	}
	if json.Unmarshal(raw, &got) != nil || got.Values == nil {
		return nil, false
	}
	out := map[ports.KVKind][]ports.KVEntry{}
	for kind, entries := range got.Values {
		if kind != ports.KVString && kind != ports.KVInt && kind != ports.KVJSON {
			return nil, false
		}
		list := make([]ports.KVEntry, 0, len(entries))
		for _, e := range entries {
			// A JSON value's preview is cut text, so it is read as a
			// string's is.
			as := kind
			if as == ports.KVJSON {
				as = ports.KVString
			}
			v, ok := kvValue(as, e.Preview, e.PreviewBase64)
			if !ok || e.Name == "" || e.Size < 0 {
				return nil, false
			}
			list = append(list, ports.KVEntry{Name: e.Name, Size: e.Size, Preview: v})
		}
		out[kind] = list
	}
	return out, true
}

// lockBody is a lock route's request.
type lockBody struct {
	Record string `json:"record"`
	Name   string `json:"name"`
	TTL    string `json:"ttl,omitempty"`
}

// Lock does one lock operation on a held mount's remote record as its user
// (ports.Upstream): a take that never waits, an extend or a release, and
// never a forced one. A 200 is the remote's yes; its body says nothing more.
func (u *Upstream) Lock(ctx context.Context, m ports.Mount, op ports.LockOp) error {
	in := lockBody{Record: op.Record, Name: op.Name}
	var path string
	switch op.Op {
	case ports.LockOpTake:
		path, in.TTL = takePath, op.TTL.String()
	case ports.LockOpExtend:
		path, in.TTL = extendPath, op.TTL.String()
	case ports.LockOpRelease:
		path = releasePath
	default:
		return forwardFailure{failProtocol, ports.ErrNotSent}
	}
	_, err := u.call(ctx, m, http.MethodPost, path, nil, in, maxLockAnswer)
	return err
}
