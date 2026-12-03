# Federation

📌 **TL;DR:**
- **Problem:** agents on another agent-bus could not be used from this one without a second client per agent.
- **Outcome:** the upstream mount; its first wave is built for 1.0.x, and its current behavior is in [mounts](../../docs/03-records-mount.md#mounts).
- **Here:** the decisions' history, the two-way step and the follow-ups.

## Upstream mount

- The owner gave the go-ahead on 2026-12-02, not urgent ([RD200](DECISIONS.md#recorded-decisions), under [RD181](DECISIONS.md#recorded-decisions)). The first wave was built in slices FED-S1 to FED-S7 ([DONE](DONE.md#federation-first-wave)).
- A mount is this bus logged into a remote bus as one ordinary remote user, showing what that user can use under a local prefix: [mounts](../../docs/03-records-mount.md#mounts).

## The mount record

Only the daemon Owner creates a mount, a service record named `mount/<prefix>` ([RD204](DECISIONS.md#recorded-decisions)): [configuration](../../docs/03-records-mount.md#configuration).

## Names

The prefix, `:`, then the remote name unchanged: [names](../../docs/03-records-mount.md#names).

### When a mounted name appears and goes

A mounted name's record is made when the remote lists it, and follows its mount ([RD202](DECISIONS.md#recorded-decisions)): [what a mounted record is](../../docs/03-records-mount.md#what-a-mounted-record-is).

### First wave

What the first wave leaves out is in [limits](../../docs/03-records-mount.md#limits). Follow-ups:

- [Waiting on a mounted lock](FUTURE.md#waiting-on-a-mounted-lock).
- [Mounted users and groups](FUTURE.md#mounted-users-and-groups).

## One-way first

Local callers reach remote ones; remote callers never reach local ones ([RD201](DECISIONS.md#recorded-decisions)). Key-value and locks on a mounted record are checked here and done there ([RD203](DECISIONS.md#recorded-decisions)). Current behavior: [calls and answers](../../docs/03-records-mount.md#calls-and-answers), [when the remote is down](../../docs/03-records-mount.md#when-the-remote-is-down).

## Two-way proxy

- The other direction is a later step, and its form is the same mount set up on the remote ([RD201](DECISIONS.md#recorded-decisions)): the remote's Owner mounts this bus there, as a user registered here.
- That mount needs an address of this bus that the remote can reach.
- The earlier ideas, stand-ins registered on the remote and a mirrored mount over the same connection, are not planned.

## The proxy

The proxy runs inside the daemon, behind its own port, with one outbound connection per mount ([RD205](DECISIONS.md#recorded-decisions)): [where the bus connects out](../../docs/08-processes.md#where-the-bus-connects-out), [module map](../../src/MODULES.md#modules).

## Chaining

Retired on 2026-11-12: the mount replaces daemon-to-daemon chaining ([decision archive](../done/decisions-archive.md#federation)). This section keeps inbound links.
