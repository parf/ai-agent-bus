#!/bin/bash
# After a deploy, put the agents that run outside the runner on the new code:
#  1. every standalone agent unit (first line "# agent-bus standalone: ", written by
#     src/agents/standalone/install.py) gets try-restart, so a running one restarts
#     and a stopped or disabled one stays as it is; an unmarked unit is never touched;
#  2. each person's user-runner pack packages (a package with support/agents/VERSION
#     in ~/.local/share/agent-bus/agent.d) that differ from this checkout's build are
#     reinstalled as that person (setpriv), by the checkout's package.sh, then listed
#     again to confirm. git-install.sh's user-runner refresh, which runs after this,
#     restarts each runner on the new bytes. --no-package-refresh only names them.
#     The person's own agents (no marker, or no checkout agent of that name) are
#     never touched; a leftover <name>.new.* or <name>.old.* staging tree is named,
#     never listed as a package and never removed.
# Root never opens a path under a home: the person lists their packages' hashes and
# runs the reinstall. A failed reinstall keeps the old tree (package-tree.sh).
# Exits 1, after trying everything, if a restart failed or a package is stale.
#
# Test seams, honoured only with AB_TEST=1, which a deploy never sets: AB_UNIT_DIR,
# AB_SYSTEMCTL, AB_PASSWD (a passwd-format file instead of `getent passwd`),
# AB_AS_PERSON=direct (list and reinstall as the caller with the person's HOME, not
# through setpriv), AB_LIST_CAP (bytes). Root with AB_TEST=1 against the real unit
# directory is refused.
set -u
src=$(cd "$(dirname "$0")" && pwd -P)
unit_dir=/etc/systemd/system systemctl=systemctl passwd='' as_person='' cap=$((4 * 1024 * 1024))
refresh=yes
for a in "$@"; do case $a in
    --no-package-refresh) refresh=no ;;
    *) echo "unknown option: $a" >&2; exit 2 ;;
esac; done
if [ "${AB_TEST:-}" = 1 ]; then
    unit_dir=${AB_UNIT_DIR:-$unit_dir} systemctl=${AB_SYSTEMCTL:-$systemctl} passwd=${AB_PASSWD:-}
    as_person=${AB_AS_PERSON:-} cap=${AB_LIST_CAP:-$cap}
    if [ "$(id -u)" = 0 ] && [ "$unit_dir" = /etc/systemd/system ]; then
        echo "refused: AB_TEST=1 is for tests; root against /etc/systemd/system never takes it" >&2
        exit 2
    fi
fi
marker='# agent-bus standalone: '
userpkgs=.local/share/agent-bus/agent.d
failed=0

shopt -s nullglob
for file in "$unit_dir"/*.service; do
    [ -f "$file" ] && [ ! -L "$file" ] || continue
    IFS= read -r first <"$file" || [ -n "$first" ] || continue
    [[ $first == "$marker"* ]] || continue
    unit=${file##*/}
    if "$systemctl" try-restart -- "$unit"; then
        echo "$unit restarted if it was running"
    else
        echo "warning: standalone $unit did not restart; run: systemctl try-restart $unit" >&2
        failed=1
    fi
done

# One line per file of each pack package: "<package> <sha256> <relative path>", and
# "!leftover <dir>" for a staging tree package-tree.sh left behind ("!" is never a
# package name). Runs as the person, in their home; prints nothing when there is no
# agent.d. `*/` never matches a dot name, so ".", ".." and hidden directories are
# never packages.
# shellcheck disable=SC2016
list='cd "$HOME/'"$userpkgs"'" 2>/dev/null || exit 0
for p in */; do
    p=${p%/}
    case $p in *.new.*|*.old.*) echo "!leftover $p"; continue ;; esac
    [ -f "$p/support/agents/VERSION" ] && [ ! -L "$p" ] || continue
    (cd "$p" && find . -type f ! -path "*/__pycache__/*" -print0 | sort -z | xargs -0r sha256sum) | sed "s|^|$p |"
done'

checkout_agent() { # name -> the checkout agent directory that packages it
    local d
    for d in "$src/agents/$1" "$src/agents/standalone/$1"; do
        [ -x "$d/package.sh" ] && { echo "$d"; return 0; }
    done
    return 1
}

work=$(mktemp -d "$src/../tmp/git-install-agents.XXXXXX" 2>/dev/null || mktemp -d)
trap 'rm -rf "$work"' EXIT
as_person() { # seconds uid gid home command... : bounded, as the person, with only HOME and PATH
    local secs=$1 uid=$2 gid=$3 home=$4; shift 4
    if [ "$as_person" = direct ]; then
        HOME=$home timeout "$secs" "$@"
    else
        timeout "$secs" setpriv --reuid="$uid" --regid="$gid" --init-groups env -i HOME="$home" PATH=/usr/bin:/bin "$@"
    fi
}

list_packages() { # person uid gid home -> $work/list; 0 when it may be compared
    # Bounded: a huge agent.d or a hung home must not stall the deploy.
    as_person 60 "$2" "$3" "$4" sh -c "$list" </dev/null | head -c $((cap + 1)) >"$work/list"
    local rc=${PIPESTATUS[0]}
    if [ "$(stat -c %s "$work/list")" -gt "$cap" ]; then
        echo "warning: $1's user-runner package listing is over $cap bytes; not compared" >&2
    elif [ "$rc" = 124 ]; then
        echo "warning: listing $1's user-runner packages timed out; not compared" >&2
    elif [ "$rc" != 0 ]; then
        echo "warning: could not list $1's user-runner packages; not compared" >&2
    else
        return 0
    fi
    return 1
}

stale() { # name listing -> 0 when a file the checkout ships is missing or differs
    local want mine
    want=$(cd "$work/$1" && find . -type f ! -path '*/__pycache__/*' -print0 | sort -z | xargs -0r sha256sum)
    mine=$(awk -v n="$1" '$1 == n { sub(/^[^ ]+ /, ""); print }' <<<"$2")
    # Extra files are the person's.
    [ -n "$(comm -23 <(sort <<<"$want") <(sort <<<"$mine"))" ]
}

accounts=$(if [ -n "$passwd" ]; then cat "$passwd"; else getent passwd; fi)
while IFS=: read -r person _ uid gid _ home shell; do
    [ "$uid" -ge 1000 ] 2>/dev/null && [ "$uid" -lt 60000 ] && [ -d "$home" ] || continue
    case $shell in */nologin|*/false) continue ;; esac
    list_packages "$person" "$uid" "$gid" "$home" || { failed=1; continue; }
    have=$(cat "$work/list")
    [ -n "$have" ] || continue
    while IFS=' ' read -r tag left; do
        [ "$tag" = '!leftover' ] || continue
        echo "warning: $person has a leftover package staging tree ~/$userpkgs/$left; as $person remove it" >&2
        failed=1
    done <<<"$have"
    reinstalled=() refreshed=()
    while IFS= read -r name; do
        [[ $name =~ ^[a-z0-9][a-z0-9._-]*$ ]] || continue
        dir=$(checkout_agent "$name") || continue
        if [ ! -d "$work/$name" ]; then
            "$dir/package.sh" "$work/$name" </dev/null >/dev/null 2>&1 || { echo "warning: could not build $name to compare $person's copy" >&2; failed=1; continue; }
        fi
        stale "$name" "$have" || continue
        manual="as $person run: $dir/package.sh ~/$userpkgs/$name"
        if [ "$refresh" = no ]; then
            echo "warning: $person's user-runner package $name differs from this checkout's build; $manual" >&2
            failed=1
        # timeout sends TERM only, never -k: package.sh's trap removes its staging
        # tree and keeps the old one.
        elif as_person 120 "$uid" "$gid" "$home" "$dir/package.sh" "$home/$userpkgs/$name" </dev/null >/dev/null 2>"$work/err"; then
            reinstalled+=("$name")
        else
            echo "warning: could not refresh $person's user-runner package $name ($(head -c 200 "$work/err" | head -1)); $manual" >&2
            failed=1
        fi
    done < <(cut -d' ' -f1 <<<"$have" | sort -u)
    [ "${#reinstalled[@]}" != 0 ] || continue
    # Confirm from the person's own listing that the new bytes are in place.
    if list_packages "$person" "$uid" "$gid" "$home"; then
        have=$(cat "$work/list")
        for name in "${reinstalled[@]}"; do
            if stale "$name" "$have"; then
                echo "warning: $person's user-runner package $name still differs after its refresh; as $person run: $(checkout_agent "$name")/package.sh ~/$userpkgs/$name" >&2
                failed=1
            else
                refreshed+=("$name")
            fi
        done
    else
        failed=1
    fi
    [ "${#refreshed[@]}" = 0 ] || echo "$person's user-runner packages refreshed: ${refreshed[*]}"
done <<<"$accounts"
exit "$failed"
