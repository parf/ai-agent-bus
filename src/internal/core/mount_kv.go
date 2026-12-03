package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/parf/ai-agent-bus/internal/ports"
)

// A mounted record's key-value store is its remote's: checked here, done
// there (Plans/R1.0-Release/federation.md#one-way-first). The same gate
// decides who may, the record's Owner and the Maintainers that Owner sets;
// the operation then goes to the remote record as the mount's user, and
// nothing of it is ever kept in this daemon's store.

// mountOp is one key-value or lock operation on its way through a mount:
// the upstream, the mount as held, and the remote record's name. It holds a
// slot of the mount's max_calls until endOp.
type mountOp struct {
	up     ports.Upstream
	m      ports.Mount
	prefix string
	remote string
}

// mountedOp routes one operation on the mounted record name and takes its
// slot. Caller holds b.mu.
func (b *Bus) mountedOp(name string) (*mountOp, error) {
	m, set, remote, err := b.mountRoute(name)
	if err != nil {
		return nil, err
	}
	if err := b.slot(m.Prefix, set); err != nil {
		return nil, err
	}
	return &mountOp{up: b.upstream, m: m, prefix: m.Prefix, remote: remote}, nil
}

// endOp gives an operation's slot back.
func (b *Bus) endOp(op *mountOp) {
	b.mu.Lock()
	b.unslot(op.prefix)
	b.unlock()
}

// kvRemote does one key-value operation on the remote record, outside b.mu,
// and gives the slot back. What the remote answered is said in this
// daemon's words: a refusal that is the operation's own answer, an absent
// name or a held one or a value it will not take, is that answer here, with
// its own status and kind; any other refusal, its user's authority there
// included, is the mount's (kvMounted).
func (b *Bus) kvRemote(op *mountOp, kv ports.KVOp) (ports.KVReply, error) {
	defer b.endOp(op)
	kv.Record = op.remote
	got, err := op.up.KV(context.Background(), op.m, kv)
	if err != nil {
		return ports.KVReply{}, kvMounted(op.prefix, err)
	}
	return got, nil
}

// kvMounted is a remote's failure of a key-value operation as this daemon
// answers it.
func kvMounted(prefix string, err error) error {
	var no ports.Refusal
	if errors.As(err, &no) {
		switch {
		case no.Status == http.StatusNotFound && no.Kind == "not_found":
			return fmt.Errorf("%w: mount %s's remote has no such value, or no such record", ErrKVAbsent, prefix)
		case no.Status == http.StatusPreconditionFailed && no.Kind == "name-taken":
			return fmt.Errorf("%w: on mount %s's remote", ErrKVPresent, prefix)
		case no.Status == http.StatusBadRequest && no.Kind == "malformed":
			return fmt.Errorf("%w: mount %s's remote does not take it", ErrKVValue, prefix)
		case no.Status == http.StatusRequestEntityTooLarge && no.Kind == "malformed":
			return fmt.Errorf("%w: on mount %s's remote", ErrKVLimit, prefix)
		}
	}
	return mountFailed(prefix, err)
}

// mountFailed is any other failure of an operation through a mount: the
// mount's own refusal, upstream, saying whether anything was sent.
func mountFailed(prefix string, err error) error {
	if errors.Is(err, ErrUpstream) {
		return err
	}
	return fmt.Errorf("%w: mount %s: %w", ErrUpstream, prefix, err)
}

// kvRemoteValue is a JSON value read from a remote, as this store would
// answer it: an object, in canonical form. Anything else is unknown.
func kvRemoteValue(prefix string, kind ports.KVKind, v ports.KVValue) (ports.KVValue, error) {
	if kind != ports.KVJSON {
		return v, nil
	}
	doc, err := kvObject(v.Bytes)
	if err == nil {
		v.Bytes, err = kvEncode(doc)
	}
	if err != nil {
		return ports.KVValue{}, unknown(prefix, "the remote's value is not a JSON object")
	}
	return v, nil
}

// kvRemoteResults are a JSON operation's results as the remote wrote them,
// one for each operation sent. Anything else is unknown.
func kvRemoteResults(prefix string, raw json.RawMessage, ops int) ([]KVResult, error) {
	var results []KVResult
	if json.Unmarshal(raw, &results) != nil || len(results) != ops {
		return nil, unknown(prefix, "the remote's results are not one for each operation")
	}
	return results, nil
}
