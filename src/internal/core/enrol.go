package core

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/protocol"
)

// Enrolment, in two steps, because fetching a public key is not
// authentication: the bus says what it wants signed, and the newcomer proves
// it holds the private half of a key the directory publishes for that login.
// See docs/01-identity-and-authority.md#registration.

// How long a challenge is worth answering. Short: it is one round trip on the
// same host, and an unanswered one is a name somebody is trying to take.
const challengeLife = 2 * time.Minute

type challenge struct {
	name    string
	login   string
	keys    []string
	profile ports.DirectoryProfile
	at      time.Time
}

// Directories says which realms are backed by a directory, and what verifies
// a signature. A realm that has one can only be entered by enrolling — that
// is the whole point, and it is what stops a name being claimed by whoever
// asks first (docs/01-identity-and-authority.md#ownership).
func (b *Bus) Directories(dirs map[string]ports.Directory, sigs ports.Signatures) {
	b.mu.Lock()
	defer b.unlock()
	b.dirs, b.sigs = dirs, sigs
	b.directoryCache = nil
	b.profileCache = nil
	b.directoryEpoch++
	b.github = nil
	for _, directory := range dirs {
		if provider, ok := directory.(ports.ProfileDirectory); ok {
			b.github = provider
			break
		}
	}
	b.pending = map[string]challenge{}
}

// ProfileDirectory selects the trusted source for optional public profile
// metadata. It is deliberately separate from Directories: reading a GitHub
// login's public profile must not make the github realm directory-backed, and
// therefore must not change how names in that realm are registered.
func (b *Bus) ProfileDirectory(directory ports.ProfileDirectory) {
	b.mu.Lock()
	defer b.unlock()
	b.github = directory
	b.profileCache = nil
	b.directoryEpoch++
}

// Challenge starts an enrolment: it looks the login up, keeps what it found,
// and hands back the nonce to sign. The directory facts are held with the
// challenge so that the proof and imported profile use what was published
// when the question was asked, not whatever is published when it comes back.
func (b *Bus) Challenge(name string) (string, error) {
	n, err := protocol.ParseName(name)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrBadName, err)
	}
	b.mu.Lock()
	if _, user := b.users[n.String()]; user && !b.userActive(n.String()) {
		b.unlock()
		return "", ErrInactive
	}
	dir, backed := b.dirs[n.Realm]
	b.unlock()
	if !backed {
		return "", fmt.Errorf("%w: nothing backs the realm %q, so there is nothing to prove", ErrEnrol, n.Realm)
	}
	entry, err := b.lookupDirectory(n.Realm, n.Local, dir)
	if errors.Is(err, ErrDirectoryBusy) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrEnrol, err)
	}
	if len(entry.Keys) == 0 {
		return "", fmt.Errorf("%w: %s publishes no keys", ErrEnrol, n.Local)
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	nonce := hex.EncodeToString(raw[:])
	b.mu.Lock()
	defer b.unlock()
	b.forget(time.Now())
	b.pending[nonce] = challenge{name: n.String(), login: n.Local, keys: entry.Keys, profile: entry.Profile, at: time.Now()}
	return nonce, nil
}

// Enrol finishes it. The record it writes is **owned by itself**: nobody else
// may re-register over it and nobody else may be handed its credential, which
// is what enrolment is for.
func (b *Bus) Enrol(nonce, signature string) (protocol.Record, error) {
	b.mu.Lock()
	c, waiting := b.pending[nonce]
	sigs := b.sigs
	b.unlock()
	if !waiting || time.Since(c.at) > challengeLife {
		return protocol.Record{}, fmt.Errorf("%w: no challenge is waiting for that answer", ErrEnrol)
	}
	if sigs == nil {
		return protocol.Record{}, fmt.Errorf("%w: nothing here verifies a signature", ErrEnrol)
	}
	if err := sigs.Verify(c.name, nonce, signature, c.keys); err != nil {
		return protocol.Record{}, fmt.Errorf("%w: %s", ErrEnrol, err)
	}
	// Spent whether or not what follows works: a nonce that can be answered
	// twice is a nonce.
	b.mu.Lock()
	delete(b.pending, nonce)
	b.unlock()
	return b.register(protocol.Record{Name: c.name, Kind: protocol.KindUser, Owner: c.name}, true, false, c.profile, nil)
}

// forget drops challenges nobody answered. Caller holds the lock.
func (b *Bus) forget(now time.Time) {
	for k, c := range b.pending {
		if now.Sub(c.at) > challengeLife {
			delete(b.pending, k)
		}
	}
}
