# Development team

📌 **TL;DR:** Run `./.ai-team/start-agents.sh` from the repository to start the whole team and CEO. Existing live windows are kept.

## Commands

```sh
.ai-team/start-agents.sh             # start all missing team windows and CEO
.ai-team/start-agents.sh --run W2B   # start only W2B (window or bus name)
.ai-team/start-agents.sh --status    # inspect without starting, with the roster
.ai-team/start-agents.sh -r          # the roster only: accounts, usage, state
.ai-team/start-agents.sh --roles     # re-read roles and checkpoints
.ai-team/start-agents.sh --stop      # stop the team except DIR; CEO stays running
.ai-team/start-agents.sh --stop W2B --dry-run   # show what would be stopped
.ai-team/start-agents.sh --hold W2B  # --run skips W2B until --unhold W2B (list in holds.local, untracked)
.ai-team/start-agents.sh --run --hold-full      # also skip windows whose account is at its cap
.ai-team/start-agents.sh --switch W2B claude-5  # new account in the config, applied, W2B restarted
```

`--switch` counts the window up once its bus name has a reader and a newer record time. The check trusts that time, so a concurrent change to the record can fake "up".

Run from a graphical session with Kitty, or select its remote-control socket with `--to`. The team uses the configured `#tmux-sessions/ab-dvp@parf.us` instance.

## Files

- [Launcher configuration](ab-dvp-v2-config.json) names windows, commands and their working directories.
  Each window's account is its `env.AB_ACCOUNT` (`claude-1`..`claude-5`, `codex`, `glm`, or `none`), the only place it is named;
  [launch.sh](launch.sh) turns it into the launcher and adds it to the description. The file is the
  `#tmux-sessions/ab-dvp` Configuration: `agent-bus config '#tmux-sessions/ab-dvp@parf.us' - < .ai-team/ab-dvp-v2-config.json`;
  a changed command takes effect at that window's next start.
- The roster's usage comes from `~/bin/ai-usage -c` when it is installed; without it the usage columns stay blank.
- Tests: `bash .ai-team/tests/start-agents-test.sh` (fakes only; nothing real is started or stopped).
- Each working directory keeps its handoff and checkpoint notes in Git.
- [Team roles](../Plans/Team.v2/README.md#roles) define responsibilities.
- Gate and deployment scripts live here alongside the launcher.
- Secrets, logs, caches, compiled probes and generated test output are ignored.
