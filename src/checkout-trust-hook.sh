#!/bin/sh
# Managed by Agent Bus checkout trust.
# Git runs these post hooks at the worktree root. Shared hooks skip linked worktrees.
if [ -d .git ] && [ ! -L .git ]; then
    if ! why=$(/bin/sh .git/hooks/agent-bus-checkout-trust . 2>&1); then
        printf '%s\n' "$why" | sed -n '1p' >&2
    fi
fi
exit 0
