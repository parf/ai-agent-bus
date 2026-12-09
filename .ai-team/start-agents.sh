#!/usr/bin/env bash
# Start the AB-DVP team through #tmux-sessions and open two Kitty tabs: CEO and the team.
set -euo pipefail

team_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
repo_dir=$(git -C "$team_dir" rev-parse --show-toplevel)
config=${AB_DVP_CONFIG:-$team_dir/ab-dvp-v2-config.json}
# The path the configured commands name; tests point it at the copy under test.
launch=${AB_DVP_LAUNCH:-/usr/local/src/ai-agent-bus/.ai-team/launch.sh}
session=AB-DVP
sessions_agent='#tmux-sessions/ab-dvp@parf.us'
run=0
roles=0
stop=0
status=0
roster_only=0
dry_run=0
hold_win=''
unhold_win=''
switch_win=''
switch_to=''
hold_full=0
declare -a selected=()
# Windows --run leaves alone, one name a line; untracked. --hold and --unhold edit it.
holds_file=${AB_DVP_HOLDS:-$team_dir/holds.local}
kitty_socket=${KITTY_LISTEN_ON:-}
kitty_bg_image=${KITTY_BG_IMAGE:-$HOME/.config/kitty/bg/ab.png}
# The caller's own bus name, read before owner() drops it: --stop stops the caller's window last.
caller=${AGENT_BUS_NAME:-}
# The window a bare --stop leaves running: the director, who runs the team. Name it to stop it.
protected=DIR

usage() {
    cat <<'EOF'
Usage: .ai-team/start-agents.sh [--run [WINDOW ...] | --stop [WINDOW ...] | --status | -r | --roles]
                                [--dry-run] [--to KITTY_SOCKET]

Without arguments, start the whole team and CEO. Use --status to inspect without starting.
A WINDOW is a configured window name (W2B) or its bus name (#ab-w2b); case does not matter.

On start:
  1. start missing windows through #tmux-sessions/ab-dvp (never by hand);
  2. open two Kitty tabs: CEO (the #ab-ceo session, unless it is already live)
     and AB-DVP (the team's tmux session; switch windows inside it);
  3. return at once; a detached follow-up waits up to 120 s for every started
     name to have a reader (and sends --roles), logging to tmp/start-agents.log.
An unavailable Kitty socket starts a detached Kitty with remote control
(unix:$XDG_RUNTIME_DIR/ab-dvp-kitty-$UID) and the tabs open inside it, unless
every selected window already runs. Open tabs are kept; live windows are never restarted.

A window's account is its env AB_ACCOUNT in ab-dvp-v2-config.json: claude-1..5, codex,
glm, or none for a window without AI. .ai-team/launch.sh turns it into the launcher,
so a command never names ab-claude, ab-codex, ab-opencode or -N itself.

  --run [WINDOW ...]  Start the team and open the tabs (also the default); with WINDOWs,
                      start only those, and open the CEO tab only when CEO is named
  --status            Show help, Kitty availability, team status and the roster only
  -r, --roster        Show only the roster: each window's account, its usage and state
  --stop [WINDOW ...] Stop team windows through #tmux-sessions (SIGTERM, 10 s to save);
                      no WINDOW = every window except DIR, which stops only when named.
                      The caller's own window stops last. CEO is a tab, not a window
  --roles             Send every team window a message to re-read its role file,
                      Plans/Team.v2/roles/common.md and its checkpoint; sent,
                      not waited for (after --run when both)
  --hold WINDOW       Add WINDOW to .ai-team/holds.local: --run skips it until --unhold
  --unhold WINDOW     Take WINDOW off the hold list
  --hold-full         With --run: also skip windows whose account ai-usage reports at its
                      cap (weekly priority X); without ai-usage, skip nothing and say so
  --switch WINDOW ACCOUNT
                      Set WINDOW's AB_ACCOUNT in the config, apply the config to
                      #tmux-sessions, restart WINDOW and wait for its bus name to get a new
                      reader (AB_SWITCH_VERIFY s, default 60); on any failure the old account
                      is restored, applied, and a restarted window restarted on it. Then
                      commit the config. Refuses CEO, the
                      caller's own window and a launcher that is not installed
  --dry-run           Print what would be started, stopped, opened, sent or written; change nothing
  --to KITTY_SOCKET   Target a Kitty remote-control socket
  -h, --help          Show this help and current team status

Roster usage comes from ~/bin/ai-usage -c when it is installed: percent used, and LEFT
until that window resets. Without it the usage columns stay blank.
EOF
}

die() { local code=$1; shift; echo "start-agents: $*" >&2; exit "$code"; }

while (($#)); do
    case "$1" in
        --run|--stop)
            [[ $1 == --run ]] && run=1 || stop=1
            shift
            while (($#)) && [[ $1 != -* ]]; do selected+=("$1"); shift; done ;;
        --roles) roles=1; shift ;;
        --hold|--unhold)
            (($# >= 2)) && [[ $2 != -* ]] || die 64 "$1 takes a WINDOW"
            [[ $1 == --hold ]] && hold_win=$2 || unhold_win=$2
            shift 2 ;;
        --switch)
            (($# >= 3)) || die 64 '--switch takes WINDOW ACCOUNT, e.g. --switch W2B claude-5'
            switch_win=$2; switch_to=$3; shift 3 ;;
        --hold-full) hold_full=1; shift ;;
        --status) status=1; shift ;;
        -r|--roster) roster_only=1; shift ;;
        --dry-run) dry_run=1; shift ;;
        --to)
            (($# >= 2)) && [[ -n $2 ]] || die 64 '--to requires a Kitty socket'
            kitty_socket=$2
            shift 2
            ;;
        -h|--help) usage; exit 0 ;;
        *) echo "start-agents: unknown option: $1" >&2; usage >&2; exit 64 ;;
    esac
done

edit=$(( ${#hold_win} > 0 || ${#unhold_win} > 0 || ${#switch_win} > 0 ))
if (( ( ${#hold_win} > 0 ) + ( ${#unhold_win} > 0 ) + ( ${#switch_win} > 0 ) + run + stop > 1 )); then
    die 64 '--run, --stop, --hold, --unhold and --switch are exclusive'
fi
if (( ! run && ! stop && ! roles && ! status && ! roster_only && ! edit )); then run=1; fi

for executable in agent-bus jq tmux; do
    command -v "$executable" >/dev/null 2>&1 || die 69 "missing command: $executable"
done

# The owner's own credential: a session's token, name or session file would act as that agent.
# AGENT_BUS_ADDR stays: it selects the daemon, not the identity.
owner() { env -u AGENT_BUS_TOKEN -u AGENT_BUS_NAME -u AGENT_BUS_SESSION_FILE agent-bus "$@"; }
body() { jq -r '.body // empty' 2>/dev/null; }
# A call that starts, stops, opens or sends: printed instead under --dry-run, to the script's own
# output (fd 3), so a caller that silences or captures the call's output still shows it.
exec 3>&1
act() { if (( dry_run )); then printf 'dry-run: %s\n' "$*" >&3; else "$@"; fi; }
# A start or stop through #tmux-sessions: WAIT METHOD [WINDOW ...]; its answer indented.
sessions_call() {
    local wait=$1; shift
    if (( dry_run )); then printf 'dry-run: owner call %s --wait %s %s\n' "$sessions_agent" "$wait" "$*"; return; fi
    owner call "$sessions_agent" --wait "$wait" "$@" | body | sed 's/^/  /'
}

# One pass over the configuration, in config order: window, bus name, account, command.
# A window without AGENT_BUS_NAME (the gate) is known by the name its `agent-bus run` registers.
declare -a windows=() names=()
declare -A bus_of=() account_of=() command_of=()
while IFS=$'\x1f' read -r w n env_name a c; do
    windows+=("$w"); bus_of[$w]=$n; account_of[$w]=$a; command_of[$w]=$c
    [[ -n $env_name ]] && names+=("$env_name")
done < <(jq -r '.windows[] | [.name,
        (.env.AGENT_BUS_NAME // ((.command | capture("agent-bus run '\''(?<n>#[^'\'']+)'\''")?.n) // "")),
        (.env.AGENT_BUS_NAME // ""), (.env.AB_ACCOUNT // ""), .command] | join("\u001f")' "$config")
expected=()
for w in "${windows[@]}"; do [[ -n ${bus_of[$w]} ]] && expected+=("${bus_of[$w]}"); done
expected+=('#ab-ceo')

# Every window names its account; an AI window starts through launch.sh and names no launcher or -N itself.
check_config() {
    local w a c bad=0
    for w in "${windows[@]}"; do
        a=${account_of[$w]}; c=${command_of[$w]}
        case $a in
            none) continue ;;
            claude-[1-5]|codex|glm) ;;
            '') echo "start-agents: config: $w has no env AB_ACCOUNT" >&2; bad=1; continue ;;
            *) echo "start-agents: config: $w has unknown AB_ACCOUNT '$a' (claude-1..5, codex, glm, none)" >&2; bad=1; continue ;;
        esac
        if [[ " $c " != *" $launch "* ]]; then
            echo "start-agents: config: $w ($a) must start through $launch" >&2; bad=1
        elif [[ " $c " =~ [[:space:]](ab-claude|ab-codex|ab-opencode)[[:space:]] || " $c " =~ [[:space:]]-[1-9][[:space:]] ]]; then
            echo "start-agents: config: $w names its launcher or account in its command; AB_ACCOUNT=$a decides it" >&2; bad=1
        fi
    done
    return "$bad"
}
check_config || exit 65

# A WINDOW argument → its configured window name.
resolve_window() {
    local want=${1,,} w
    for w in "${windows[@]}"; do
        [[ ${w,,} == "$want" || ${bus_of[$w],,} == "$want" ]] && { printf '%s\n' "$w"; return 0; }
    done
    return 1
}
declare -a targets=()
open_ceo=1
if ((${#selected[@]})); then
    open_ceo=0
    for s in "${selected[@]}"; do
        if [[ ${s,,} == ceo || ${s,,} == '#ab-ceo' ]]; then
            (( run )) || die 64 '--stop: CEO is a Kitty tab, not a team window; close its tab to stop it'
            open_ceo=1; continue
        fi
        w=$(resolve_window "$s") || die 64 "unknown window '$s'; windows: ${windows[*]}"
        [[ " ${targets[*]} " == *" $w "* ]] || targets+=("$w")    # W2B and #ab-w2b are one window
    done
fi

live_names() { owner ls --tag ab-dvp --json | jq -r '.[] | select((.readers // 0) > 0) | .name' 2>/dev/null || true; }
is_live_name() { grep -qxF -- "$1" <<< "$2" || grep -q -- "^$1@" <<< "$2"; }
missing_names() {
    local live name; live=$(live_names)
    for name in "$@"; do is_live_name "$name" "$live" || printf '%s\n' "$name"; done
}

# ai-usage -c key of an account; none has no usage.
usage_key() { case $1 in claude-1) echo claude ;; none|'') ;; *) echo "$1" ;; esac; }
# Minutes → "41m", "3h14m", "2d20h".
dur() {
    local m=$1
    if (( m < 60 )); then echo "${m}m"
    elif (( m < 1440 )); then echo "$((m / 60))h$((m % 60))m"
    else echo "$((m / 1440))d$((m % 1440 / 60))h"; fi
}
# On a terminal only: usage under 25% green, from 70% yellow, from 90% red; a stopped window dim.
paint() {
    if [[ -t 1 && -z ${NO_COLOR:-} ]]; then
        awk 'BEGIN { G = "\033[32m"; Y = "\033[33m"; R = "\033[31m"; D = "\033[2m"; Z = "\033[0m" }
            NR > 1 { s = $0; out = ""
                while (match(s, /[0-9]+%/)) { p = substr(s, RSTART, RLENGTH - 1) + 0
                    col = p >= 90 ? R : p >= 70 ? Y : p < 25 ? G : ""
                    out = out substr(s, 1, RSTART - 1) col substr(s, RSTART, RLENGTH) (col == "" ? "" : Z)
                    s = substr(s, RSTART + RLENGTH) }
                $0 = out s; if ($0 ~ /stopped *$/) $0 = D $0 Z }
            { print }'
    else
        cat
    fi
}
# ~/bin/ai-usage -c as JSON, only when it is installed; empty when missing, slow, failing or not JSON.
usage_data() {
    local json=''
    if [[ -x $HOME/bin/ai-usage ]]; then
        json=$(timeout "${AB_USAGE_TIMEOUT:-20}" "$HOME/bin/ai-usage" -c 2>/dev/null || true)
        jq -e 'type == "object"' <<< "$json" >/dev/null 2>&1 || json=''
    fi
    printf '%s' "$json"
}
is_held() { [[ -r $holds_file ]] && grep -qxF -- "$1" "$holds_file"; }
# Every window with its account, that account's usage and the window's state.
show_roster() {
    local usage_json live w acct key h hm wk wm state
    usage_json=$(usage_data)
    live=$(live_names)
    if [[ -n $usage_json ]]; then
        echo 'Roster (account from env AB_ACCOUNT; usage % used and LEFT until it resets, from ~/bin/ai-usage -c):'
    else
        echo 'Roster (account from env AB_ACCOUNT; no usage: ~/bin/ai-usage is missing or gave nothing):'
    fi
    {
        printf 'WINDOW\tAGENT\tACCOUNT\t5H\tLEFT\tWEEK\tLEFT\tSTATE\n'
        for w in "${windows[@]}"; do
            acct=${account_of[$w]}; key=$(usage_key "$acct"); h=-; hm=-; wk=-; wm=-
            if [[ -n $usage_json && -n $key ]]; then
                IFS=$'\t' read -r h hm wk wm < <(jq -r --arg k "$key" '.[$k] // {}
                    | [(.["5hr"][0] // "-"), (.["5hr"][1] // "-"), (.weekly[0] // "-"), (.weekly[1] // "-")]
                    | map(tostring) | @tsv' <<< "$usage_json" 2>/dev/null || printf -- '-\t-\t-\t-\n')
                [[ $h =~ ^[0-9]+$ ]] && h="$h%"; [[ $hm =~ ^[0-9]+$ ]] && hm=$(dur "$hm")
                [[ $wk =~ ^[0-9]+$ ]] && wk="$wk%"; [[ $wm =~ ^[0-9]+$ ]] && wm=$(dur "$wm")
            fi
            state=stopped
            [[ -n ${bus_of[$w]} ]] && is_live_name "${bus_of[$w]}" "$live" && state=live
            is_held "$w" && state="$state, held"
            printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$w" "${bus_of[$w]:--}" "$acct" "$h" "$hm" "$wk" "$wm" "$state"
        done
    } | column -t -s $'\t' | sed 's/^/  /' | paint
}

if (( roster_only )); then show_roster; exit 0; fi

# --hold and --unhold: the hold list, rewritten whole beside itself and renamed in.
if [[ -n $hold_win || -n $unhold_win ]]; then
    w=$(resolve_window "$hold_win$unhold_win") || die 64 "unknown window '$hold_win$unhold_win'; windows: ${windows[*]}"
    flag=--hold; [[ -n $hold_win ]] || flag=--unhold
    if (( dry_run )); then   # reads only, so it never waits on the lock
        if [[ -n $hold_win ]] && is_held "$w"; then echo "$w is already held."; exit 0; fi
        if [[ -n $unhold_win ]] && ! is_held "$w"; then echo "$w is not held."; exit 0; fi
        [[ -n $hold_win ]] && echo "dry-run: add $w to $holds_file" || echo "dry-run: remove $w from $holds_file"
        exit 0
    fi
    # Writers take an exclusive lock on the list's directory, so two edits never lose one another.
    dir=$(dirname "$holds_file")
    [[ -d $dir ]] || die 69 "$flag: the hold list's directory $dir does not exist; nothing changed"
    exec 9<"$dir" && flock --wait 30 9 || die 75 "$flag: could not lock $dir within 30 s; nothing changed"
    if [[ -n $hold_win ]] && is_held "$w"; then echo "$w is already held."; exit 0; fi
    if [[ -n $unhold_win ]] && ! is_held "$w"; then echo "$w is not held."; exit 0; fi
    tmp=$(mktemp "$holds_file.XXXXXX")
    { [[ -r $holds_file ]] && grep -vxF -- "$w" "$holds_file"; [[ -n $hold_win ]] && echo "$w"; } >"$tmp" || true
    mv "$tmp" "$holds_file"
    [[ -n $hold_win ]] && echo "Held $w: --run skips it until --unhold $w." || echo "Released $w: the next --run starts it."
    exit 0
fi

# --switch: the window's account in the config, the config applied, the window restarted.
if [[ -n $switch_win ]]; then
    [[ ${switch_win,,} != ceo && ${switch_win,,} != '#ab-ceo' ]] || die 64 '--switch: CEO is a Kitty tab, not a team window'
    w=$(resolve_window "$switch_win") || die 64 "unknown window '$switch_win'; windows: ${windows[*]}"
    [[ -z $caller || ${bus_of[$w]%%@*} != "${caller%%@*}" ]] || die 64 "--switch: refusing the caller's own window $w"
    from=${account_of[$w]}
    case $switch_to in claude-[1-5]|codex|glm) ;; *) die 64 "--switch: unknown account '$switch_to' (claude-1..5, codex, glm)" ;; esac
    [[ $from != none ]] || die 64 "--switch: $w runs no AI account"
    [[ $from != "$switch_to" ]] || { echo "$w already runs on $switch_to."; exit 0; }
    old=$(AB_ACCOUNT=$from "$team_dir/launch.sh" --which); new=$(AB_ACCOUNT=$switch_to "$team_dir/launch.sh" --which)
    [[ ${old%% *} == "${new%% *}" ]] || die 64 "--switch: $w runs ${old%% *}; $switch_to is ${new%% *} (a switch keeps the runtime)"
    command -v "${new%% *}" >/dev/null 2>&1 || die 69 "--switch: launcher ${new%% *} is not installed; nothing changed"
    if (( dry_run )); then
        echo "dry-run: set $w's AB_ACCOUNT to $switch_to in $config"
        act owner config "$sessions_agent" - "< $config"
        sessions_call 120s restart "$w"
        echo "dry-run: wait for $w to be up again, else restore $from"
        exit 0
    fi
    # The config file with WINDOW's AB_ACCOUNT set to ACCOUNT, rewritten beside itself and renamed in.
    set_account() {
        local tmp
        tmp=$(mktemp "$config.XXXXXX")
        jq --indent 1 --arg w "$w" --arg a "$1" '(.windows[] | select(.name == $w) | .env.AB_ACCOUNT) = $a' "$config" >"$tmp" \
            && mv "$tmp" "$config" || { rm -f "$tmp"; return 1; }
    }
    apply_config() { owner config "$sessions_agent" - <"$config" >/dev/null; }
    # The window's bus name: "<readers> <at>", at being when its state last changed (a reader attaching).
    reg_at() {
        owner ls --tag ab-dvp --json | jq -r --arg n "${bus_of[$w]}" \
            '[.[] | select(.name == $n or (.name | startswith($n + "@")))][0] // {} | "\(.readers // 0) \(.at // "-")"'
    }
    restarted=0
    # Any failure after the edit puts the old account back, in the file and in #tmux-sessions, and a
    # window already restarted on the new account is restarted on the old one.
    restore() {
        local why=$1
        set_account "$from" && apply_config \
            || die 70 "$why; restoring $from also failed: check $config and apply it: agent-bus config '$sessions_agent' - < $config; then: .ai-team/start-agents.sh --run $w"
        (( restarted )) || die 70 "$why; restored $w to $from in the config and #tmux-sessions; $w was not restarted."
        owner call "$sessions_agent" --wait 120s restart "$w" >/dev/null \
            && die 70 "$why; restored $w to $from in the config and #tmux-sessions, and restarted $w on $from."
        die 70 "$why; restored $from in the config and #tmux-sessions, but restarting $w failed: it may be down or still on $switch_to. Fix: agent-bus call '$sessions_agent' 'restart $w', or .ai-team/start-agents.sh --run $w"
    }
    set_account "$switch_to" || die 70 "could not write $config; nothing changed."
    echo "Config: $w $from → $switch_to."
    apply_config || restore "applying the config to $sessions_agent failed"
    echo "Applied the config to $sessions_agent."
    read -r _ before <<< "$(reg_at)"
    restarted=1
    out=$(owner call "$sessions_agent" --wait 120s restart "$w") || restore "restarting $w failed"
    body <<< "$out" | sed 's/^/  /'
    # Up again: its bus name has a reader that registered after the restart, within the deadline.
    # An alive pane is not enough: the launcher can still die or stop at a login.
    deadline=$((SECONDS + ${AB_SWITCH_VERIFY:-60}))
    while :; do
        read -r readers at <<< "$(reg_at)"
        (( readers > 0 )) && [[ $at != - && ( $before == - || $at > "$before" ) ]] && break
        (( SECONDS < deadline )) || restore "$w did not register a new reader within ${AB_SWITCH_VERIFY:-60} s"
        sleep 2
    done
    echo "Restarted $w on $switch_to. Now commit .ai-team/ab-dvp-v2-config.json."
    exit 0
fi

# The role file a window was started with: its prompt file, or the file its first prompt names.
role_file() {
    jq -r --arg n "$1" '.windows[] | select(.env.AGENT_BUS_NAME == $n) | .command' "$config" |
        grep -oE '/usr/local/src/ai-agent-bus/Plans/Team.v2/roles/[a-z0-9]+\.md' | head -1
}
role_message() {
    printf 'Read your role again now: %s, then Plans/Team.v2/roles/common.md (shared rules, adopted 2026-11-05) and your checkpoint if you have one. Follow them from now on. No reply is needed. Do not start a task because of this message.' "$1"
}
tell_roles() {
    local live name file failed=0 out
    live=$(live_names)
    for name in "${names[@]}"; do
        file=$(role_file "$name")
        [[ -n $file ]] || { printf 'start-agents: no role file for %s in the config.\n' "$name" >&2; failed=1; continue; }
        # Fire and forget: the message waits in the name's inbox until the window reads it.
        if out=$(act owner send --topic=role --tag="ab-dvp-role-${name#\#}" "$name" "$(role_message "$file")" 2>&1); then
            if (( dry_run )); then :
            elif grep -qxF -- "$name" <<< "$live"; then printf 'told %s\n' "$name"
            else printf 'queued for %s (no reader now)\n' "$name"; fi
        else
            printf 'start-agents: could not send to %s: %s\n' "$name" "$out" >&2; failed=1
        fi
    done
    return "$failed"
}

kitty_args=(@ --to "$kitty_socket")
kitty_ready=0
if (( ! run )); then usage; printf '\n'; fi
if ! command -v kitty >/dev/null 2>&1; then
    echo 'Kitty: not installed.'
elif [[ -z $kitty_socket ]]; then
    echo 'Kitty: no socket configured (KITTY_LISTEN_ON is empty); --run opens a detached Kitty.'
elif kitty "${kitty_args[@]}" ls >/dev/null 2>&1; then
    printf 'Kitty: remote control ready (%s).\n' "$kitty_socket"
    kitty_ready=1
    if (( run && ! dry_run )) && [[ -r $kitty_bg_image ]]; then
        kitty "${kitty_args[@]}" set-background-image --all --layout centered "$kitty_bg_image" >/dev/null 2>&1 || true
    fi
else
    printf 'Kitty: socket unavailable (%s).\n' "$kitty_socket"
fi

echo 'Windows (#tmux-sessions):'
owner call "$sessions_agent" --wait 30s list | body | sed 's/^/  /'
mapfile -t missing < <(missing_names "${expected[@]}")
printf 'Team names: %d with a reader, %d missing%s\n' \
    "$(( ${#expected[@]} - ${#missing[@]} ))" "${#missing[@]}" \
    "$( ((${#missing[@]})) && printf ': %s' "${missing[*]}")"
if (( ! run && ! stop )); then show_roster; fi

if (( stop )); then
    if ((${#targets[@]} == 0)); then
        for w in "${windows[@]}"; do [[ $w == "$protected" ]] || targets+=("$w"); done
        printf 'Leaving %s running: name it to stop it.\n' "$protected"
    fi
    # The caller's own window stops last, after the call for every other window has returned.
    own=''
    rest=()
    for w in "${targets[@]}"; do
        if [[ -n $caller && -n ${bus_of[$w]} && ${bus_of[$w]%%@*} == "${caller%%@*}" ]]; then own=$w; else rest+=("$w"); fi
    done
    if ((${#rest[@]})); then
        printf 'Stopping through #tmux-sessions: %s\n' "${rest[*]}"
        sessions_call 120s stop "${rest[@]}"
    fi
    if [[ -n $own ]]; then
        printf 'Stopping the caller'\''s own window last: %s\n' "$own"
        sessions_call 120s stop "$own"
    fi
    echo 'CEO keeps running; close its tab to stop it.'
    exit 0
fi
if (( ! run )); then
    (( roles )) && { tell_roles; exit $?; }
    exit 0
fi

# The windows this run starts, and every launcher they need, checked before anything starts.
((${#selected[@]})) || targets=("${windows[@]}")
# Held windows, and with --hold-full windows whose account is at its cap, are left alone.
full=()
if (( hold_full )); then
    usage_json=$(usage_data)
    if [[ -z $usage_json ]]; then
        echo 'No usage data (~/bin/ai-usage missing, slow or failing): --hold-full skips nothing.'
    else
        for w in "${targets[@]}"; do
            key=$(usage_key "${account_of[$w]}"); [[ -n $key ]] || continue
            [[ $(jq -r --arg k "$key" '.[$k] | (.["week-P"] // .P // "") | tostring' <<< "$usage_json") == X ]] && full+=("$w")
        done
    fi
fi
skipped=0
kept=()
for w in "${targets[@]}"; do
    if is_held "$w"; then echo "Skipping $w: held (--unhold $w)."; skipped=1
    elif [[ " ${full[*]} " == *" $w "* ]]; then echo "Skipping $w: account ${account_of[$w]} is at its cap."; skipped=1
    else kept+=("$w"); fi
done
targets=("${kept[@]}")
((${#targets[@]} || open_ceo)) || { echo 'Nothing to start: every selected window is held.'; exit 0; }
needed=()
for w in "${targets[@]}"; do
    [[ ${account_of[$w]} == none ]] && continue
    l=$(AB_ACCOUNT=${account_of[$w]} "$team_dir/launch.sh" --which) || die 65 "no launcher for $w (${account_of[$w]})"
    needed+=("${l%% *}")
done
(( open_ceo )) && needed+=(ab-claude)
for l in $(printf '%s\n' "${needed[@]}" | sort -u); do
    command -v "$l" >/dev/null 2>&1 || die 69 "missing launcher: $l (needed by the selected windows)"
done

# Bus names the selected windows and the CEO tab bring up.
want=()
for w in "${targets[@]}"; do [[ -n ${bus_of[$w]} ]] && want+=("${bus_of[$w]}"); done
(( open_ceo )) && want+=('#ab-ceo')
mapfile -t pending < <(missing_names "${want[@]}")

if (( ! kitty_ready )); then
    if ((${#pending[@]} == 0)); then
        echo 'Every selected window already runs: no Kitty opened.'
        exit 0
    fi
    if [[ ${AB_DVP_KITTY_BOOTSTRAPPED:-0} == 1 ]]; then
        die 69 'new Kitty did not provide a working socket; check remote control.'
    fi
    if [[ -z ${DISPLAY:-} && -z ${WAYLAND_DISPLAY:-} ]]; then
        die 69 'no graphical display; run from a desktop session or pass --to.'
    fi
    new_socket="unix:${XDG_RUNTIME_DIR:-/tmp}/ab-dvp-kitty-$UID"
    echo 'Opening detached Kitty; the team tabs open inside it.'
    rerun=(--run "${selected[@]}")
    (( roles )) && rerun+=(--roles)
    (( hold_full )) && rerun+=(--hold-full)    # the rerun skips the same capped accounts
    if (( dry_run )); then act kitty --detach --listen-on "$new_socket" "$team_dir/start-agents.sh" "${rerun[@]}" --to "$new_socket"; exit 0; fi
    exec env -u KITTY_LISTEN_ON AB_DVP_KITTY_BOOTSTRAPPED=1 kitty --detach \
        --listen-on "$new_socket" -o allow_remote_control=socket-only \
        -o background_image="$kitty_bg_image" -o background_image_layout=centered \
        --directory "$repo_dir" "$team_dir/start-agents.sh" "${rerun[@]}" --to "$new_socket"
fi

if ((${#selected[@]} || skipped)); then
    # Never a bare start here: with no names it would start every window, the held ones too.
    if ((${#targets[@]})); then
        printf 'Starting through #tmux-sessions, if missing: %s\n' "${targets[*]}"
        sessions_call 60s start "${targets[@]}"
    fi
else
    echo 'Starting missing windows through #tmux-sessions:'
    sessions_call 60s start
fi

open_titles=$(kitty "${kitty_args[@]}" ls | jq -r '.[].tabs[].title')
has_tab() { grep -qxF -- "$1" <<< "$open_titles"; }

# Tab 1: the CEO session, when selected and unless #ab-ceo is already live somewhere.
if (( ! open_ceo )); then
    :
elif grep -qxF -- '#ab-ceo' <<< "$(live_names)"; then
    echo 'Keeping CEO: #ab-ceo is already live.'
elif has_tab CEO; then
    echo 'Keeping tab CEO: already open.'
else
    # A launch from a Claude Code tool shell inherits CLAUDE_CODE_CHILD_SESSION, which turns transcripts off.
    act kitty "${kitty_args[@]}" launch --type=tab --tab-title CEO --title CEO --cwd "$team_dir/ceo" \
        env -u CLAUDE_CODE_CHILD_SESSION -u AGENT_BUS_TOKEN AGENT_BUS_NAME='#ab-ceo' AB_TAB_TITLE=CEO \
        ab-claude -2 --tag ab-dvp --descr 'CEO: owner contact for AB-DVP' \
        --model claude-opus-5-5 \
        --append-system-prompt "$(cat "$repo_dir/Plans/Team.v2/roles/ceo.md")" \
        "Start: read $team_dir/ceo/handoff.md; the team was started by .ai-team/start-agents.sh (check readers, do not start it again); then report to the owner." >/dev/null
    echo 'Opened tab CEO.'
fi

# Tab 2: the whole AB-DVP tmux session; switch windows inside it.
if has_tab "$session"; then
    printf 'Keeping tab %s: already open.\n' "$session"
else
    act kitty "${kitty_args[@]}" launch --type=tab --tab-title "$session" --title "$session" \
        --cwd "$repo_dir" tmux attach -t "=$session"
    printf 'Opened tab %s.\n' "$session"
fi
(( dry_run )) && exit 0

# Wait for readers in a detached follow-up, so --run returns at once.
log=$repo_dir/tmp/start-agents.log
mkdir -p "$repo_dir/tmp"
follow_up() {
    local deadline=$((SECONDS + 120))
    while :; do
        mapfile -t missing < <(missing_names "${want[@]}")
        if ((${#missing[@]} == 0)); then
            echo "$(date '+%F %T') all started team names have a reader."
            (( roles )) && tell_roles
            return
        fi
        ((SECONDS >= deadline)) && break
        sleep 5
    done
    echo "$(date '+%F %T') no reader after 120 s: ${missing[*]}"
    (( roles )) && tell_roles
}
follow_up >>"$log" 2>&1 </dev/null &
disown
printf 'Readers are checked in the background (120 s); see %s or run .ai-team/start-agents.sh.\n' "$log"
exit 0
