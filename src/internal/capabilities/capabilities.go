// Package capabilities is the one list of admin actions the Web Face and the
// admin MCP offer (Plans/R1.1/admin-mcp.md#one-capability-list). Each names
// the core operation it calls, a daemon route or a runner verb, and whether it
// is destructive; every core operation the list does not offer is named under
// not_exposed with its reason. The faces read capabilities.json itself, so the
// list is data, never generated; drift tests beside each core inventory keep
// it in step (Diff).
package capabilities

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

//go:embed capabilities.json
var raw []byte

// A Capability is one admin action. It names exactly one route or verb; one
// route may back several actions, such as POST /manage behind deactivate and
// transfer. CLI is the command that does the same, when there is one.
// Destructive actions are the ones a face puts behind its danger zone.
//
// Faces names the faces that offer it, "web" and "mcp", both when absent;
// a capability offered by one face only says why in Reason. A web-only
// capability is never offered to an AI: AIOffered is the one rule, and Ask
// AI's proposals, executed by the Web Face, draw from it too.
//
// Marks tell apart capabilities that share a route, by fields of the request
// body. A mark with a value (a string or true) is set by the capability
// itself, and the caller may not send another; a mark of null is a field the
// caller must send. Siblings that differ in Destructive must be told apart:
// each destructive one has a mark.
//
// Allow is every other body field a capability with a body may send. A
// field whose value has typed members of its own is allowed member by
// member, as "parent.member"; the drift check refuses the parent whole. A body
// carrying any field outside its allow list and its own marks is refused, so
// a plain save cannot deactivate, transfer or rotate around the danger zone,
// and a field a handler gains later is refused until someone classifies it.
// No allow list names a sibling's mark. Each face applies marks and allow
// lists through its one shared helper (src/web/capability-list.ts), never its
// own copy. The daemon's drift check (internal/api capability_fields_test.go)
// holds every field a route's handler decodes to an allow list, a mark or
// not_exposed's fields.
type Capability struct {
	ID          string         `json:"id"`
	Route       string         `json:"route,omitempty"`
	Verb        string         `json:"verb,omitempty"`
	CLI         string         `json:"cli,omitempty"`
	Destructive bool           `json:"destructive,omitempty"`
	Faces       []string       `json:"faces,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	Marks       map[string]any `json:"marks,omitempty"`
	Allow       []string       `json:"allow,omitempty"`
}

// The two faces.
const (
	Web = "web"
	MCP = "mcp"
)

// Offered is whether face offers the capability.
func (c Capability) Offered(face string) bool {
	return len(c.Faces) == 0 || slices.Contains(c.Faces, face)
}

// AIOffered is whether an AI may be offered the capability, as an admin MCP
// tool or an Ask AI proposal: only when the MCP face offers it.
func (c Capability) AIOffered() bool { return c.Offered(MCP) }

// A Reason covers core operations no capability offers, and says why.
type Reason struct {
	Reason string   `json:"reason"`
	Routes []string `json:"routes,omitempty"`
	CLI    []string `json:"cli,omitempty"`
	Verbs  []string `json:"verbs,omitempty"`
	// Fields a route's handler decodes that no capability sends, by route.
	Fields map[string][]string `json:"fields,omitempty"`
}

type List struct {
	Capabilities []Capability `json:"capabilities"`
	NotExposed   []Reason     `json:"not_exposed"`
}

// Load reads the embedded list and checks its own rules.
func Load() (List, error) { return Parse(raw) }

// Parse reads a list and checks its own rules: unknown fields refused, ids
// unique, each capability one route or one verb, every reason stated, and no
// route, command or verb both offered and not exposed, or not exposed twice.
func Parse(data []byte) (List, error) {
	var l List
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return List{}, fmt.Errorf("capabilities: %w", err)
	}
	var problems []error
	ids := map[string]bool{}
	for _, c := range l.Capabilities {
		switch {
		case c.ID == "":
			problems = append(problems, errors.New("a capability has no id"))
		case ids[c.ID]:
			problems = append(problems, fmt.Errorf("capability %s is listed twice", c.ID))
		}
		ids[c.ID] = true
		if (c.Route == "") == (c.Verb == "") {
			problems = append(problems, fmt.Errorf("capability %s names neither or both a route and a verb", c.ID))
		}
		for _, face := range c.Faces {
			if face != Web && face != MCP {
				problems = append(problems, fmt.Errorf("capability %s names an unknown face %q", c.ID, face))
			}
		}
		if (len(c.Faces) == 1) != (c.Reason != "") {
			problems = append(problems, fmt.Errorf("capability %s needs a reason exactly when one face alone offers it", c.ID))
		}
		if len(c.Marks) > 0 && c.Route == "" {
			problems = append(problems, fmt.Errorf("capability %s marks body fields but names no route", c.ID))
		}
		switch body := HasBody(c.Route); {
		case !body && len(c.Allow) > 0:
			problems = append(problems, fmt.Errorf("capability %s allows body fields but its route or verb takes no body", c.ID))
		case body && len(c.Allow) == 0:
			problems = append(problems, fmt.Errorf("capability %s takes a body and allows no field of it", c.ID))
		}
		for _, field := range c.Allow {
			if _, marked := c.Marks[field]; marked {
				problems = append(problems, fmt.Errorf("capability %s both marks and allows %s", c.ID, field))
			}
			if strings.Contains(field, "*") {
				problems = append(problems, fmt.Errorf("capability %s allows %s: a map's keys are the caller's, so its values' members are not allowed by name", c.ID, field))
			}
		}
		for field := range c.Marks {
			if strings.Contains(field, ".") {
				problems = append(problems, fmt.Errorf("capability %s marks %s: a mark is a top-level field", c.ID, field))
			}
		}
		for field, v := range c.Marks {
			if s, ok := v.(string); !(v == nil || v == true || ok && s != "") {
				problems = append(problems, fmt.Errorf("capability %s marks %s with %v: a mark is null, a string or true", c.ID, field, v))
			}
		}
	}
	problems = append(problems, unmarked(l.Capabilities)...)
	problems = append(problems, siblingMarksAllowed(l.Capabilities)...)
	offered := map[string]bool{}
	for kind, items := range l.Offered() {
		for _, item := range items {
			offered[kind+" "+item] = true
		}
	}
	hidden := map[string]bool{}
	sent := map[string]bool{}
	for _, c := range l.Capabilities {
		for _, f := range c.Allow {
			sent[c.Route+" "+f] = true
		}
		for f := range c.Marks {
			sent[c.Route+" "+f] = true
		}
	}
	for _, r := range l.NotExposed {
		for route, fields := range r.Fields {
			if !offered[Routes+" "+route] || !HasBody(route) {
				problems = append(problems, fmt.Errorf("not_exposed fields name %s, which is no capability's body route", route))
			}
			for _, f := range fields {
				key := route + " " + f
				if sent[key] {
					problems = append(problems, fmt.Errorf("field %s of %s is both sent by a capability and not exposed", f, route))
				}
				for s := range sent {
					if strings.HasPrefix(s, key+".") {
						problems = append(problems, fmt.Errorf("field %s of %s is not exposed, yet a capability sends %s inside it", f, route, strings.TrimPrefix(s, route+" ")))
					}
				}
				if hidden["field "+key] {
					problems = append(problems, fmt.Errorf("field %s of %s is not exposed twice", f, route))
				}
				hidden["field "+key] = true
			}
		}
		if r.Reason == "" {
			problems = append(problems, fmt.Errorf("not_exposed %v %v %v has no reason", r.Routes, r.CLI, r.Verbs))
		}
		for kind, items := range map[string][]string{Routes: r.Routes, Commands: r.CLI, Verbs: r.Verbs} {
			for _, item := range items {
				key := kind + " " + item
				switch {
				case offered[key]:
					problems = append(problems, fmt.Errorf("%s %q is both a capability and not exposed", kind, item))
				case hidden[key]:
					problems = append(problems, fmt.Errorf("%s %q is not exposed twice", kind, item))
				}
				hidden[key] = true
			}
		}
	}
	return l, errors.Join(problems...)
}

// HasBody is whether a route takes a JSON body: every method but GET. A
// verb, an empty route, takes none.
func HasBody(route string) bool { return route != "" && !strings.HasPrefix(route, "GET ") }

// siblingMarksAllowed names each allow list that names a mark of another
// capability on the same route: that field is the sibling's to send.
func siblingMarksAllowed(list []Capability) []error {
	var problems []error
	for _, c := range list {
		for _, sib := range list {
			if sib.ID == c.ID || sib.Route != c.Route {
				continue
			}
			for _, f := range c.Allow {
				if _, marked := sib.Marks[f]; marked {
					problems = append(problems, fmt.Errorf("capability %s allows %s, which %s marks", c.ID, f, sib.ID))
				}
			}
		}
	}
	return problems
}

// unmarked names each destructive capability that shares its route with a
// plain one and carries no mark to tell them apart.
func unmarked(list []Capability) []error {
	byRoute := map[string][]Capability{}
	for _, c := range list {
		if c.Route != "" {
			byRoute[c.Route] = append(byRoute[c.Route], c)
		}
	}
	var problems []error
	for route, caps := range byRoute {
		if !slices.ContainsFunc(caps, func(c Capability) bool { return !c.Destructive }) {
			continue
		}
		for _, c := range caps {
			if c.Destructive && len(c.Marks) == 0 {
				problems = append(problems, fmt.Errorf("capability %s is destructive and shares %s with a plain one, with no mark to tell them apart", c.ID, route))
			}
		}
	}
	return problems
}

// The three core inventories.
const (
	Routes   = "route"
	Commands = "command"
	Verbs    = "verb"
)

// Offered is what the capabilities name, by inventory, each item once.
func (l List) Offered() map[string][]string {
	out := map[string][]string{}
	for _, c := range l.Capabilities {
		for kind, item := range map[string]string{Routes: c.Route, Commands: c.CLI, Verbs: c.Verb} {
			if item != "" && !slices.Contains(out[kind], item) {
				out[kind] = append(out[kind], item)
			}
		}
	}
	return out
}

// Listed is every item of one inventory the list accounts for: offered by a
// capability or named as not exposed.
func (l List) Listed(kind string) []string {
	out := slices.Clone(l.Offered()[kind])
	for _, r := range l.NotExposed {
		out = append(out, map[string][]string{Routes: r.Routes, Commands: r.CLI, Verbs: r.Verbs}[kind]...)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// Diff compares the list with one core inventory both ways. It names each item
// the list accounts for that the core no longer has (stale, after a rename or
// removal) and each core item the list does not account for (a new route,
// command or verb that is neither offered nor not exposed).
func (l List) Diff(kind string, core []string) []string {
	listed := l.Listed(kind)
	var problems []string
	for _, item := range listed {
		if !slices.Contains(core, item) {
			problems = append(problems, fmt.Sprintf("the capability list names %s %q, which the core no longer has", kind, item))
		}
	}
	for _, item := range core {
		if !slices.Contains(listed, item) {
			problems = append(problems, fmt.Sprintf("the core has %s %q, which the capability list neither offers nor names as not exposed", kind, item))
		}
	}
	sort.Strings(problems)
	return slices.Compact(problems)
}

// The faces leg: the Web Face's own test (src/web/test/capabilities.test.ts)
// checks that every capability it offers has a form, and that each form's
// danger zone matches Destructive. The admin MCP's (src/mcp/admin-mcp.test.ts)
// checks that every AI-offered capability is a tool and every tool one, and
// that each change both faces offer sends the same body.
