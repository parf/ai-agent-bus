# The rm guard

📌 **TL;DR:** `rm-guard` is a hook for team roles that refuses a recursive `rm` that can miss its folder, and says what to run instead.
It stops slips and isn't a boundary: [the cleanup rule](../../Plans/Team.v2/roles/common.md#worktree-cleanup) counts with or without it.
It works only in a role whose settings name it.

## What it does

| A recursive `rm` on | |
|---|---|
| a relative path, `~` or a bare pattern | refused |
| a target with a variable, `$(...)` or backticks in it | refused: its value can't be seen |
| the repository's `tmp/`, the repository, or a folder that holds it | refused |
| a pattern that can match one of those | refused |
| another role's folder in `tmp/`, or one with no role's name | refused |
| your own `tmp/ab-<role>-…`, by full path | allowed |
| the session's scratchpad or any other full path | allowed |

Your role comes from the folder the session started in, `.ai-team/<role>/`. When that is unknown, no folder in `tmp/` is allowed.
In Codex it is the folder the command runs in, so run the removal from your start folder.

It also reads `bash -c`, `eval`, `sudo`, `xargs`, `find -exec` and `$(...)`. It does not see an `rm` inside a script file, `find -delete`, `git clean`, or a deletion by another program.
It does not look inside your own folder either: `.ai-team/clean.sh` is the one that refuses a worktree with another checkout in it.

## Turn it on for a role

Turning it on is the director's decision, one role at a time. Add this to the role's own file, never to a user's settings or the repository's top folder:

| Runtime | File | Roles |
|---|---|---|
| Claude | `.ai-team/<folder>/.claude/settings.json` | `ceo`, `dir`, `ab-lead1`, `ab-lead2`, `ab-w1a`, `ab-w1b`, `ab-w2a`, `ab-w2b` |
| Codex | `.ai-team/<folder>/.codex/hooks.json` | `ab-w1c`, `ab-w2c` |
| OpenCode | none: it needs a plugin of its own, which is not written | `ab-qa1`, `ab-qa2` are not covered |

Keep what the file already holds: `ab-w2a` has one.

```json
{"hooks": {"PreToolUse": [{"matcher": "Bash|Monitor", "hooks": [
  {"type": "command", "command": "${CLAUDE_PROJECT_DIR}/../hooks/rm-guard", "args": [], "timeout": 5}
]}]}}
```

For Codex, use the matcher `Bash`, leave out `args` and write the full path of `rm-guard`. Codex skips the hook until the role's user has approved it once with `/hooks`, and again after the entry changes.

## When the hook itself fails

Tried with Claude Code 2.1.357 and Codex 0.180.0. The hook crashed, was missing, or hung past its `timeout`; for Claude it was also killed:

| Setting | Then the command |
|---|---|
| Claude, no `onFailure` | runs |
| Claude, `"onFailure": "block"` | is blocked, with the reason |
| Codex | runs: the hook is weaker there |

Start without `onFailure`. Add `"onFailure": "block"` after the trial. Then a broken hook blocks every shell command of that role, so know the switch below first.

## Turn it off

- **All roles at once:** `touch .ai-team/hooks/off.local` in the main checkout. The next command already passes. Delete the file to turn it back on.
- **One role, or a guard that doesn't start:** take the entry out of that role's file. A role with a blocked shell can do this with its file editing tool.
- **One Claude start:** `--settings '{"disableAllHooks": true}'`.

## Tests

```sh
python3 .ai-team/tests/rm-guard-test.py             # every refused and allowed case; it runs no rm
python3 .ai-team/tests/rm-guard-test.py --mutants   # each mutant must fail its case
```
