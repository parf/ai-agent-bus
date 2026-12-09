#!/usr/bin/env bash
# Start a team window's AI runtime on the account its configuration names in AB_ACCOUNT.
# The window's account lives only there: this map turns it into the launcher, so a command never
# names ab-claude, ab-codex, ab-opencode or an account flag itself (start-agents.sh refuses one that does).
#
#   AB_ACCOUNT=claude-4 launch.sh --restart --tag ab-dvp --descr Worker-2b ...   # runs ab-claude -4 ...
#   AB_ACCOUNT=claude-4 launch.sh --which                                       # prints: ab-claude -4
#
# Every other argument passes through unchanged, except that --descr gains ", account <AB_ACCOUNT>".
set -euo pipefail

account=${AB_ACCOUNT:-}
case $account in
    claude-1) launcher=(ab-claude) ;;
    claude-[2-5]) launcher=(ab-claude "-${account#claude-}") ;;
    codex) launcher=(ab-codex) ;;
    glm) launcher=(ab-opencode) ;;
    *) echo "launch: AB_ACCOUNT '$account' is not an AI account (claude-1..5, codex, glm)" >&2; exit 64 ;;
esac

if [[ ${1:-} == --which ]]; then
    printf '%s\n' "${launcher[*]}"
    exit 0
fi

args=()
while (($#)); do
    case $1 in
        --descr)
            (($# >= 2)) || { echo 'launch: --descr needs a value' >&2; exit 64; }
            args+=(--descr "$2, account $account"); shift 2 ;;
        --descr=*) args+=("$1, account $account"); shift ;;
        *) args+=("$1"); shift ;;
    esac
done
exec "${launcher[@]}" "${args[@]}"
