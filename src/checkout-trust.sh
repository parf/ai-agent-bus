#!/bin/sh
# Repair only the paths Ask AI executes from a development checkout.
set -eu

fail() {
    printf 'checkout trust: %s\n' "$*" >&2
    return 1
}

secure_directory() {
    if [ -L "$1" ]; then
        fail "refusing a symbolic link at $1"
        return 1
    fi
    if [ "$(find -P "$1" -prune -type d -user "$uid" -print)" != "$1" ]; then
        fail "$1 must be a directory owned by the checkout login"
        return 1
    fi
    chmod go-w -- "$1"
}

secure_file() {
    if [ -L "$1" ]; then
        fail "refusing a symbolic link at $1"
        return 1
    fi
    if [ "$(find -P "$1" -prune -type f -user "$uid" -links 1 -print)" != "$1" ]; then
        fail "$1 must be a regular file owned by the checkout login with only one hard link"
        return 1
    fi
    chmod go-w -- "$1"
}

normalize_checkout() {
    # Secure each parent before inspecting or changing any of its children.
    secure_directory . || return
    secure_directory src || return
    secure_directory src/mcp || return
    secure_file src/mcp/server.ts || return
    secure_directory src/launchers || return
    secure_file src/launchers/launcher.ts || return
    for path in src/checkout-trust.sh src/checkout-trust-hook.sh src/agent-bus-runner src/agent-bus; do
        if [ -e "$path" ] || [ -L "$path" ]; then
            secure_file "$path" || return
        fi
    done
}

install_hook_file() (
    tmp=$(mktemp .git/hooks/.agent-bus-hook.XXXXXXXX) || exit
    trap 'rm -f "$tmp"' EXIT
    install -m 0755 "$1" "$tmp" && mv -f "$tmp" "$2"
)

check_hook_config() {
    # Git can read additional repo-controlled files even when hooksPath is
    # unset today. Do not install hooks if those files could override them.
    if git config --local --no-includes --get-all extensions.worktreeConfig >/dev/null; then
        fail "extensions.worktreeConfig is set; the installer cannot protect the per-worktree Git config"
        return 1
    elif [ "$?" -ne 1 ]; then
        fail "could not read extensions.worktreeConfig"
        return 1
    fi
    if git config --local --no-includes --get-regexp '^include(if\..*)?\.path$' >/dev/null; then
        fail "repository Git config has include.path or includeIf; the installer cannot protect included files"
        return 1
    elif [ "$?" -ne 1 ]; then
        fail "could not check repository Git config includes"
        return 1
    fi
    if origins=$(git config --show-origin --get-all core.hooksPath); then
        origin=$(printf '%s\n' "$origins" | cut -f1 | tail -n 1)
        fail "existing core.hooksPath is set in $origin; add 'sh src/checkout-trust.sh .' to the checkout's Git hooks"
        return 1
    elif [ "$?" -ne 1 ]; then
        fail "could not read Git hook configuration"
        return 1
    fi
    return 0
}

install_hooks() {
    # A linked worktree shares the hooks but must never manage them.
    secure_directory . || return
    if [ ! -d .git ] && [ ! -L .git ]; then return 0; fi
    normalize_checkout || return
    secure_directory .git || return
    secure_file .git/config || return
    check_hook_config || return
    if [ ! -e .git/hooks ] && [ ! -L .git/hooks ]; then
        mkdir -m 0755 .git/hooks || return
    fi
    secure_directory .git/hooks || return
    hooks="post-merge post-checkout post-rewrite post-index-change post-commit"
    marker="# Managed by Agent Bus checkout trust."
    for name in $hooks; do
        hook=.git/hooks/$name
        if [ -L "$hook" ] || { [ -e "$hook" ] && { [ ! -f "$hook" ] || ! grep -Fxq "$marker" "$hook"; }; }; then
            fail "keeping existing $hook; add 'sh src/checkout-trust.sh .' to the existing development hooks"
            return 1
        fi
    done
    # The hook entry points run this protected copy even after Git has just
    # populated the checkout's tracked scripts under a permissive umask.
    helper=.git/hooks/agent-bus-checkout-trust
    if [ -L "$helper" ] || { [ -e "$helper" ] && [ ! -f "$helper" ]; }; then
        fail "refusing an unsafe existing helper at $helper"
        return 1
    fi
    install_hook_file src/checkout-trust.sh "$helper" || return
    for name in $hooks; do
        install_hook_file src/checkout-trust-hook.sh ".git/hooks/$name" || return
    done
    printf '%s\n' "checkout trust: protected .git, .git/hooks and .git/config from group and other writes"
}

uid=$(id -u)
if [ "$uid" -eq 0 ]; then
    fail "refusing to run as root; use the non-root checkout owner"
    exit 1
fi
case $# in
    1) cd -P "$1"; normalize_checkout ;;
    2) [ "$1" = --install ] || exit 2; cd -P "$2"; install_hooks ;;
    *) exit 2 ;;
esac
