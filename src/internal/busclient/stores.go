package busclient

import (
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// The answers of a record's stores are passed on as the daemon said them.

// Lock takes a named lock, waiting up to wait for its holder; TryLock answers
// at once. Durations are the daemon's to read and to refuse.
func (c *Client) Lock(ctx context.Context, record, name, ttl, wait string) (json.RawMessage, error) {
	return c.Post(ctx, "/lock", url.Values{"wait": {wait}}, map[string]string{"record": record, "name": name, "ttl": ttl})
}

func (c *Client) TryLock(ctx context.Context, record, name, ttl string) (json.RawMessage, error) {
	return c.Post(ctx, "/try-lock", url.Values{"wait": {"0s"}}, map[string]string{"record": record, "name": name, "ttl": ttl})
}

func (c *Client) ExtendLock(ctx context.Context, record, name, ttl string) (json.RawMessage, error) {
	return c.Post(ctx, "/extend", nil, map[string]string{"record": record, "name": name, "ttl": ttl})
}

// ReleaseLock gives a lock back. force releases one that somebody else holds.
func (c *Client) ReleaseLock(ctx context.Context, record, name string, force bool) (json.RawMessage, error) {
	path := "/release"
	if force {
		path = "/release-force"
	}
	return c.Post(ctx, path, nil, map[string]string{"record": record, "name": name})
}

func (c *Client) LockHolders(ctx context.Context, record string) (json.RawMessage, error) {
	return c.Get(ctx, "/holders", url.Values{"record": {record}})
}

func (c *Client) KVGet(ctx context.Context, record, name, kind string) (json.RawMessage, error) {
	return c.Get(ctx, "/kv", url.Values{"record": {record}, "name": {name}, "kind": {kind}})
}

// KVSet takes the daemon's own fields: record, name, kind, value and the rest.
func (c *Client) KVSet(ctx context.Context, fields map[string]any) (json.RawMessage, error) {
	return c.Post(ctx, "/kv/set", nil, fields)
}

func (c *Client) KVDelete(ctx context.Context, record, name, kind string) (json.RawMessage, error) {
	return c.Post(ctx, "/kv/delete", nil, map[string]string{"record": record, "name": name, "kind": kind})
}

// KVInc takes n as the caller wrote it, so that no digit of it is lost.
func (c *Client) KVInc(ctx context.Context, record, name string, n any) (json.RawMessage, error) {
	return c.Post(ctx, "/kv/inc", nil, map[string]any{"record": record, "name": name, "n": n})
}

func (c *Client) KVJSON(ctx context.Context, record, name string, ops any) (json.RawMessage, error) {
	return c.Post(ctx, "/kv/json", nil, map[string]any{"record": record, "name": name, "ops": ops})
}

// ScheduleAdd and ScheduleEdit take the daemon's own fields, record or id among them.
func (c *Client) ScheduleAdd(ctx context.Context, fields any) (json.RawMessage, error) {
	return c.Post(ctx, "/schedule/add", nil, fields)
}

func (c *Client) ScheduleEdit(ctx context.Context, fields any) (json.RawMessage, error) {
	return c.Post(ctx, "/schedule/edit", nil, fields)
}

func (c *Client) ScheduleGet(ctx context.Context, id string) (json.RawMessage, error) {
	return c.Get(ctx, "/schedule", url.Values{"id": {id}})
}

// ScheduleList is one record's schedules, or with no record all this client may see.
func (c *Client) ScheduleList(ctx context.Context, record string) (json.RawMessage, error) {
	q := url.Values{}
	if record != "" {
		q.Set("record", record)
	}
	return c.Get(ctx, "/schedule/list", q)
}

// ScheduleDo is one of enable, disable, run and delete.
func (c *Client) ScheduleDo(ctx context.Context, verb, id string) (json.RawMessage, error) {
	return c.Post(ctx, "/schedule/"+url.PathEscape(verb), nil, map[string]string{"id": id})
}

func (c *Client) BigList(ctx context.Context, record string) (json.RawMessage, error) {
	return c.Get(ctx, "/bigfile/list", url.Values{"record": {record}})
}

func (c *Client) BigDelete(ctx context.Context, record, name string) (json.RawMessage, error) {
	return c.Post(ctx, "/bigfile/delete", nil, map[string]string{"record": record, "name": name})
}

// Big transfers.

const (
	BigMost = 32 << 20 // bytes in one value
	BigIdle = 30 * time.Second
	bigRate = 64 << 10 // the slowest promised rate, bytes a second
)

// BigBudget bounds one transfer: the stall allowance plus the time the slowest
// promised rate needs for the bytes. A size that is not known, as a get's,
// counts as the largest.
func BigBudget(size int64, idle time.Duration) time.Duration {
	if size < 1 || size > BigMost {
		size = BigMost
	}
	return idle + time.Duration(size)*time.Second/bigRate
}
