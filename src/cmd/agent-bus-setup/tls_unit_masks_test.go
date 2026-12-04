package main

import (
	"regexp"
	"strings"
	"testing"
)

// What each filesystem-view directive of the daemon unit hides from the
// daemon, per systemd.exec(5). A directive that hides nothing has no paths.
var unitViewDirectives = map[string][]string{
	"ProtectSystem=strict": nil, // read-only, still readable
	"ProtectHome=yes":      {"/home", "/root", "/run/user"},
	"PrivateTmp=yes":       {"/tmp", "/var/tmp"},
	"ReadWritePaths":       nil,
}

// A directive of these families changes what the daemon can see or reach.
var unitViewDirective = regexp.MustCompile(`^(Protect|Private|Inaccessible|ReadOnly|ReadWrite|NoExec|Exec.*Paths|Temporary|Root|Bind|Mount|ProcSubset|Extension)`)

// The mask list setup checks carried TLS against is written by hand beside the
// unit. It must name every path the unit setup renders hides, or setup would
// keep a TLS directory the rewritten daemon cannot read.
func TestTLSMasksCoverEveryPathTheDaemonUnitHides(t *testing.T) {
	unit := unitFor("/usr/local/lib/agent-bus/current/agent-busd", "127.0.0.1:6767", "fixture@h", []string{"alice"}, "/etc/agent-bus/tls")
	masked := map[daemonTLSMask]bool{}
	for _, m := range linuxDaemonTLSMasks {
		masked[m] = true
	}
	rendered := map[string]bool{}
	seen := 0
	for _, line := range strings.Split(unit, "\n") {
		key, _, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") || !unitViewDirective.MatchString(key) {
			continue
		}
		seen++
		hidden, known := unitViewDirectives[line]
		if !known {
			hidden, known = unitViewDirectives[key]
		}
		if !known {
			t.Fatalf("the daemon unit has %q, which this test does not classify: say what it hides, and mask those paths in linuxDaemonTLSMasks", line)
		}
		rendered[line] = true
		for _, root := range hidden {
			if !masked[daemonTLSMask{root, line}] {
				t.Errorf("the daemon unit's %s hides %s, which linuxDaemonTLSMasks does not name", line, root)
			}
		}
	}
	if seen < 3 {
		t.Fatalf("read only %d filesystem-view directive(s) from the daemon unit:\n%s", seen, unit)
	}
	for _, m := range linuxDaemonTLSMasks {
		if !rendered[m.setting] {
			t.Errorf("linuxDaemonTLSMasks names %s for %s, which the daemon unit does not set", m.setting, m.root)
		}
	}
}
