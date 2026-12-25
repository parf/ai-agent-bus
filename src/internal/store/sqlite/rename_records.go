package sqlite

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// RenamePlan is one run of rename-record: each agent record given moves to
// the new name beside it, in either of its spellings.
type RenamePlan struct {
	Daemon string            // the daemon's own record, whose configuration names the realm
	Moves  map[string]string // old name to new name
	DryRun bool
}

// spellings is a name's two spellings in the node's realm, bare first, or
// the name alone when it has one: the daemon pairs them, so a rename moves
// and checks both.
func spellings(name, realm string) []string {
	if realm == "" {
		return []string{name}
	}
	n, err := protocol.ParseName(name)
	if err != nil || n.Mount != "" {
		return []string{name}
	}
	switch n.Realm {
	case realm:
		if bare := protocol.WithoutRealm(name, realm); bare != name {
			return []string{bare, name}
		}
	case "":
		if full := name + "@" + realm; protocol.WithoutRealm(full, realm) == name {
			return []string{name, full}
		}
	}
	return []string{name}
}

// RenameRecords gives agent records new names, offline, and moves every
// stored reference to either spelling of the old name through the same
// writer as BareNames. It refuses the whole run, changing nothing, for an old
// name that is no agent's record, the daemon's own or a mounted one; a new
// name that is not a canonical agent name in the node's realm; and a new name
// that either spelling of appears anywhere the writer walks, which also
// refuses a chain or a swap. One transaction; a dry run writes nothing.
func (s *Store) RenameRecords(p RenamePlan) (BareReport, error) {
	rep := BareReport{Moves: map[string]string{}}
	if len(p.Moves) == 0 {
		return rep, errors.New("no record to rename")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return rep, err
	}
	defer tx.Rollback()
	if rep.Realm, err = daemonRealm(tx, p.Daemon); err != nil {
		return rep, err
	}
	var records []storedRecord
	held := map[string]bool{}
	kinds := map[string]string{}
	if err := eachRow(tx, `SELECT name, body FROM records ORDER BY name`, func(r rowScanner) error {
		var x storedRecord
		err := r.Scan(&x.name, &x.body)
		records = append(records, x)
		held[x.name] = true
		return err
	}); err != nil {
		return rep, err
	}
	for _, x := range records {
		var r protocol.Record
		if err := json.Unmarshal([]byte(x.body), &r); err != nil {
			return rep, fmt.Errorf("record %s: %w", x.name, err)
		}
		kinds[x.name] = r.Kind
	}
	olds := make([]string, 0, len(p.Moves))
	for old := range p.Moves {
		olds = append(olds, old)
	}
	sort.Strings(olds)
	var refused []string
	wanted := map[string]string{} // each spelling of a new name, to the old name taking it
	for _, old := range olds {
		to := p.Moves[old]
		on, err := protocol.ParseName(old)
		if err != nil {
			refused = append(refused, fmt.Sprintf("%s: %v", old, err))
			continue
		}
		if on.Mount != "" {
			refused = append(refused, fmt.Sprintf("%s: a mounted name", old))
			continue
		}
		from := spellings(old, rep.Realm)
		why := ""
		var found []string
		for _, o := range from {
			if o == p.Daemon {
				why = "the daemon's own record"
				break
			}
			if kind, ok := kinds[o]; ok {
				found = append(found, o)
				if kind != protocol.KindAgent {
					why = fmt.Sprintf("a %s, not an agent", kind)
				}
			}
		}
		switch {
		case why != "":
		case len(found) == 0:
			why = "no record has this name"
		case len(found) > 1:
			// Two records that are one name: which one the new name means is not the run's to choose.
			why = "both spellings are records, " + strings.Join(found, " and ") + "; remove one first"
		}
		if why != "" {
			refused = append(refused, old+": "+why)
			continue
		}
		n, err := protocol.ParseName(to)
		switch {
		case err != nil:
			refused = append(refused, fmt.Sprintf("%s: %v", to, err))
			continue
		case !n.Agent || n.Mount != "" || n.String() != to:
			refused = append(refused, fmt.Sprintf("%s: not a local agent name as stored; write it as %s", to, n.String()))
			continue
		case n.Realm != "" && n.Realm != rep.Realm:
			refused = append(refused, fmt.Sprintf("%s: outside this node's realm %q; give it bare or with @%s", to, rep.Realm, rep.Realm))
			continue
		}
		into := spellings(to, rep.Realm)
		for _, t := range into {
			if other, dup := wanted[t]; dup {
				rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s and %s both to %s", other, old, t))
			}
			wanted[t] = old
		}
		// Each spelling of the old name moves to the same spelling of the new.
		for i, o := range from {
			rep.Moves[o] = to
			if len(from) == len(into) {
				rep.Moves[o] = into[i]
			}
		}
	}
	if len(refused) != 0 {
		return rep, fmt.Errorf("nothing was changed: %s", strings.Join(refused, "; "))
	}
	// A new name must be free in both spellings everywhere the writer walks:
	// a dry pass of the writer itself over them finds every place.
	probe := BareReport{Moves: map[string]string{}}
	for t := range wanted {
		probe.Moves[t] = "\x00"
	}
	if err := applyMoves(tx, &probe, records, held, func(string) bool { return false }, true); err != nil {
		return rep, err
	}
	for _, c := range probe.Changes {
		rep.Collisions = append(rep.Collisions, fmt.Sprintf("%s holds %s", c.Where, c.From))
	}
	if len(rep.Collisions) != 0 {
		sort.Strings(rep.Collisions)
		return rep, fmt.Errorf("%d places already hold a new name; nothing was changed", len(rep.Collisions))
	}
	err = applyMoves(tx, &rep, records, held, func(string) bool { return false }, p.DryRun)
	if errors.Is(err, errTaken) {
		return rep, fmt.Errorf("%d new names are already taken; nothing was changed", len(rep.Collisions))
	}
	if err != nil {
		return rep, err
	}
	if p.DryRun {
		return rep, nil
	}
	return rep, tx.Commit()
}
