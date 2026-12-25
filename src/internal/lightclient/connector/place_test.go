package connector

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/parf/ai-agent-bus/internal/lightclient/link"
)

// Nothing is started here: the places are this account's own.
func TestTheLaunchersReleaseSaysWhichBackendASessionHas(t *testing.T) {
	old, err := link.DefaultPlace()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{Command: []string{"/bin/ab", "client-backend"}}
	// 0.0.1 is not this program's: it is what a fork has after an update, and
	// what its parent has had since before.
	for release, want := range map[string]string{"0.0.1": old.Dir + "-0.0.1", "": old.Dir} {
		place, command, err := c.place(release)
		if err != nil || place.Dir != want || !slices.Equal(command, []string{"/bin/ab", "client-backend", "--dir=" + want}) {
			t.Errorf("%q: %v %q, %v", release, place, command, err)
		}
	}
	for _, release := range []string{"/x", "../x", "1/../../x", ".", "a b", "1\n"} {
		if place, _, err := c.place(release); err == nil {
			t.Errorf("%q gives %v", release, place)
		}
	}
	trial := filepath.Join(t.TempDir(), "trial")
	c = Config{Place: link.Place{Dir: trial}, Command: []string{"/bin/ab", "client-backend", "--dir=" + trial}}
	for _, release := range []string{"", "0.0.1", "/x"} {
		if place, command, err := c.place(release); err != nil || place.Dir != trial || !slices.Equal(command, c.Command) {
			t.Errorf("a given place: %v %q, %v", place, command, err)
		}
	}
}
