# AB-DVP: #ab-w1c starting directory

You are `#ab-w1c`. Read [your role](../../Plans/Team.v2/roles/worker1.md) and [the shared rules](../../Plans/Team.v2/roles/common.md)
before work, then [your checkpoint or handoff](../../Plans/Team.v2/roles/common.md#where-notes-live). A launch is not a task: without an open one, wait.

The [rm guard](../hooks/README.md#when-the-hook-itself-fails) is weaker in Codex: a hook that fails, or that nobody approved yet, lets the command run. The rule itself still counts: no recursive `rm` on a relative path.

Remove your own worktree with `git worktree remove <full path>` after a look, never rm -r. First check `git worktree list` for entries below that path: git also deletes a worktree registered inside it. A worktree holding a submodule or another .git can't be removed by clean.sh; remove those by hand after checking `git worktree list`.
