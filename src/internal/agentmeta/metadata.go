// Package agentmeta reads package-owned self descriptions, never host secrets.
package agentmeta

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

type Type json.RawMessage

func (t *Type) UnmarshalJSON(b []byte) error { *t = append((*t)[:0], b...); return nil }

func (t Type) Values() (string, []string, error) {
	if len(t) == 0 {
		return "string", nil, nil
	}
	var s string
	if json.Unmarshal(t, &s) == nil {
		switch s {
		case "string", "int", "bool", "list", "json":
			return s, nil, nil
		}
		return "", nil, fmt.Errorf("unknown type %q", s)
	}
	var values []string
	if json.Unmarshal(t, &values) != nil || len(values) == 0 {
		return "", nil, fmt.Errorf("type must be string, int, bool, list, json or a nonempty string enum")
	}
	seen := map[string]bool{}
	for _, v := range values {
		if seen[v] {
			return "", nil, fmt.Errorf("duplicate enum value %q", v)
		}
		seen[v] = true
	}
	return "enum", values, nil
}
func (t Type) MarshalJSON() ([]byte, error) {
	if len(t) == 0 {
		return []byte(`"string"`), nil
	}
	return t, nil
}

// Role accepts a role or an explicit any-of list; there is no inferred hierarchy.
type Role json.RawMessage

func (r *Role) UnmarshalJSON(b []byte) error { *r = append((*r)[:0], b...); return nil }
func (r Role) MarshalJSON() ([]byte, error)  { return r, nil }
func (r Role) Values() ([]string, error) {
	if len(r) == 0 {
		return nil, nil
	}
	var one string
	if json.Unmarshal(r, &one) == nil && one != "" {
		if !protocol.ValidRole(one) {
			return nil, fmt.Errorf("invalid role %q", one)
		}
		return []string{one}, nil
	}
	var roles []string
	if json.Unmarshal(r, &roles) != nil || len(roles) == 0 {
		return nil, fmt.Errorf("role must be a role name or a nonempty array of roles")
	}
	seen := map[string]bool{}
	for _, role := range roles {
		if !protocol.ValidRole(role) || seen[role] {
			return nil, fmt.Errorf("invalid or duplicate role %q", role)
		}
		seen[role] = true
	}
	return roles, nil
}

type Argument struct {
	Name     string          `json:"name"`
	Help     string          `json:"help"`
	Type     Type            `json:"type,omitempty"`
	Optional bool            `json:"optional,omitempty"`
	Rest     bool            `json:"rest,omitempty"`
	JSONOnly bool            `json:"json_only,omitempty"`
	Default  json.RawMessage `json:"default,omitempty"`
	shared   bool
}
type Method struct {
	Text        string `json:"text,omitempty"`
	Example     string `json:"example,omitempty"`
	order       int
	Help        string     `json:"help"`
	Type        Type       `json:"type,omitempty"`
	Args        []Argument `json:"args,omitempty"`
	Returns     string     `json:"returns,omitempty"`
	Role        Role       `json:"role,omitempty"`
	Destructive bool       `json:"destructive,omitempty"`
}
type Config struct {
	Help    string          `json:"help"`
	Type    Type            `json:"type,omitempty"`
	Example json.RawMessage `json:"example,omitempty"`
	Default json.RawMessage `json:"default,omitempty"`
}
type Needs struct {
	Network []string `json:"network,omitempty"`
	Memory  string   `json:"memory,omitempty"`
	// Dir asks the runner to bind the directory named by the agent's
	// Configuration key "dir" read-only, after resolving and checking it.
	Dir bool `json:"dir,omitempty"`
	// Desktop says the agent works only in the desktop session of the person
	// at the machine, such as its sound server, which a sandbox hides: the
	// runner runs it with the sandbox off unless the host entry says on.
	Desktop bool `json:"desktop,omitempty"`
}

type AskList []string

func (a *AskList) UnmarshalJSON(raw []byte) error {
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil || names == nil {
		return fmt.Errorf("agent.json: asks must be an array of extra ask names; omit it for help only")
	}
	*a = names
	return nil
}

// PathList is ignore_changes: package paths whose changes do not restart a kept agent.
type PathList []string

func (l *PathList) UnmarshalJSON(raw []byte) error {
	// Pointers tell a null from an empty string, which is refused as an entry.
	var paths []*string
	if err := json.Unmarshal(raw, &paths); err != nil || paths == nil || slices.Contains(paths, nil) {
		return errors.New("ignore_changes must be an array of strings, each a package path; omit it to compare every file")
	}
	*l = make(PathList, len(paths))
	for i, path := range paths {
		(*l)[i] = *path
	}
	return nil
}

func (l PathList) check() error {
	for _, entry := range l {
		if why := badPackagePath(entry); why != "" {
			return fmt.Errorf("agent.json: ignore_changes %q %s", entry, why)
		}
	}
	return nil
}

// badPackagePath is why entry is not a plain path inside a package, or "".
func badPackagePath(entry string) string {
	switch {
	case entry == "":
		return "is empty"
	case strings.HasPrefix(entry, "/"):
		return "is absolute; name a path inside the package"
	case strings.Contains(entry, `\`):
		return "has a backslash; separate folders with /"
	case strings.ContainsAny(entry, "*?["):
		return "has a wildcard; name one file or folder"
	}
	for _, part := range strings.Split(entry, "/") {
		switch part {
		case "":
			return "has a doubled or trailing /"
		case ".", "..":
			return fmt.Sprintf("has a %q part; name a path inside the package", part)
		}
	}
	return ""
}

// Manifest includes the existing runner fields so both consumers reject the
// same misspelled fields, including those nested in method and config entries.
type Manifest struct {
	Asks        AskList             `json:"asks,omitempty"`
	Help        string              `json:"help,omitempty"`
	BodyFormats []string            `json:"body_formats,omitempty"`
	Description string              `json:"description"`
	License     string              `json:"license,omitempty"`
	Version     string              `json:"version,omitempty"`
	Released    string              `json:"released,omitempty"`
	Author      string              `json:"author,omitempty"`
	Homepage    string              `json:"homepage,omitempty"`
	Docs        string              `json:"docs,omitempty"`
	Image       string              `json:"image,omitempty"`
	Methods     Methods             `json:"methods,omitempty"`
	Arguments   map[string]Argument `json:"arguments,omitempty"`
	Config      map[string]Config   `json:"config,omitempty"`
	Command     string              `json:"command,omitempty"`
	Form        string              `json:"form,omitempty"`
	Serves      string              `json:"serves,omitempty"`
	Start       string              `json:"start,omitempty"`
	Processes   json.RawMessage     `json:"processes,omitempty"`
	InFlight    int                 `json:"in_flight,omitempty"`
	Deadline    string              `json:"deadline,omitempty"`
	Idle        string              `json:"idle,omitempty"`
	Roles       []string            `json:"roles,omitempty"`
	Tags        []string            `json:"tags,omitempty"`
	Depends     []string            `json:"depends,omitempty"`
	Needs       *Needs              `json:"needs,omitempty"`
	// IgnoreChanges are package paths left out of the comparison that restarts a kept agent.
	IgnoreChanges PathList `json:"ignore_changes,omitempty"`
}

func Decode(data []byte) (Manifest, error) {
	var m Manifest
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("agent.json: %w", err)
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return m, fmt.Errorf("agent.json: expected one JSON object")
	}
	return m, m.Check()
}
func Load(dir string) (Manifest, error) {
	b, e := ReadFile(filepath.Join(dir, "agent.json"))
	if e != nil {
		return Manifest{}, e
	}
	m, err := Decode(b)
	if err == nil {
		err = m.CheckImage(dir)
	}
	return m, err
}

// CheckImage validates the named image in the package folder dir; no image is valid.
func (m Manifest) CheckImage(dir string) error {
	if m.Image == "" {
		return nil
	}
	_, err := LoadImage(dir, m.Image)
	return err
}
func field(where, help string, t Type) error {
	if strings.TrimSpace(help) == "" {
		return fmt.Errorf("agent.json: %s.help is required", where)
	}
	if _, _, err := t.Values(); err != nil {
		return fmt.Errorf("agent.json: %s.type: %w", where, err)
	}
	return nil
}
func (m Manifest) Check() error {
	switch m.Form {
	case "", "args", "json", "jsonl":
	default:
		return fmt.Errorf("agent.json: unsupported form %q; use args, json or jsonl", m.Form)
	}
	seenAsks := map[string]bool{}
	for _, ask := range m.Asks {
		switch ask {
		case protocol.AskHelpConfig, protocol.AskHelpSecret, protocol.AskHelpJSON, protocol.AskImage, protocol.AskStatus, protocol.AskMCP:
		default:
			return fmt.Errorf("agent.json: invalid extra ask %q", ask)
		}
		if seenAsks[ask] {
			return fmt.Errorf("agent.json: duplicate ask %q", ask)
		}
		seenAsks[ask] = true
	}
	if m.Help != "" && m.Help != "native" {
		return fmt.Errorf("agent.json: help must be native when set")
	}
	if m.BodyFormats != nil {
		if len(m.BodyFormats) == 0 {
			return fmt.Errorf("agent.json: body_formats must not be empty")
		}
		seen := map[string]bool{}
		for _, format := range m.BodyFormats {
			if (format != "text" && format != "json") || seen[format] {
				return fmt.Errorf("agent.json: invalid or duplicate body_formats value %q", format)
			}
			seen[format] = true
		}
	}

	if err := m.IgnoreChanges.check(); err != nil {
		return err
	}
	if strings.TrimSpace(m.Description) == "" {
		return fmt.Errorf("agent.json: description is required")
	}
	if m.Image != "" {
		if err := checkImageName(m.Image); err != nil {
			return err
		}
	}
	// Validity only: a bundled agent's presence of released is the pack check's.
	if m.Released != "" {
		if _, err := time.Parse("2006-01-02", m.Released); err != nil {
			return fmt.Errorf("agent.json: released must be a YYYY-MM-DD date, not %q", m.Released)
		}
	}
	for name, argument := range m.Arguments {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("agent.json: empty shared argument name")
		}
		if err := field("arguments."+name, argument.Help, argument.Type); err != nil {
			return err
		}
	}
	for name, method := range m.Methods {
		where := "methods." + name
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("agent.json: empty method name")
		}
		if err := field(where, method.Help, method.Type); err != nil {
			return err
		}
		if _, err := method.Role.Values(); err != nil {
			return fmt.Errorf("agent.json: %s.role: %w", where, err)
		}
		seen := map[string]bool{}
		for i, a := range method.Args {
			var err error
			a, err = m.resolveArgument(a)
			if err != nil {
				return fmt.Errorf("agent.json: %s: %w", where, err)
			}
			if strings.TrimSpace(a.Name) == "" || seen[a.Name] {
				return fmt.Errorf("agent.json: %s.args has empty or duplicate name %q", where, a.Name)
			}
			seen[a.Name] = true
			if err := field(where+".args."+a.Name, a.Help, a.Type); err != nil {
				return err
			}
			if a.Rest && i != len(method.Args)-1 {
				return fmt.Errorf("agent.json: %s.args.%s: rest must be last", where, a.Name)
			}
		}
	}
	for name, c := range m.Config {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("agent.json: empty config key")
		}
		if err := field("config."+name, c.Help, c.Type); err != nil {
			return err
		}
	}
	return nil
}

// AnswersAsk includes the implicit help ask and the package's declared extras.
func (m Manifest) AnswersAsk(ask string) bool {
	return ask == protocol.AskHelp || slices.Contains(m.Asks, ask)
}
