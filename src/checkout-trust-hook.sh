#!/bin/sh
# Git starts post hooks at the worktree root. Shared hooks skip linked worktrees.
if [ -d .git ] && [ ! -L .git ]; then
    /bin/sh .git/hooks/agent-bus-checkout-trust . >/dev/null 2>&1 || :
fi
exit 0
