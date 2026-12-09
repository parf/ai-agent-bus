package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// maxName is the longest a name may be, the # and the realm included.
const maxName = 64

// realmBus is the part of the Owner's connection the automatic runner names
// need.
type realmBus interface {
	call(method, path string, body any) (int, []byte, error)
}

// automaticRealm is the realm of a person's runner name: "" for a bare
// name. A runner already registered, bare or under whatever realm, is kept
// and reused: a second record would be a second identity and orphan the
// first one's token. Two or more are refused by name; none is created bare,
// which the bus pairs with its own realm (docs/01-identity-and-authority.md#names).
// suffix is "-user" for the user-account runner.
func automaticRealm(bus realmBus, person, suffix string) (string, error) {
	return runnerRealm(bus, "#runner/"+person+suffix, person)
}

// runnerName is a runner's bus name: base bare, or in realm.
func runnerName(base, realm string) string {
	if realm == "" {
		return base
	}
	return base + "@" + realm
}

// runnerRealm is automaticRealm for the runner named base that belongs to
// person.
func runnerRealm(bus realmBus, base, person string) (string, error) {
	code, out, err := bus.call("GET", "/ls?kind=agent", nil)
	if err != nil || code != http.StatusOK {
		return "", fmt.Errorf("list the runners of %s: %d %v", person, code, err)
	}
	var rows []struct{ Name, Owner string }
	if err := json.Unmarshal(out, &rows); err != nil {
		return "", fmt.Errorf("list the runners of %s: %w", person, err)
	}
	var found, realms []string
	for _, r := range rows {
		if r.Owner != person {
			continue
		}
		// The rest is the realm alone: #runner@a@b is local runner@a, not
		// the host runner's, and a realm never holds an @.
		if r.Name == base {
			found, realms = append(found, r.Name), append(realms, "")
		} else if rest, ok := strings.CutPrefix(r.Name, base+"@"); ok && !strings.Contains(rest, "@") {
			found, realms = append(found, r.Name), append(realms, rest)
		}
	}
	switch len(found) {
	case 0:
		// A name is at most 64 characters (docs/01-identity-and-authority.md#names).
		if len(base) > maxName {
			return "", fmt.Errorf("%s is %d characters, over the %d a name may have, and it is not shortened", base, len(base), maxName)
		}
		return "", nil
	case 1:
		return realms[0], nil
	}
	return "", fmt.Errorf("%s has more than one runner record (%s); remove all but one before installing", person, strings.Join(found, ", "))
}
