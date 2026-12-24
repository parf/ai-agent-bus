# Development team

📌 **TL;DR:** `.ai-team/start-agents.sh --run` starts the CEO, the director (CTO) and the gate in the herdr app, space `agent-bus`. The CEO and the director start everyone else by name, when there is work for them.

## Commands

```sh
.ai-team/start-agents.sh                    # status: roster, accounts, usage, state
.ai-team/start-agents.sh -r                 # the roster only
.ai-team/start-agents.sh --run              # start what is missing of ceo, dir and gate
.ai-team/start-agents.sh --run lead1 w1b    # start these roles; live ones are kept
.ai-team/start-agents.sh --run w1b --fresh  # start in a new session, for an unrelated task
.ai-team/start-agents.sh --stop w1b         # stop a role; the role itself runs this when it is released
.ai-team/start-agents.sh --stop             # stop everyone except ceo, dir and gate
.ai-team/start-agents.sh --hold w2b 2d why  # do not start w2b until then; --unhold w2b releases it
.ai-team/start-agents.sh --switch w2b claude-5   # new account, role restarted; commit the roster
```

Who starts, stops and releases roles: [shared rules § Starting and leaving](../Plans/Team.v2/roles/common.md#starting-and-leaving).

## Files

- [start-agents.sh](start-agents.sh) hands over to the shared engine in `~/src/ai-team`. [roster](roster) names each role's account;
  [team.conf](team.conf) holds names, directories and environment. Account launchers: `~/.config/ai-team/accounts.toml`.
- The former tmux starter is in [archive/tmux-v2](archive/tmux-v2/README.md).
- Handoff and checkpoint notes live [outside the repository](../Plans/Team.v2/roles/common.md#where-notes-live).
- [Team roles](../Plans/Team.v2/README.md#roles) define responsibilities.
- Gate and deployment scripts live here alongside the launcher.
- Secrets, logs, caches, compiled probes and generated test output are ignored.
