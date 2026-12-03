package askai

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

const proposalLifetime = 5 * time.Minute

type draft struct {
	Action string          `json:"action"`
	Target string          `json:"target"`
	Value  json.RawMessage `json:"value"`
}

// Proposal has a runner-generated ID that is never sent back to the model.
// The draft is immutable and a replacement always gets a different ID.
type Proposal struct {
	ID string `json:"id"`
	draft
	expires time.Time `json:"-"`
}

func canonicalPlainName(name string) bool {
	n, err := protocol.ParseName(name)
	return err == nil && !n.Agent && n.Template == "" && n.Is(name)
}

func canonicalGroup(name string) bool {
	if len(name) > protocol.MaxName || !strings.HasPrefix(name, "@") {
		return false
	}
	// As core reads a group: one mount prefix at most, on the owner.
	owner, group, personal := strings.Cut(name[1:], "/")
	return canonicalPlainName(owner) && (!personal || canonicalPlainName(group) && !strings.Contains(group, ":"))
}

func decodeDraft(raw json.RawMessage) (draft, error) {
	var d draft
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 12<<10 || dec.Decode(&d) != nil || len(d.Value) == 0 {
		return d, errors.New("Ask AI received an invalid proposal.")
	}
	switch d.Action {
	case "agent-description":
		n, err := protocol.ParseName(d.Target)
		if err != nil || !n.Agent || !n.Is(d.Target) {
			return d, errors.New("An agent description proposal needs a canonical agent name.")
		}
		var description string
		if d.Value[0] != '"' || json.Unmarshal(d.Value, &description) != nil || len(description) > 2000 {
			return d, errors.New("An agent description proposal needs text of at most 2000 bytes.")
		}
		d.Value, _ = json.Marshal(description)
	case "group-members":
		if !canonicalGroup(d.Target) {
			return d, errors.New("A group membership proposal needs a canonical group name.")
		}
		var members []string
		if d.Value[0] != '[' || json.Unmarshal(d.Value, &members) != nil || len(members) > 100 {
			return d, errors.New("A group membership proposal needs a list of at most 100 members.")
		}
		seen := make(map[string]bool, len(members))
		for _, member := range members {
			n, err := protocol.ParseName(member)
			if !canonicalGroup(member) && (err != nil || !n.Is(member) || (!n.Agent && n.Template != "")) {
				return d, errors.New("A group membership proposal needs canonical member names.")
			}
			if seen[member] {
				return d, errors.New("A group membership proposal cannot repeat a member.")
			}
			seen[member] = true
		}
		d.Value, _ = json.Marshal(members)
	case "user-status":
		if !canonicalPlainName(d.Target) {
			return d, errors.New("A user status proposal needs a canonical user name.")
		}
		var status string
		if json.Unmarshal(d.Value, &status) != nil || (status != "active" && status != "inactive") {
			return d, errors.New("A user status proposal needs active or inactive.")
		}
	default:
		return d, errors.New("Ask AI does not support that proposed action. Use the corresponding Web Face page.")
	}
	return d, nil
}

func (s *Session) currentProposal(id string, take bool) *Proposal {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.proposal
	if p == nil || s.state() != Ready || !time.Now().Before(p.expires) {
		s.proposal = nil
		return nil
	}
	if id != "" && p.ID != id {
		return nil
	}
	if take {
		s.proposal = nil
	}
	return p
}
