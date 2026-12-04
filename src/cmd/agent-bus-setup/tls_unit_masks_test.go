package main

import (
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func maskDriftFixtureUnit() string {
	return unitFor("/usr/local/lib/agent-bus/current/agent-busd", "127.0.0.1:6767", "fixture@h", list{"alice", "bob"}, "/etc/agent-bus/tls")
}

func TestDaemonUnitMatchesBeforeFilesystemViewRefactor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux daemon unit with Linux socket paths")
	}
	// Captured from unitFor at bf8354d6c, before moving the directives.
	const want = `[Unit]
Description=agent-bus: registry, broker and MCP server for agents
After=network.target

[Service]
Type=simple
# The account, never root and never whoever ran setup.
User=agent-busd
Group=agent-busd
WorkingDirectory=/var/lib/agent-bus/daemon
StateDirectory=agent-bus/daemon
# 0700, stated: systemd re-applies its own default to a StateDirectory on
# every start, so leaving it out silently widens the home setup made 0700.
StateDirectoryMode=0700
RuntimeDirectory=agent-bus
# 0711: everyone walks through to their own socket, nobody reads the rest.
RuntimeDirectoryMode=0711
ExecStart=/usr/local/lib/agent-bus/current/agent-busd --addr 127.0.0.1:6767 --socket /run/agent-bus/bus.sock --db /var/lib/agent-bus/daemon/agent-bus.db --log-dir /var/log/agent-bus --owner fixture@h --syslog --user alice --user bob --tls-dir /etc/agent-bus/tls --ssh-keys /var/lib/agent-bus/daemon/.ssh/authorized_keys --ssh-token /usr/local/lib/agent-bus/current/agent-bus-token
Restart=on-failure
RestartSec=2
# One capability, declared rather than taken: a per-account socket has to be
# handed to its account. The supervisor keeps it and no child inherits it —
# docs/08-processes.md#why-the-supervisor-holds-cap_chown
AmbientCapabilities=CAP_CHOWN
CapabilityBoundingSet=CAP_CHOWN
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/agent-bus/daemon /var/log/agent-bus

[Install]
WantedBy=multi-user.target
`
	if got := maskDriftFixtureUnit(); got != want {
		t.Fatalf("rendered daemon unit changed:\n--- before\n%s--- now\n%s", want, got)
	}
}

// Catch any filesystem-view directive added to the template outside the table.
var unitViewDirective = regexp.MustCompile(`^(Protect|Private|Inaccessible|ReadOnly|ReadWrite|NoExec|Exec.*Paths|Temporary|Root|Bind|Mount|ProcSubset|Extension)`)

func TestDaemonUnitRendersTheSharedFilesystemView(t *testing.T) {
	var view strings.Builder
	for line := range strings.SplitSeq(maskDriftFixtureUnit(), "\n") {
		key, _, ok := strings.Cut(line, "=")
		if ok && unitViewDirective.MatchString(key) {
			view.WriteString(line)
			view.WriteByte('\n')
		}
	}
	if got := view.String(); got != linuxDaemonUnitView {
		t.Fatalf("rendered filesystem view differs from the shared view:\n--- shared\n%s--- rendered\n%s", linuxDaemonUnitView, got)
	}
}

func TestTLSMasksCoverEveryPathTheDaemonUnitHides(t *testing.T) {
	// Pin the existing TLS refusal roots independently of the unit bytes.
	want := []daemonTLSMask{
		{"/home", "ProtectHome=yes"},
		{"/root", "ProtectHome=yes"},
		{"/run/user", "ProtectHome=yes"},
		{"/tmp", "PrivateTmp=yes"},
		{"/var/tmp", "PrivateTmp=yes"},
	}
	if !slices.Equal(linuxDaemonTLSMasks, want) {
		t.Fatalf("TLS masks changed: got %v, want %v", linuxDaemonTLSMasks, want)
	}
}
