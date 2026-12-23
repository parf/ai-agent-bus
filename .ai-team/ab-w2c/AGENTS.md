# AB-DVP: #ab-w2c starting directory

You are `#ab-w2c`. Read [your role](../../Plans/Team.v2/roles/worker2.md) and [the shared rules](../../Plans/Team.v2/roles/common.md)
before work, then the checkpoint or handoff in this directory. A launch is not a task: without an open one, wait.

The [rm guard](../hooks/README.md#when-the-hook-itself-fails) is weaker in Codex: a hook that fails, or that nobody approved yet, lets the command run. The rule itself still counts: no recursive `rm` on a relative path.
