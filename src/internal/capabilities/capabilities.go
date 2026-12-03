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
)

//go:embed capabilities.json
var raw []byte

// A Capability is one admin action. It names exactly one route or verb; one
// route may back several actions, such as POST /manage behind deactivate and
// transfer. CLI is the command that does the same, when there is one.
type Capability struct {
	ID          string `json:"id"`
	Route       string `json:"route,omitempty"`
	Verb        string `json:"verb,omitempty"`
	CLI         string `json:"cli,omitempty"`
	Destructive bool   `json:"destructive,omitempty"`
}

// A Reason covers core operations no capability offers, and says why.
type Reason struct {
	Reason string   `json:"reason"`
	Routes []string `json:"routes,omitempty"`
	CLI    []string `json:"cli,omitempty"`
	Verbs  []string `json:"verbs,omitempty"`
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
	}
	offered := map[string]bool{}
	for kind, items := range l.Offered() {
		for _, item := range items {
			offered[kind+" "+item] = true
		}
	}
	hidden := map[string]bool{}
	for _, r := range l.NotExposed {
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

// TODO(AM1c), the faces leg: every capability has a Web Face form and an MCP
// tool, outside the exceptions Q440 allows, and each destructive flag agrees
// with that form's danger zone (Plans/R1.1/TODO.md#admin-mcp).
