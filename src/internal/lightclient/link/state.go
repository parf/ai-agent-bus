package link

import (
	"errors"
	"fmt"
)

// The state block: what a session's next backend must know of the last one.
// The connector keeps it without reading it. The backend sends single changes,
// never the block.
const (
	MaxKey     = 200
	MaxState   = 512 << 10 // keys and values together
	MaxEntries = 1000
)

var ErrState = errors.New("session state")

// Change sets one entry, or removes it.
type Change struct {
	Key    string
	Value  []byte
	Delete bool
}

const (
	opSet    = 1
	opDelete = 2
)

func (c Change) encode() ([]byte, error) {
	if len(c.Key) == 0 || len(c.Key) > MaxKey {
		return nil, fmt.Errorf("%w: a key is 1 to %d bytes", ErrState, MaxKey)
	}
	if c.Delete {
		return append([]byte{opDelete, byte(len(c.Key))}, c.Key...), nil
	}
	if len(c.Key)+len(c.Value) > MaxState {
		return nil, fmt.Errorf("%w: an entry is at most %d bytes", ErrState, MaxState)
	}
	b := make([]byte, 0, 2+len(c.Key)+len(c.Value))
	b = append(b, opSet, byte(len(c.Key)))
	b = append(b, c.Key...)
	return append(b, c.Value...), nil
}

func decodeChange(b []byte) (Change, error) {
	if len(b) < 3 || int(b[1]) == 0 || int(b[1]) > MaxKey || len(b) < 2+int(b[1]) {
		return Change{}, fmt.Errorf("%w: malformed change", ErrState)
	}
	key, value := string(b[2:2+int(b[1])]), b[2+int(b[1]):]
	switch {
	case b[0] == opSet:
		return Change{Key: key, Value: value}, nil
	case b[0] == opDelete && len(value) == 0:
		return Change{Key: key, Delete: true}, nil
	}
	return Change{}, fmt.Errorf("%w: malformed change", ErrState)
}

// Block holds one session's state, oldest entry first. An entry set again
// becomes the newest. It is not safe for concurrent use.
type Block struct {
	order  []string
	values map[string][]byte
	size   int
}

// Apply makes the changes, all or none: one that would pass a bound leaves the
// block as it was.
func (b *Block) Apply(changes ...Change) error {
	size, count := b.size, len(b.order)
	pending := map[string]int{} // key -> entry size after the changes so far; -1: absent
	entry := func(key string) int {
		if n, ok := pending[key]; ok {
			return n
		}
		if v, ok := b.values[key]; ok {
			return len(key) + len(v)
		}
		return -1
	}
	for _, c := range changes {
		if len(c.Key) == 0 || len(c.Key) > MaxKey {
			return fmt.Errorf("%w: a key is 1 to %d bytes", ErrState, MaxKey)
		}
		if was := entry(c.Key); was >= 0 {
			size, count = size-was, count-1
		}
		pending[c.Key] = -1
		if !c.Delete {
			pending[c.Key] = len(c.Key) + len(c.Value)
			size, count = size+pending[c.Key], count+1
		}
	}
	if size > MaxState || count > MaxEntries {
		return fmt.Errorf("%w: full (%d bytes, %d entries at most)", ErrState, MaxState, MaxEntries)
	}
	if b.values == nil {
		b.values = map[string][]byte{}
	}
	for _, c := range changes {
		if _, ok := b.values[c.Key]; ok {
			delete(b.values, c.Key)
			for i, k := range b.order {
				if k == c.Key {
					b.order = append(b.order[:i], b.order[i+1:]...)
					break
				}
			}
		}
		if !c.Delete {
			b.values[c.Key] = append([]byte(nil), c.Value...)
			b.order = append(b.order, c.Key)
		}
	}
	b.size = size
	return nil
}

// Entries is the block as changes that build it again, in order.
func (b *Block) Entries() []Change {
	out := make([]Change, 0, len(b.order))
	for _, k := range b.order {
		out = append(out, Change{Key: k, Value: b.values[k]})
	}
	return out
}

// Get is one entry's value.
func (b *Block) Get(key string) ([]byte, bool) {
	v, ok := b.values[key]
	return v, ok
}
