// Package stores is what one session may do with a record's locks, key-value
// store, schedules and bigfiles, and the resource cards it may read. All of it
// goes through the one client it is given, and the files it touches are fenced
// into the one directory it is given.
package stores

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
)

const (
	lockWait = "30s" // ab_lock's default, as its schema says
	kvKind   = "string"
)

type session struct {
	bus     *busclient.Client
	leaving <-chan struct{} // closed when the session begins to leave its name
	dir     string          // where bigfiles may be read and written, or empty
}

type handler = func(context.Context, mcp.Args) (mcp.Result, error)

// Tools are one session's: every call is made by bus, as the name it proves.
// bigfiles is the session's allowed directory; without one no file is touched. leaving is
// closed when the session begins to leave that name.
func Tools(bus *busclient.Client, bigfiles string, leaving <-chan struct{}) []mcp.Tool {
	s := &session{bus, leaving, bigfiles}
	return []mcp.Tool{
		{Name: "ab_lock", Call: s.lock},
		{Name: "ab_lock_release", Call: caught(s.release)},
		{Name: "ab_lock_holders", Call: caught(s.holders)},
		{Name: "ab_lock_extend", Call: caught(s.extend)},
		{Name: "ab_bigfile_put", Call: s.put},
		{Name: "ab_bigfile_get", Call: s.get},
		{Name: "ab_bigfile_ls", Call: s.list},
		{Name: "ab_bigfile_rm", Call: s.remove},
		{Name: "ab_kv_get", Call: s.kvGet},
		{Name: "ab_kv_set", Call: caught(s.kvSet)},
		{Name: "ab_kv_delete", Call: caught(s.kvDelete)},
		{Name: "ab_kv_inc", Call: caught(s.kvInc)},
		{Name: "ab_kv_json", Call: caught(s.kvJSON)},
		{Name: "ab_schedule_add", Call: s.schedule("record", bus.ScheduleAdd)},
		{Name: "ab_schedule_list", Call: s.schedules},
		{Name: "ab_schedule_get", Call: s.scheduleGet},
		{Name: "ab_schedule_edit", Call: s.schedule("id", bus.ScheduleEdit)},
		{Name: "ab_schedule_enable", Call: s.scheduleDo("enable")},
		{Name: "ab_schedule_disable", Call: s.scheduleDo("disable")},
		{Name: "ab_schedule_run", Call: s.scheduleDo("run")},
		{Name: "ab_schedule_delete", Call: s.scheduleDo("delete")},
	}
}

// Locks and key-value stores tell a refusal in the daemon's words alone: a lock
// somebody holds is news, not a fault. plain does that for one answer, caught
// for a whole tool, its bad arguments included, as today's face does.
func plain(raw json.RawMessage, err error) (mcp.Result, error) {
	if err != nil {
		return mcp.Fail("Error: " + err.Error()), nil
	}
	return mcp.SayJSON(raw)
}

func caught(f func(context.Context, mcp.Args) (json.RawMessage, error)) handler {
	return func(ctx context.Context, a mcp.Args) (mcp.Result, error) { return plain(f(ctx, a)) }
}

func said(raw json.RawMessage, err error) (mcp.Result, error) {
	if err != nil {
		return mcp.Result{}, err
	}
	return mcp.SayJSON(raw)
}

func orElse(a mcp.Args, key, otherwise string) (string, error) {
	v, err := a.Maybe(key)
	if v == "" {
		v = otherwise
	}
	return v, err
}

func (s *session) lock(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	v, err := a.Needs("record", "name", "ttl")
	if err != nil {
		return mcp.Result{}, err
	}
	if a.True("try") {
		return plain(s.bus.TryLock(ctx, v[0], v[1], v[2]))
	}
	wait, err := orElse(a, "wait", lockWait)
	if err != nil {
		return mcp.Result{}, err
	}
	asked, stop := context.WithCancel(ctx)
	defer stop()
	ended := make(chan struct{})
	defer close(ended)
	go func() {
		select {
		case <-s.leaving: // the bus gives up a wait whose asker has gone
			stop()
		case <-ended:
		}
	}()
	got, err := s.bus.Lock(asked, v[0], v[1], v[2], wait)
	select {
	case <-s.leaving:
	default:
		return plain(got, err)
	}
	if no := (*busclient.Refusal)(nil); errors.As(err, &no) {
		return plain(got, err) // the bus was faster
	}
	if err == nil { // granted at that very moment
		_, err = s.bus.ReleaseLock(context.WithoutCancel(ctx), v[0], v[1], false)
		if err != nil {
			return mcp.Fail("Error: the lock was granted just as this session was being renamed, and could not be given back: " + err.Error() + ". Its old name holds it until the ttl ends."), nil
		}
	}
	return mcp.Fail("Error: this session was being renamed, so the wait for the lock ended. The lock was not taken; ask for it again."), nil
}

func (s *session) release(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return nil, err
	}
	return s.bus.ReleaseLock(ctx, v[0], v[1], a.True("force"))
}

func (s *session) holders(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	record, err := a.Need("record")
	if err != nil {
		return nil, err
	}
	return s.bus.LockHolders(ctx, record)
}

func (s *session) extend(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name", "ttl")
	if err != nil {
		return nil, err
	}
	return s.bus.ExtendLock(ctx, v[0], v[1], v[2])
}

func (s *session) kvGet(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return mcp.Result{}, err
	}
	kind, err := orElse(a, "kind", kvKind)
	if err != nil {
		return mcp.Result{}, err
	}
	return plain(s.bus.KVGet(ctx, v[0], v[1], kind))
}

func (s *session) kvSet(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return nil, err
	}
	kind, err := orElse(a, "kind", kvKind)
	if err != nil {
		return nil, err
	}
	how, err := orElse(a, "how", "set")
	if err != nil {
		return nil, err
	}
	fields := map[string]any{"record": v[0], "name": v[1], "kind": kind, "how": how}
	given(fields, a, "value")
	return s.bus.KVSet(ctx, fields)
}

// given passes arguments on as they were written, for the daemon to judge.
func given(fields map[string]any, a mcp.Args, keys ...string) {
	for _, k := range keys {
		if raw := a.Raw(k); raw != nil {
			fields[k] = raw
		}
	}
}

func (s *session) kvDelete(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return nil, err
	}
	kind, err := orElse(a, "kind", kvKind)
	if err != nil {
		return nil, err
	}
	return s.bus.KVDelete(ctx, v[0], v[1], kind)
}

func (s *session) kvInc(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return nil, err
	}
	n := a.Raw("n")
	if n == nil {
		n = json.RawMessage("1")
	}
	return s.bus.KVInc(ctx, v[0], v[1], n)
}

func (s *session) kvJSON(ctx context.Context, a mcp.Args) (json.RawMessage, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return nil, err
	}
	fields := map[string]any{"record": v[0], "name": v[1]}
	given(fields, a, "ops")
	return s.bus.Post(ctx, "/kv/json", nil, fields)
}

// schedule adds or edits one: key names it, and the daemon judges the rest.
func (s *session) schedule(key string, do func(context.Context, any) (json.RawMessage, error)) handler {
	return func(ctx context.Context, a mcp.Args) (mcp.Result, error) {
		v, err := a.Need(key)
		if err != nil {
			return mcp.Result{}, err
		}
		fields := map[string]any{key: v}
		for _, k := range []string{"expr", "in", "at", "target", "body", "until", "max_late"} {
			v, err := a.Maybe(k)
			if err != nil {
				return mcp.Result{}, err
			}
			if v != "" {
				fields[k] = v
			}
		}
		given(fields, a, "max_runs", "disabled")
		return said(do(ctx, fields))
	}
}

func (s *session) schedules(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	record, err := a.Maybe("record")
	if err != nil {
		return mcp.Result{}, err
	}
	return said(s.bus.ScheduleList(ctx, record))
}

func (s *session) scheduleGet(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	id, err := a.Need("id")
	if err != nil {
		return mcp.Result{}, err
	}
	return said(s.bus.ScheduleGet(ctx, id))
}

func (s *session) scheduleDo(verb string) handler {
	return func(ctx context.Context, a mcp.Args) (mcp.Result, error) {
		id, err := a.Need("id")
		if err != nil {
			return mcp.Result{}, err
		}
		return said(s.bus.ScheduleDo(ctx, verb, id))
	}
}
