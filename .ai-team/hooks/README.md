# The rm guard

📌 **TL;DR:** `rm-guard` is a hook for team roles that refuses a recursive `rm` that can miss its folder, and says what to run instead.
It stops slips and isn't a boundary: [the cleanup rule](../../Plans/Team.v2/roles/common.md#worktree-cleanup) counts with or without it.
It works only in a role whose settings name it.

## What it does

| A recursive `rm` on | |
|---|---|
| a relative path or a bare pattern | refused |
| a target with a variable other than `$HOME`, `$(...)` or backticks in it | refused: its value can't be seen |
| your own `tmp/ab-<role>-…` in the repository, by full path | allowed |
| anything else in the repository: `.git`, `src/`, `tmp/` itself, another role's folder | refused |
| a folder that holds the repository, up to `/` | refused |
| a pattern that can match one of those | refused |
| a pattern with a `/` after it, such as `x*/` | refused: it can go through a link |
| a home directory itself, or `*` in it | refused |
| `ab-dvp-notes` or `ab-dvp-rollback` in `~/.local/state/`, anything below them, or a folder that holds them | refused; `rm` of one file there is allowed |
| the session's scratchpad or any other full path | allowed |

Your role comes from the folder the session started in, `.ai-team/<role>/`. When that is unknown, nothing in the repository is allowed.
In Codex it is the folder the command runs in, so run the removal from your start folder.

Three habits it will stop most often:

- **A variable:** `rm -rf "$W"` after `W=$(mktemp -d)` is refused, wherever the folder is. Print the path, then write it out in full. A scratch folder outside the repository is fine that way.
- **A folder without your role's full name:** yours must be named `tmp/ab-<role>-…`. `tmp/w2a-T134` does not count as `ab-w2a`'s.
- **`git clean` with `-d` or `-x`, and `find … -delete`:** they are judged like a recursive `rm` of the folder they start in, so give it as a full path: `git -C <full path> clean -fd`, `find <full path> … -delete`.

It also reads `bash -c`, `eval`, `sudo`, `xargs`, `find -exec`, `$(...)`, and text piped into a shell. It does not see an `rm` inside a script file, in `ssh`, `su -c` or `watch`, or a deletion by another program. A command over 256 KiB is refused.
It does not look inside your own folder either: `.ai-team/clean.sh` is the one that refuses a worktree with another checkout in it.

## Turn it on for a role

Turning it on is the director's decision, one role at a time. Add this to the role's own file, never to a user's settings or the repository's top folder:

| Runtime | File | Roles |
|---|---|---|
| Claude | `.ai-team/<folder>/.claude/settings.json` | `ceo`, `dir`, `ab-lead1`, `ab-lead2`, `ab-w1a`, `ab-w1b`, `ab-w2a`, `ab-w2b` |
| Codex | `.ai-team/<folder>/.codex/hooks.json` | `ab-w1c`, `ab-w2c` |
| OpenCode | `.ai-team/<folder>/opencode.json` | `ab-qa1`, `ab-qa2` |

Keep what the file already holds: `ab-w2a` has one.

```json
{"hooks": {"PreToolUse": [{"matcher": "Bash|Monitor", "hooks": [
  {"type": "command", "command": "${CLAUDE_PROJECT_DIR}/../hooks/rm-guard", "args": [], "timeout": 5}
]}]}}
```

For Codex, use the matcher `Bash`, leave out `args` and write the full path of `rm-guard`. Codex skips the hook until the role's user has approved it once with `/hooks`, and again after the entry changes.

For OpenCode 2, add this line to the file and restart the session. The path counts from that file:

```json
"plugins": ["../hooks/opencode"]
```

[The plugin](opencode/index.js) has no rule of its own: it sends each command to `rm-guard`, for the folder the session started in, and refuses what the guard refuses. It looks at every tool call that has a `command`, and at the command of a job that is being scheduled.

The guard does not see:

- OpenCode's patch tool, which changes and deletes files without a command;
- a scheduled job of type `code`: its script is not read when the job is made.

## When the hook itself fails

Tried with Claude Code 2.1.357, Codex 0.180.0 and OpenCode 2.6.3. The guard blocks by itself when it can't read its input. The table is for a hook that can't do even that: it crashed, was missing, or hung past its `timeout`; for Claude it was also killed:

| Setting | Then the command |
|---|---|
| Claude, no `onFailure` | runs |
| Claude, `"onFailure": "block"` | is blocked, with the reason |
| Codex | runs: the hook is weaker there |
| OpenCode | runs, after 5 s at most, and a line that starts with `rm-guard:` goes to the server's log |
| OpenCode, `"plugins": [{"package": "../hooks/opencode", "options": {"onFailure": "block"}}]` | is blocked, with the reason |

Start without `onFailure`. Add it after the trial. Then a broken hook blocks every shell command of that role, so know the switch below first.

## Turn it off

- **All roles at once:** `touch .ai-team/hooks/off.local` in the main checkout. The next command already passes. Delete the file to turn it back on.
- **One role, or a guard that doesn't start:** take the entry out of that role's file. A role with a blocked shell can do this with its file editing tool.
- **One Claude start:** `--settings '{"disableAllHooks": true}'`.

## Tests

```sh
python3 .ai-team/tests/rm-guard-test.py             # every refused and allowed case; it runs no rm
python3 .ai-team/tests/rm-guard-test.py --mutants   # each mutant must fail its case
python3 .ai-team/tests/rm-guard-opencode-test.py    # the same cases through the OpenCode plugin; needs bun; also takes --mutants
```
