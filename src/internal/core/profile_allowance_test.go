package core

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/parf/ai-agent-bus/internal/protocol"
)

// allowanceFixture is the profile fixture on a clock the test moves, with
// alice already bound to a GitHub login: one signed-in fetch spent, cached.
func allowanceFixture(t *testing.T) (*Bus, *trackingGithub, *time.Time) {
	t.Helper()
	d := &trackingGithub{}
	b := githubProfileFixture(t, d)
	now := time.Unix(1000, 0)
	b.clock = func() time.Time { return now }
	if _, err := b.SetUser("owner@h", protocol.User{Name: "alice@h", GithubUser: "alice"}, false); err != nil {
		t.Fatal(err)
	}
	if d.count() != 1 {
		t.Fatalf("binding a login fetched %d times, want 1", d.count())
	}
	return b, d, &now
}

func busyFor(t *testing.T, err error) time.Duration {
	t.Helper()
	var busy *directoryBusy
	if !errors.As(err, &busy) || !errors.Is(err, ErrDirectoryBusy) {
		t.Fatalf("want the lookup allowance's refusal, got %v", err)
	}
	return busy.RetryAfter()
}

func TestASignedInProfileReadIsCachedLikeAnEnrolmentLookup(t *testing.T) {
	b, d, now := allowanceFixture(t)
	for i := 0; i < 3; i++ {
		if _, err := b.RefreshGithub("owner@h", "alice@h"); err != nil {
			t.Fatal(err)
		}
	}
	if d.count() != 1 {
		t.Fatalf("three refreshes inside the cache time fetched %d times in all, want the 1 from the login change", d.count())
	}
	if len(b.directoryFetches) != 1 {
		t.Fatalf("cache hits spent the allowance: %d counted, want 1", len(b.directoryFetches))
	}
	*now = now.Add(directoryLookupTTL)
	if _, err := b.RefreshGithub("owner@h", "alice@h"); err != nil {
		t.Fatal(err)
	}
	if d.count() != 2 || len(b.directoryFetches) != 2 {
		t.Fatalf("a refresh after the cache time made %d fetches and counted %d, want 2 and 2", d.count(), len(b.directoryFetches))
	}
}

func TestAFullAllowanceRefusesARefreshWithoutAFetchAndLetsALoginChangeThroughUnobserved(t *testing.T) {
	b, d, now := allowanceFixture(t)
	// Signed-in callers may use the whole allowance: fill it with login changes.
	for i := 1; i < directoryLookupLimit; i++ {
		if _, err := b.SetUser("owner@h", protocol.User{Name: "bob@h", Email: "bob@example.com", GithubUser: fmt.Sprintf("bob%d", i)}, false); err != nil {
			t.Fatal(err)
		}
	}
	if d.count() != directoryLookupLimit {
		t.Fatalf("signed-in callers fetched %d times, want the whole allowance of %d", d.count(), directoryLookupLimit)
	}
	*now = now.Add(directoryLookupTTL + time.Minute)
	before := userNamed(t, b, "alice@h")

	_, err := b.RefreshGithub("owner@h", "alice@h")
	if after := busyFor(t, err); after != directoryLookupWindow-directoryLookupTTL-time.Minute {
		t.Fatalf("the wait must run to the oldest counted fetch leaving the hour, got %s", after)
	}
	if d.count() != directoryLookupLimit {
		t.Fatalf("an over-budget refresh reached the provider: %d fetches, want %d", d.count(), directoryLookupLimit)
	}
	if got := userNamed(t, b, "alice@h"); !got.GithubProfileAt.Equal(before.GithubProfileAt) || got.GithubUser != before.GithubUser {
		t.Fatalf("a refused refresh changed the user: %+v, was %+v", got, before)
	}

	// The login is the Administrator's to set; provider metadata is decoration.
	got, err := b.SetUser("owner@h", protocol.User{Name: "alice@h", GithubUser: "alice-renamed"}, false)
	if err != nil {
		t.Fatalf("a full allowance refused a valid login change: %v", err)
	}
	if got.GithubUser != "alice-renamed" || !got.GithubProfileAt.IsZero() {
		t.Fatalf("an over-budget login change must store the login with no observed profile: %+v", got)
	}
	if d.count() != directoryLookupLimit {
		t.Fatalf("an over-budget login change reached the provider: %d fetches, want %d", d.count(), directoryLookupLimit)
	}
}

func TestEnrolmentIsHeldToItsShareSoASignedInRefreshStillFetches(t *testing.T) {
	b, d, now := allowanceFixture(t)
	for i := 0; i < directoryAnonymousLimit; i++ {
		if _, err := b.Challenge(fmt.Sprintf("newcomer%d@github", i)); err != nil {
			t.Fatal(err)
		}
	}
	spent := 1 + directoryAnonymousLimit
	_, err := b.Challenge("one-too-many@github")
	if after := busyFor(t, err); after != directoryLookupWindow {
		t.Fatalf("enrolment past its share must wait for its own oldest fetch, got %s", after)
	}
	if d.count() != spent {
		t.Fatalf("enrolment past its share reached the provider: %d fetches, want %d", d.count(), spent)
	}

	// The rest of the allowance is still there for a signed-in caller.
	*now = now.Add(directoryLookupTTL)
	if _, err := b.RefreshGithub("owner@h", "alice@h"); err != nil {
		t.Fatalf("enrolment's share being full refused a signed-in refresh: %v", err)
	}
	if d.count() != spent+1 {
		t.Fatalf("the signed-in refresh made %d fetches in all, want %d", d.count(), spent+1)
	}
	if _, err := b.SetUser("owner@h", protocol.User{Name: "bob@h", Email: "bob@example.com", GithubUser: "bob"}, false); err != nil {
		t.Fatal(err)
	}
	if d.count() != directoryLookupLimit {
		t.Fatalf("the allowance should now be full at %d fetches, got %d", directoryLookupLimit, d.count())
	}

	// The whole allowance spent: nobody fetches, signed in or not.
	*now = now.Add(directoryLookupTTL)
	_, err = b.RefreshGithub("owner@h", "alice@h")
	if after := busyFor(t, err); after != directoryLookupWindow-2*directoryLookupTTL {
		t.Fatalf("a full allowance must wait for the oldest fetch of all, got %s", after)
	}
	busyFor(t, func() error { _, err := b.Challenge("late@github"); return err }())
	if d.count() != directoryLookupLimit {
		t.Fatalf("a full allowance still reached the provider: %d fetches, want %d", d.count(), directoryLookupLimit)
	}
}
