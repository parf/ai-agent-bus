package stores

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/parf/ai-agent-bus/internal/busclient"
	"github.com/parf/ai-agent-bus/internal/lightclient/mcp"
	"golang.org/x/sys/unix"
)

const ttlMost = 30 * 24 * time.Hour

// row is a bigfile as a tool tells of it: never a byte of its value.
type row struct {
	Record  string `json:"record,omitempty"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Held    string `json:"held,omitempty"`
	Expires string `json:"expires,omitempty"`
}

func say(v any) (mcp.Result, error) {
	raw, err := json.Marshal(v)
	return said(raw, err)
}

func bigKey(name string) error {
	if len(name) < 1 || len(name) > 256 {
		return errors.New("big name must be 1..256 UTF-8 bytes")
	}
	return nil
}

// bigTTL reads whole days, hours, minutes and seconds, such as 1d12h.
func bigTTL(text string) (time.Duration, error) {
	units := map[byte]int64{'d': 86400, 'h': 3600, 'm': 60, 's': 1}
	var total int64
	for rest := text; rest != ""; {
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 0 || i == len(rest) || units[rest[i]] == 0 {
			return 0, errors.New("ttl must use whole s/m/h/d")
		}
		n, err := strconv.ParseInt(rest[:i], 10, 64)
		if err != nil || n > math.MaxInt32 {
			n = math.MaxInt32 // over the limit in any unit, and no sum of it overflows
		}
		total = min(total+n*units[rest[i]], math.MaxInt32*86400)
		rest = rest[i+1:]
	}
	if total < 1 || total > int64(ttlMost/time.Second) {
		return 0, errors.New("ttl must be whole seconds in 1s..30d")
	}
	return time.Duration(total) * time.Second, nil
}

func (s *session) put(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	none := mcp.Result{}
	memory := a.True("memory")
	if m := a.Raw("memory"); m != nil && !memory && string(m) != "false" {
		return none, mcp.BadArgs{Text: "memory must be boolean"}
	}
	v, err := a.Needs("record", "name", "input_path")
	if err != nil {
		return none, err
	}
	life, err := orElse(a, "ttl", "24h")
	if err != nil {
		return none, err
	}
	if err := bigKey(v[1]); err != nil {
		return none, err
	}
	ttl, err := bigTTL(life)
	if err != nil {
		return none, err
	}
	f, err := input(s.dir, v[2])
	if err != nil {
		return none, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() < 1 || st.Size() > busclient.BigMost {
		return none, errors.New("input_path must name a nonempty file of at most 33554432 bytes")
	}
	h := sha256.New()
	size, err := io.Copy(h, io.LimitReader(f, st.Size()+1))
	if err != nil || size != st.Size() {
		return none, errors.New("input_path changed while reading")
	}
	// Read again for the upload. Bytes that changed since do not have this sum,
	// and the daemon refuses them.
	sum := hex.EncodeToString(h.Sum(nil))
	big, err := s.bus.PutBig(ctx, v[0], v[1], io.NewSectionReader(f, 0, size), size, sum, ttl, memory)
	if err != nil {
		return none, err
	}
	if big.Size != size {
		return none, errors.New("bigfile put size or SHA-256 mismatch; upload may have completed")
	}
	return say(struct {
		row
		Replaced bool `json:"replaced"`
	}{row{v[0], v[1], size, sum, big.Held, big.Expires}, big.Replaced})
}

func (s *session) get(ctx context.Context, a mcp.Args) (_ mcp.Result, err error) {
	none := mcp.Result{}
	v, err := a.Needs("record", "name", "output_path")
	if err != nil {
		return none, err
	}
	if err := bigKey(v[1]); err != nil {
		return none, err
	}
	place, name, err := output(s.dir, v[2])
	if err != nil {
		return none, err
	}
	defer place.Close()
	dir, err := place.Open(".")
	if err != nil {
		return none, err
	}
	defer dir.Close()
	big, err := s.download(ctx, dir, name, v[0], v[1])
	if err != nil {
		return none, err
	}
	return say(row{v[0], v[1], big.Size, big.SHA256, big.Held, big.Expires})
}

// download puts a value under a name in an open directory. The value is
// verified in a directory of its own and moved from there, so the file asked
// for is the whole value or what it was before. Both directories stay open:
// their paths may come to mean others meanwhile.
func (s *session) download(ctx context.Context, dir *os.File, as, record, name string) (big busclient.Big, err error) {
	work := ".agent-bus-big-" + rand.Text()
	if err := unix.Mkdirat(int(dir.Fd()), work, 0700); err != nil {
		return big, unwritable(err)
	}
	defer unix.Unlinkat(int(dir.Fd()), work, unix.AT_REMOVEDIR) // another's in its place is not empty, or no loss
	held, err := hold(dir, work)
	if err != nil {
		return big, err
	}
	defer held.Close()
	fd, err := unix.Openat(int(held.Fd()), "value", unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return big, unwritable(err)
	}
	f := os.NewFile(uintptr(fd), "value")
	defer func() {
		if err != nil {
			_ = unix.Unlinkat(int(held.Fd()), "value", 0)
		}
	}()
	big, err = s.bus.GetBig(ctx, record, name, f)
	if err == nil && big.Size < 1 {
		err = errors.New("big download has invalid size or SHA-256 metadata")
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return big, err
	}
	if ctx.Err() != nil {
		return big, ctx.Err()
	}
	if err := unix.Renameat(int(held.Fd()), "value", int(dir.Fd()), as); err != nil {
		return big, unwritable(err)
	}
	return big, nil
}

func unwritable(err error) error { return fmt.Errorf("the directory cannot be written: %w", err) }

// hold opens the directory just made. Making and opening are two steps, so what
// was opened must be this account's and private.
func hold(dir *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, unwritable(err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || int(st.Uid) != os.Geteuid() || st.Mode&0777 != 0700 {
		unix.Close(fd)
		return nil, errors.New("the directory cannot be written: its private directory was replaced")
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (s *session) list(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	record, err := a.Need("record")
	if err != nil {
		return mcp.Result{}, err
	}
	raw, err := s.bus.BigList(ctx, record)
	if err != nil {
		return mcp.Result{}, err
	}
	out := struct {
		Record string `json:"record"`
		Keys   []row  `json:"keys"`
	}{Keys: []row{}}
	if err := json.Unmarshal(raw, &out); err != nil {
		return mcp.Result{}, err
	}
	for i := range out.Keys {
		out.Keys[i].Record = ""
	}
	return say(out)
}

func (s *session) remove(ctx context.Context, a mcp.Args) (mcp.Result, error) {
	v, err := a.Needs("record", "name")
	if err != nil {
		return mcp.Result{}, err
	}
	if err := bigKey(v[1]); err != nil {
		return mcp.Result{}, err
	}
	raw, err := s.bus.BigDelete(ctx, v[0], v[1])
	if err != nil {
		return mcp.Result{}, err
	}
	out := struct {
		Record  string `json:"record"`
		Name    string `json:"name"`
		Deleted bool   `json:"deleted"`
	}{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return mcp.Result{}, err
	}
	out.Record, out.Name = v[0], v[1]
	return say(out)
}
