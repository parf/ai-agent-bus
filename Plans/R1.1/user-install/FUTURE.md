# User install: future

📌 **TL;DR:** Follow-up not in the first cut.

## Follow-up

- 💤 UIF.1 Migrate a user install to the root install, keeping data and records
- 💤 UIF.2 Linux per-user install: `systemd --user` unit, data in `~/.local/state/agent-bus`, lingering for life past logout
- 💤 UIF.3 Windows per-user install
- 💤 UIF.4 Start the daemon on demand from the CLI or API when the socket is absent (user mode); the first cut has only the explicit `setup --user-install start`
- 💤 UIF.5 Let setup select a different loopback Web Face port for a user install
