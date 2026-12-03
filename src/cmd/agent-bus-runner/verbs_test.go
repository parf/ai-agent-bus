package main

import (
	"strings"
	"testing"

	"github.com/parf/ai-agent-bus/internal/askai"
)

func TestRunnerHelpListsDispatchVerbs(t *testing.T) {
	r := &runner{name: "#runner/test"}
	all := map[string]bool{}
	public := map[string]bool{}
	seen := map[string]bool{}
	for _, verb := range runnerVerbs {
		if seen[verb.name] {
			t.Errorf("dispatch lists %q twice", verb.name)
		}
		seen[verb.name] = true
		// The asks and Ask AI's internal protocol are absent from the
		// runner's body-command help. Status has both forms.
		if verb.call == nil || verb.name == askai.Verb {
			continue
		}
		all[verb.name] = true
		if !verb.managing {
			public[verb.name] = true
		}
	}

	for _, tc := range []struct {
		name string
		help string
		want map[string]bool
	}{
		{"manager", r.help(true), all},
		{"caller", r.help(false), public},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			for _, line := range strings.Split(tc.help, "\n") {
				synopses, ok := strings.CutPrefix(line, "- ")
				if !ok {
					continue
				}
				for _, synopsis := range strings.Split(synopses, ", ") {
					if fields := strings.Fields(synopsis); len(fields) > 0 {
						names = append(names, fields[0])
					}
				}
			}
			checkHelpVerbs(t, tc.want, names)
		})
	}

	t.Run("program", func(t *testing.T) {
		_, after, ok := strings.Cut(runnerUsage, "\nBUS COMMANDS\n")
		if !ok {
			t.Fatal("program help has no BUS COMMANDS section")
		}
		commands, _, _ := strings.Cut(after, "\n\n")
		var names []string
		for _, line := range strings.Split(commands, "\n") {
			if fields := strings.Fields(line); len(fields) > 0 {
				names = append(names, strings.Split(fields[0], "|")...)
			}
		}
		checkHelpVerbs(t, all, names)
	})
}

func checkHelpVerbs(t *testing.T, want map[string]bool, names []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, name := range names {
		if !want[name] {
			t.Errorf("help lists %q without a matching dispatch verb for this audience", name)
		}
		if seen[name] {
			t.Errorf("help lists %q twice", name)
		}
		seen[name] = true
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("help omits dispatch verb %q", name)
		}
	}
}
