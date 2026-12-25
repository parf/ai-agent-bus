package app

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"testing"
)

// kills is how many times the shared process is killed; one message goes to each
// session right after each kill. 60 with two sessions is the 120 of J253.
var kills = flag.Int("kills", 4, "hard kills of the backend in TestAHardKillLosesNoMessageAndRepeatsNone")

// lastBackend is the process that serves the sessions now: the log keeps every start.
func (w *world) lastBackend() int {
	log, _ := os.ReadFile(w.place.Log())
	all := started.FindAllStringSubmatch(string(log), -1)
	if len(all) == 0 {
		return 0
	}
	pid, _ := strconv.Atoi(all[len(all)-1][2])
	return pid
}

// A message that reaches the bus in the instant the shared process dies goes to
// the next one, and the connector, which lives on, shows it once.
func TestAHardKillLosesNoMessageAndRepeatsNone(t *testing.T) {
	w := newWorld(t)
	one, two := w.sessions()
	both := []*claude{one, two}
	for _, c := range both {
		w.send(c.name, "first, for "+c.name)
		c.sees("first, for " + c.name)
	}
	lost := 0
	for round := range *kills {
		pid := w.lastBackend()
		until(t, "a backend reads both inboxes", func() bool {
			for _, c := range both {
				if readers, _ := w.inbox(c.name); readers != 1 {
					return false
				}
			}
			return true
		})
		check(t, syscall.Kill(pid, syscall.SIGKILL))
		for _, c := range both {
			w.send(c.name, fmt.Sprintf("kill %d, for %s.", round, c.name))
		}
		until(t, "another backend", func() bool { now := w.lastBackend(); return now != pid && alive(now) })
		for _, c := range both {
			w.send(c.name, fmt.Sprintf("after %d, for %s.", round, c.name))
			c.sees(fmt.Sprintf("after %d, for %s.", round, c.name))
			if len(c.pushed(fmt.Sprintf("kill %d, for %s.", round, c.name))) == 0 {
				lost++
			}
		}
	}
	twice := 0
	for _, c := range both {
		for round := range *kills {
			if n := len(c.pushed(fmt.Sprintf("kill %d, for %s.", round, c.name))); n > 1 {
				twice++
			}
		}
	}
	t.Logf("%d messages sent in the instant of a kill: %d lost, %d shown twice", *kills*len(both), lost, twice)
	if lost != 0 || twice != 0 {
		t.Errorf("of %d messages sent in the instant of a kill, %d were lost and %d shown twice", *kills*len(both), lost, twice)
	}
}
