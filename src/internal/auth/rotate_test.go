package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/ports"
	"github.com/parf/ai-agent-bus/internal/store/memory"
)

// A rotation signs the rotated name out of the web page: a session opened on
// the original token before the first rotation, and one opened on it between
// the two, are both gone after the second. Other names keep theirs, an agent
// of the same person included. See docs/02-access.md#token-lifetime.
func TestRotationEndsTheNamesSignIns(t *testing.T) {
	tok, err := testTokens(&brittle{Tokens: memory.NewTokens()}, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := tok.Issue("goes@h")
	before, err := tok.StartSession("goes@h", original)
	if err != nil {
		t.Fatal(err)
	}
	theirs, _ := tok.StartSession("stays@h", "")
	agent, _ := tok.StartSession("#helper@h", "")

	if _, err := tok.Rotate("goes@h"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tok.Principal(before); ok {
		t.Error("a sign-in opened before the rotation still authenticates after it")
	}
	// The original is the previous token now and still signs in.
	between, err := tok.StartSession("goes@h", original)
	if err != nil {
		t.Fatalf("the previous token no longer signs in: %v", err)
	}
	if _, err := tok.Rotate("goes@h"); err != nil {
		t.Fatal(err)
	}
	for what, cred := range map[string]string{"before the first rotation": before, "between the rotations": between} {
		if _, ok := tok.Principal(cred); ok {
			t.Errorf("the sign-in opened %s still authenticates after the second", what)
		}
	}
	for name, cred := range map[string]string{"stays@h": theirs, "#helper@h": agent} {
		if who, ok := tok.Principal(cred); !ok || who != name {
			t.Errorf("rotating goes@h signed %s out", name)
		}
	}

	// An agent's rotation is the same, and leaves its person signed in.
	person, _ := tok.StartSession("goes@h", "")
	if _, err := tok.Rotate("#helper@h"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tok.Principal(agent); ok {
		t.Error("an agent's sign-in survived the agent's rotation")
	}
	if _, ok := tok.Principal(person); !ok {
		t.Error("rotating an agent signed its person out")
	}
}

// Asking for a token without rotating it changes nothing anybody holds.
func TestFetchingATokenEndsNoSignIn(t *testing.T) {
	tok, err := testTokens(&brittle{Tokens: memory.NewTokens()}, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := tok.Issue("keeps@h")
	session, _ := tok.StartSession("keeps@h", first)
	again, err := tok.Issue("keeps@h")
	if err != nil || again != first {
		t.Fatalf("asking again did not read the same token: %v", err)
	}
	if _, ok := tok.Principal(session); !ok {
		t.Error("asking for a token ended a sign-in")
	}
}

// A rotation the store refused is no rotation: the token and the sign-in
// both still work.
func TestRefusedRotationKeepsSignIns(t *testing.T) {
	store := &brittle{Tokens: memory.NewTokens()}
	tok, err := testTokens(store, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := tok.Issue("rotor@h")
	session, _ := tok.StartSession("rotor@h", first)
	store.fail = errors.New("disk is full")
	if _, err := tok.Rotate("rotor@h"); err == nil {
		t.Fatal("a rotation that was not written succeeded")
	}
	if _, ok := tok.Principal(first); !ok {
		t.Error("a refused rotation took the token")
	}
	if _, ok := tok.Principal(session); !ok {
		t.Error("a refused rotation ended the sign-in")
	}
}

// A sign-in is checked again as its session starts: one accepted on a token
// that a rotation has since retired opens nothing. A live token or session of
// the same name does, and another name's credential does not.
func TestSignInOnARetiredCredentialOpensNothing(t *testing.T) {
	tok, err := testTokens(&brittle{Tokens: memory.NewTokens()}, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := tok.Issue("goes@h")
	tok.Rotate("goes@h")
	current, _ := tok.Rotate("goes@h")
	other, _ := tok.Issue("stays@h")

	if _, err := tok.StartSession("goes@h", original); !errors.Is(err, ErrCredentialGone) {
		t.Errorf("a retired token opened a session: %v", err)
	}
	if _, err := tok.StartSession("goes@h", other); !errors.Is(err, ErrCredentialGone) {
		t.Errorf("another name's token opened a session: %v", err)
	}
	live, err := tok.StartSession("goes@h", current)
	if err != nil {
		t.Fatalf("the current token did not sign in: %v", err)
	}
	if _, err := tok.StartSession("goes@h", live); err != nil {
		t.Errorf("a live session did not sign in: %v", err)
	}
	tok.Rotate("goes@h")
	if _, err := tok.StartSession("goes@h", live); !errors.Is(err, ErrCredentialGone) {
		t.Errorf("an ended session opened a session: %v", err)
	}
}

// A session that has gone idle but is not swept yet, and another name's live
// session, both open nothing.
func TestSignInOnAnIdleOrForeignSessionOpensNothing(t *testing.T) {
	tok, err := testTokens(&brittle{Tokens: memory.NewTokens()}, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	tok.Issue("goes@h")
	tok.Issue("stays@h")
	stale, _ := tok.StartSession("goes@h", "")
	theirs, _ := tok.StartSession("stays@h", "")
	tok.sess[stale].seen.Store(time.Now().Add(-IdleLife - time.Minute).UnixNano())
	if _, held := tok.sess[stale]; !held {
		t.Fatal("the idle session was swept, so this is not the unswept case")
	}
	if _, err := tok.StartSession("goes@h", stale); !errors.Is(err, ErrCredentialGone) {
		t.Errorf("an idle session opened a session: %v", err)
	}
	if _, err := tok.StartSession("goes@h", theirs); !errors.Is(err, ErrCredentialGone) {
		t.Errorf("another name's session opened a session: %v", err)
	}
	if _, err := tok.StartSession("stays@h", theirs); err != nil {
		t.Errorf("a live session of the same name did not sign in: %v", err)
	}
}

// Reading or rotating a token for a request is refused when the request's
// credential no longer stands for its caller, for its own name or another,
// and changes nothing; a live one, or none, goes on.
func TestATokenForARetiredCredentialIsRefused(t *testing.T) {
	store := &brittle{Tokens: memory.NewTokens()}
	tok, err := testTokens(store, "owner@h")
	if err != nil {
		t.Fatal(err)
	}
	original, _ := tok.Issue("goes@h")
	tok.Rotate("goes@h")
	current, _ := tok.Rotate("goes@h")
	writes := len(store.put)
	user := ports.CredentialPair{UserID: 1}
	for what, f := range map[string]func(string, ports.CredentialPair) (string, error){
		"read":   tok.IssuePairFor("goes@h", original),
		"rotate": tok.RotatePairFor("goes@h", original),
	} {
		for _, name := range []string{"goes@h", "other@h"} {
			if got, err := f(name, user); !errors.Is(err, ErrCredentialGone) || got != "" {
				t.Errorf("%s of %s on a retired token: %q, %v", what, name, got, err)
			}
		}
	}
	if len(store.put) != writes {
		t.Error("a refused request wrote a credential")
	}
	if who, ok := tok.Principal(current); !ok || who != "goes@h" {
		t.Error("a refused rotation changed the token")
	}
	if got, err := tok.IssuePairFor("goes@h", current)("goes@h", user); err != nil || got != current {
		t.Errorf("a live token could not read its own: %q, %v", got, err)
	}
	if _, err := tok.RotatePairFor("goes@h", "")("goes@h", user); err != nil {
		t.Errorf("a request no credential made could not rotate: %v", err)
	}
}
