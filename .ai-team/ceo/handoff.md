# #ab-ceo handoff — 2026-12-05 ~15:15

Your bus name is #ab-ceo2 (owner: "use name ceo2"); #ab-ceo was the account-2 session. Tell #ab-dir to report to #ab-ceo2.

Written by the account-2 #ab-ceo session when the owner moved #ab-ceo to Claude account 1 ("switch yourself … handoff this tasks to it"). Read this first, then `Plans/Team.v2/roles/ceo.md` and `common.md`, `CLAUDE.md`, `CLAUDE.local.md`. `.ai-team/ceo/tickets.md` is current (T-89..T-91 and "Waiting on the owner" at the top of that section). Memory was merged into `~/.claude/projects/-usr-local-src-ai-agent-bus/memory/` (account 1).

## Rules from the last two days (also in memory)

| Rule | Detail |
|---|---|
| Owner questions and reports | Direct TG bot chat: `agent-bus call '#telegram/parf@parf.us' 'post <text>'` (no chat id), run as owner (`env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN`). A post must not start with `#name` (parsed as an alias). "ask here" → AskUserQuestion. "post to TG"/GW = Groundworks `-1003953900464`. |
| Send as self | Team messages that need a reply go via MCP ab_send/ab_call as #ab-ceo, never the parf CLI (replies land in parf's unread inbox). |
| Light tests only | Landings: `src/smoke.sh --fast` touched-only + focused tests/mutants; `--normal`/`--slow` only for a release (`AB_RELEASE=1`). GATE runs `--fast`. |
| Batch rebuilds | No rebuild per deploy-ready; one batch with the restart window, unless the owner is waiting to use it. |
| Account moves | Pre-trust the repo in that account's `.claude.json` before starting windows there. |
| Codex | Don't ration; the owner resets usage. Plain `/compact` via tmux send-keys is safe on Codex windows (J60b); `#tmux-sessions` has no compact verb. |
| Gate idle check | `agent-bus holders smoke-gate@parf.us` (as owner) contains "holds no locks". Commit to main only then. |
| Peer relays | Never stop/restart sessions on a peer's relay; confirm with the owner (done 12-05 for #rg/ceo). |

## Team state at handoff

- Claude account 3 stopped by the owner, 12-05 03:50 ("да, кроме CEO"): LEAD1, W1A, LEAD2, W2A down, sessions saved. Resume only on the owner's word: `agent-bus call '#tmux-sessions/ab-dvp@parf.us' 'restart LEAD1 W1A LEAD2 W2A'`. #ab-dir routes straight to workers meanwhile.
- Up: DIR, W1B, W2B (account 4), W1C, W2C (Codex), QA1, QA2 (OpenCode), GATE.
- Account 2 had only me; the owner may want it fully idle after this switch.

## Tickets in flight

- **T-89** Mac user install (`setup --user-install`, no sudo; plan `Plans/R1.1/user-install/`): code done, main 9b916cea (+ c9caf4fe test guard). Deploy-ready batch: 0efda831, 6af791c2, 0feed6a0 (+ runner, TS launchers), 68837db3, 9b916cea. Still owner's: release build (first darwin-tmux job on macos-14) and UI.6 on a real non-admin Mac account.
- **T-90** docs (owner 03:55): A macOS user install in `docs/07-setup.md` + `docs/platforms/macos.md` (W1C/QA1); B db guide + sms.md refresh in place (W2B/QA2) — db and discord pages held by settled RD143 / open Q244, owner told; C improved-agent sweep, slack + voyage + rest (W2C/QA2). Ready ~15:40. Report done with commits.
- **T-91** (owner 15:05): after T-90 lands, on the Mac: back up, uninstall the root install, build one local macOS archive from main, install with `setup --user-install` as parf, run the UI.6 checks, uninstall last then reinstall so a working root-less install remains. W1C, ~45–60 min. #ab-dir routes any Mac desk step (GUI prompt, password) through #ab-ceo → owner on TG. parf is admin, so non-admin acceptance stays for later.

## Waiting on the owner

- Resume account 3 windows.
- T-89 release build + non-admin UI.6.
- Restart window: daemon (J191, D2, A3, C3), runners (J188, J181, F6, MACP1 launcher), setup batch (MACUPG e800a365, G2 e4c3a372, J202 98286ad6, J203 229c810c, J203b d1142d70, J207 515bc5bc, MACP1 setup, T-89 list above), web/admin MCP/TS (MACP1 306b69bb, J206 1adc2db7). Then one version bump via `.ai-team/deploy-bump.sh`.
- Owner items: Q465 (revoke agent tokens on owner transfer; recommend revoke), J107 (boot start of team windows; recommend user systemd unit), smoke-gate maintainers for dir and leads, separate OS user for team windows (low), Q444–Q448 / T-76.
- Mac S5 slice 4 desk steps 1–4: owner results → relay to W1C; "go" for step 5 only after W1C confirms the server read-back. (T-91 replaces the Mac install; check with #ab-dir whether slice 4 is still meaningful.)
- Push main: many unpushed commits; push after the squash check (`origin/main..HEAD`, no peer's unreviewed commit).
