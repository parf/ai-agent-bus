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
	"strings"
)

// Binding is the bus name a session has, and the name it was made from: a taken
// one gets a number.
type Binding struct {
	Name string `json:"name"`
	Base string `json:"base"`
}

func (b Binding) fits(name string) bool { return b.Name == name || b.Base == name }

// askAI: Ask AI opened the session. Its Codex and OpenCode sessions have the
// label, its Claude sessions the person's Ask AI name (askai.SessionName). Only
// the name says so: an ordinary session's base may be any text.
func (b Binding) askAI() bool { return b.Name == "Ask AI" || strings.HasPrefix(b.Name, "#bus/ask-ai-") }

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
	return filepath.Join(b.dir, hash(b.runtime+":"+id)+".json")
}

func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Saved is a session's binding, or nil without one. A file that makes no sense
// is refused by its name: a session never starts under a guessed one.
func (b Bindings) Saved(id string) (*Binding, error) {
	if b.dir == "" {
		return nil, errors.New("the session bindings are not open")
	}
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

// Save binds a session. A reader sees the old binding or the new one, never half.
func (b Bindings) Save(id string, binding Binding) error {
	var text bytes.Buffer
	out := json.NewEncoder(&text)
	out.SetEscapeHTML(false)
	if err := out.Encode(binding); err != nil {
		return err
	}
	return writeState(b.file(id), bytes.TrimSuffix(text.Bytes(), []byte("\n")))
}

// writeState replaces a file whole, for the person alone.
func writeState(file string, text []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(text)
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
