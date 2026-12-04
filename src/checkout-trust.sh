#!/bin/sh
# Repair only the paths Ask AI executes from a development checkout.
set -eu

normalize_checkout() {
    for path in . src src/launchers src/launchers/launcher.ts src/checkout-trust.sh src/checkout-trust-hook.sh src/agent-bus-runner src/agent-bus; do
        if [ -L "$path" ]; then
            echo "checkout trust: refusing a symbolic link at $path" >&2
            return 1
        fi
    done
    chmod go-w . src src/launchers src/launchers/launcher.ts || return
    for path in src/checkout-trust.sh src/checkout-trust-hook.sh src/agent-bus-runner src/agent-bus; do
        if [ -f "$path" ]; then chmod go-w "$path" || return; fi
    done
}

install_hooks() {
    # A linked worktree shares these hooks but must never manage them.
    [ -d .git ] && [ ! -L .git ] || return 0
    if git config --get core.hooksPath >/dev/null; then
        echo "checkout trust: existing core.hooksPath is set; add 'sh src/checkout-trust.sh .' to its post-merge, post-checkout and post-rewrite hooks" >&2
        return 1
    fi
    if [ -L .git/hooks ] || [ -L .git/config ]; then
        echo "checkout trust: refusing a symbolic link at .git/hooks or .git/config" >&2
        return 1
    fi
    for name in post-merge post-checkout post-rewrite; do
        hook=.git/hooks/$name
        if [ -L "$hook" ] || { [ -e "$hook" ] && ! cmp -s src/checkout-trust-hook.sh "$hook"; }; then
            echo "checkout trust: keeping existing $hook; add 'sh src/checkout-trust.sh .' to the existing development hooks" >&2
            return 1
        fi
    done
    normalize_checkout || return
    # Protect the hooks and their lookup, from the outer directory in.
    chmod go-w .git || return
    if [ -L .git/hooks ] || [ -L .git/config ]; then
        echo "checkout trust: refusing a symbolic link at .git/hooks or .git/config" >&2
        return 1
    fi
    mkdir -p .git/hooks || return
    chmod go-w .git/hooks .git/config || return
    # A merge can replace tracked source files while using umask 002. Hook
    # entry points use this protected copy of the build's normalizer.
    helper=.git/hooks/agent-bus-checkout-trust
    if [ -L "$helper" ]; then
        echo "checkout trust: refusing a symbolic link at $helper" >&2
        return 1
    fi
    install -m 0755 src/checkout-trust.sh "$helper" || return
    for name in post-merge post-checkout post-rewrite; do
        hook=.git/hooks/$name
        if [ ! -x "$hook" ]; then
            install -m 0755 src/checkout-trust-hook.sh "$hook" || return
        fi
    done
    printf '%s\n' "checkout trust: protected .git, .git/hooks and .git/config from group and other writes"
}

case $# in
    1) cd "$1"; normalize_checkout ;;
    2) [ "$1" = --install ] || exit 2; cd "$2"; install_hooks ;;
    *) exit 2 ;;
esac
