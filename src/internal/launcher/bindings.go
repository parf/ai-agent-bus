package launcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Binding is the bus name a session has, and the name it was made from: a taken
// one gets a number.
type Binding struct {
	Name string `json:"name"`
	Base string `json:"base"`
}

func (b Binding) fits(name string) bool { return b.Name == name || b.Base == name }

// Bindings keeps which name each session of a runtime has. Both launchers read
// and write the same files.
type Bindings struct{ dir, runtime string }

// OpenBindings makes dir the person's alone.
func OpenBindings(dir, runtime string) (Bindings, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Bindings{}, err
	}
	return Bindings{dir, runtime}, os.Chmod(dir, 0o700)
}

func (b Bindings) file(id string) string {
	sum := sha256.Sum256([]byte(b.runtime + ":" + id))
	return filepath.Join(b.dir, hex.EncodeToString(sum[:])+".json")
}

// Saved is a session's binding, or nil without one. A file that makes no sense
// is refused by its name: a session never starts under a guessed one.
func (b Bindings) Saved(id string) (*Binding, error) {
	file := b.file(id)
	refuse := func(why any) (*Binding, error) {
		return nil, fmt.Errorf("invalid session binding %s: %v; remove it to continue", file, why)
	}
	text, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return refuse(err)
	}
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		return refuse(err)
	}
	// Not into a Binding: that would take other keys, and these in another case.
	saved, _ := value.(map[string]any)
	name, _ := saved["name"].(string)
	base, _ := saved["base"].(string)
	if len(saved) != 2 || name == "" || base == "" {
		return refuse("name and base are required")
	}
	return &Binding{name, base}, nil
}

// Taken is a session whose binding has been read. Only Take makes one with a
// session in it, and Start.Args wants it: no start can pass over a binding that
// makes no sense.
type Taken struct {
	Saved   *Binding // nil without one
	session Session
}

// Take reads the binding of the session that a start locked. Under an explicit
// name, a resumed session must have that name already.
func (b Bindings) Take(session Session, explicit string) (Taken, error) {
	saved, err := b.Saved(session.ID)
	if err != nil {
		return Taken{}, err
	}
	if saved != nil && explicit != "" && !saved.fits(explicit) {
		return Taken{}, errors.New("resumed session has a different bus name; use its existing identity")
	}
	return Taken{saved, session}, nil
}

// Save binds a session. A reader sees the old binding or the new one, never half.
func (b Bindings) Save(id string, binding Binding) error {
	var text bytes.Buffer
	out := json.NewEncoder(&text)
	out.SetEscapeHTML(false)
	if err := out.Encode(binding); err != nil {
		return err
	}
	file := b.file(id)
	tmp, err := os.CreateTemp(b.dir, filepath.Base(file)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(bytes.TrimSuffix(text.Bytes(), []byte("\n")))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// Forget drops a session's binding: its next start gets a name of its own.
func (b Bindings) Forget(id string) error {
	if err := os.Remove(b.file(id)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
