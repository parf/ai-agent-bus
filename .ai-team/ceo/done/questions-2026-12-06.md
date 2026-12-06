# Questions for the owner

> Archived 2026-12-06: the questions moved to [R1.1 owner items](../../../Plans/R1.1/QUESTIONS.md#owner-items-2026-12-06).

📌 **TL;DR:** Everything that waits on parf, as of 2026-12-06 16:15. Answer here or in Telegram with the ID and the option, for example "Q465 🌟".
Each question's full form stays in its owning plan's QUESTIONS file. This page indexes them.

## Decisions

| ID | Question | Recommended (🌟) | Full text |
|---|---|---|---|
| Q465 | What happens to an Agent's tokens when its Owner changes? | Revoke them when the transfer commits. The new Owner issues a new token, so expect a short pause in service | [R1 Q465](../../../Plans/R1.1/QUESTIONS.md#Q465) |
| J107 | After a host reboot, nothing restarts the team windows and nothing reports them down (11-03: 2.6 days down) | A user systemd unit that starts `#tmux-sessions/ab-dvp` at boot. This is a host change | [J107](../../../Plans/issues/2026-11/2026-11-05.md) |
| Q402 | Should `git-install.sh` refresh the bundled agents in a person's user runner? Today I sync them by hand | Re-install the pack packages as that person and leave their own agents alone. Allow opting out with a flag | [R1.2 Q402](../../../Plans/R1.1/QUESTIONS.md#Q402) |
| Q425 | MCP revision 2026-07-28: Claude push and Codex tools break on it | Stay on the current revision and check the clients again at each release | [R1.2 Q425](../../../Plans/R1.1/QUESTIONS.md#Q425) |
| — | smoke-gate maintainers for the director and the leads, so they can clear a stuck lock without parf | Add them. You run the one config command; the record is yours | — |
| — | A separate OS user for the team windows, so they stop running as parf | Low priority: keep parf for now | — |

## T-76: server install on `ssh agent-bus` (AlmaLinux)

This waits for a release with Ask AI tested. You can answer all five at once with "T-76 all 🌟".

| ID | Question | Recommended (🌟) |
|---|---|---|
| Q444 | Realm of the new node | `agent-bus`, the hostname |
| Q445 | How people reach the web face | `127.0.0.1:6780` through SSH forwarding |
| Q446 | New ports | None: the daemon, web and mdhouse listen on loopback only |
| Q447 | Directory mdhouse serves | `$HOME/notes` |
| Q448 | Who may use mdhouse | Set up mdhouse logins before it starts: the host has five interactive accounts |

[Full text](../../../Plans/R1.1/QUESTIONS.md#t-76-server-install)

## Steps only you can take

| When | Step |
|---|---|
| ~19:00 today | Daemon restart and deploy of T-107, T-108 and J212 |
| R1.1 release step | On the Mac: the T-89 darwin archive build (needs your ssh login), UI.6 on a non-admin Mac account, MACP1 cases (a second Mac user and a login with a dot in it, you log in and out), and the T-74 checks |

## Later

Open questions for later releases, with no deadline: [R1.2](../../../Plans/R1.2/QUESTIONS.md#open-questions), [R1.3](../../../Plans/R1.3/QUESTIONS.md), [R2.0](../../../Plans/R2.0-Future/QUESTIONS.md), [Team v2](../../../Plans/Team.v2/QUESTIONS.md).
