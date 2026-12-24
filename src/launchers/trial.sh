#!/bin/bash
# A trial by hand of a launcher, a runner or the CLI, where this machine's own bus cannot be reached:
#   src/launchers/trial.sh ab-claude --model=haiku
#   src/launchers/trial.sh bash          # a shell to try things in
# The command gets a throwaway daemon (clients/java/tests/daemon.sh) as its bus, an empty home and nothing else of the
# caller's environment but the path, the terminal and the language: name more with `env NAME=value` before the command.
# /run, /tmp and /var/tmp are empty in there, whatever appears in them outside later: no socket of this machine's bus,
# of the person's tmux, screen or ssh agent, or of systemd. Only an empty runtime directory for the login is there, mount's
# own /run/mount, and with NET=1 the name server file. It has a network and processes of its own, and whatever it left
# running ends with it.
#   NET=1 leaves the network on, for a runtime that has to reach its provider. This machine's bus then answers on its
#   TCP port, and so does its ssh; abstract sockets are in sight.
#   KEEP=1 leaves the directory behind. CLIENT_BIN names the built agent-busd and agent-bus.
# NOT protected: the person's files. HOME is only a variable. What names the real home by path, or asks the account
# database for it as ssh does, reaches ~/.claude, ~/.ssh and sockets kept in the home. So no runner named
# #runner/<login>-user in a trial: its Ask AI takes the home from there, and writes in it. Files that the caller has open
# are passed on. An XDG_RUNTIME_DIR outside those three is covered as it is at the start: one made anew outside shows.
# To stop it from outside, stop the command, or send the wrapper HUP: a TERM or INT to the wrapper alone is ignored. After
# HUP or KILL everything in it is gone but its directory, tmp/clients-test.*.
set -uo pipefail
here=$(cd "$(dirname "$(readlink -f "$0")")" && pwd)
say() { echo "trial.sh: $*" >&2; exit 2; }
hidden=(/run /tmp /var/tmp)
is_hidden() { local dir; for dir in "${hidden[@]}"; do case $1/ in "$dir"/*) return 0 ;; esac; done; return 1; }

case ${AB_TRIAL_STEP:-} in
  "")
    [ $# -gt 0 ] || say 'which command? For example: trial.sh bash'
    [ "$(uname)" = Linux ] || say 'needs Linux: only there can it hide this machine'"'"'s sockets'
    programs=$(cd "${CLIENT_BIN:-$here/..}" && pwd -P) || exit 2
    for dir in "$(pwd -P)" "$here" "$programs"; do
      ! is_hidden "$dir" || say "$dir is hidden in a trial: start it from another directory, with programs from another one"
    done
    keep=(AB_TRIAL_STEP=hide "AB_TRIAL_RUNTIME=${XDG_RUNTIME_DIR:-}" "NET=${NET:-}" "KEEP=${KEEP:-}" "CLIENT_BIN=$programs")
    for v in PATH TERM COLORTERM LANG LC_ALL USER LOGNAME; do [ -z "${!v:-}" ] || keep+=("$v=${!v}"); done
    net=(--net)
    if [ "${NET:-}" = 1 ]; then
      net=(); echo "trial.sh: NET=1: this machine's own bus answers on its TCP port, at every address it listens on" >&2
    fi
    exec env -i "${keep[@]}" unshare --map-current-user --mount "${net[@]}" --keep-caps --pid --fork --kill-child --mount-proc "$0" "$@" ;;
  hide)
    # The directories themselves are covered, not the ones inside: systemd removes and makes /run/agent-bus anew when the
    # daemon restarts, and a cover on that one would go with it.
    names=$(readlink -f /etc/resolv.conf) servers=$(cat /etc/resolv.conf 2>/dev/null)
    for dir in "${hidden[@]}"; do
      mount -t tmpfs -o mode=1777 none "$dir" || say "could not hide $dir"
    done
    # The light client keeps its files there, and in the account's real home where there is no such directory.
    mkdir -p /run/user && mkdir -m 700 "/run/user/$(id -u)" || say 'no runtime directory'
    runtime=$(readlink -m "${AB_TRIAL_RUNTIME:-/run}")
    if ! is_hidden "$runtime"; then
      [ -d "$runtime" ] || say "the runtime directory $runtime is not there yet, so it cannot be hidden"
      mount -t tmpfs -o mode=700 none "$runtime" || say "could not hide $runtime"
    fi
    if [ "$NET" != 1 ]; then ip link set lo up || say 'could not start its own network'
    elif is_hidden "$names"; then mkdir -p "$(dirname "$names")" && printf '%s\n' "$servers" >"$names" || say 'could not keep the name servers'; fi
    unset AB_TRIAL_RUNTIME NET
    # Without the rights that hid them, so that nothing in here can look behind.
    AB_TRIAL_STEP=run exec setpriv --ambient-caps=-all --inh-caps=-all --bounding-set=-all \
      bash "$here/../clients/java/tests/daemon.sh" "$here/trial.sh" "$@" ;;
  run)
    home=$AB_TEST_DIR/home
    export HOME=$home XDG_STATE_HOME=$home/.local/state XDG_CACHE_HOME=$home/.cache XDG_CONFIG_HOME=$home/.config XDG_DATA_HOME=$home/.local/share XDG_RUNTIME_DIR=$AB_TEST_DIR/run
    export TMUX_TMPDIR=$XDG_RUNTIME_DIR
    mkdir -p "$home" && mkdir -m 700 "$XDG_RUNTIME_DIR" || say 'no scratch home'
    export AGENT_BUS_ADDR=$AB_TEST_ADDR AGENT_BUS_TOKEN=$AB_TEST_OWNER_TOKEN AGENT_BUS_NAME=$AB_TEST_OWNER AB_TEST_BUS=$AB_TEST_DIR
    PATH=$(XDG_STATE_HOME=$AB_TEST_DIR/state PATH=$CLIENT_BIN:$here:$PATH bun "$here/bus-guard.ts") || exit
    unset AB_TRIAL_STEP AB_TEST_OWNER_TOKEN CLIENT_BIN KEEP
    echo "trial.sh: the bus of this trial is $AGENT_BUS_ADDR, its home $HOME" >&2
    "$@" ;;
esac
