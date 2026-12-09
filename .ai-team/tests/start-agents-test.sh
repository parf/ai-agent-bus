#!/usr/bin/env bash
# Test .ai-team/start-agents.sh and .ai-team/launch.sh with fake agent-bus, kitty, tmux, launchers and ai-usage
# under tmp/: nothing real is started, stopped, opened or sent, and the live team is never called.
# Run: bash .ai-team/tests/start-agents-test.sh [path of start-agents.sh under test]   (default .ai-team/start-agents.sh)
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
script=$(realpath "${1:-$here/../start-agents.sh}")
launch=$(dirname "$script")/launch.sh
base=$(mktemp -d /usr/local/src/ai-agent-bus/tmp/start-agents-test.XXXXXX) || exit 1
trap 'rm -rf "$base"' EXIT
fails=0
check() { if [[ $2 == "$3" ]]; then echo "ok   $1"; else echo "FAIL $1: got '$2', want '$3'"; fails=$((fails+1)); fi; }
has() { if [[ $2 == *"$3"* ]]; then echo "ok   $1"; else echo "FAIL $1: '$3' not in: $2"; fails=$((fails+1)); fi; }
# A roster row, its columns joined by one space: row WINDOW.
row() { grep -E "^  $1 " <<< "$out" | tr -s ' ' | sed 's/^ //'; }
lacks() { if [[ $2 != *"$3"* ]]; then echo "ok   $1"; else echo "FAIL $1: '$3' found in: $2"; fails=$((fails+1)); fi; }

bin=$base/bin; home=$base/home; log=$base/calls.log
mkdir -p "$bin" "$home"
# agent-bus: logs every call; ls answers $FAKE_LS, a tmux-sessions call answers its method, send answers ok.
cat >"$bin/agent-bus" <<'EOF'
#!/bin/bash
printf 'agent-bus %s\n' "$*" >>"$FAKE_LOG"
printf 'ADDR=%s TOKEN=%s NAME=%s\n' "${AGENT_BUS_ADDR:-}" "${AGENT_BUS_TOKEN:-}" "${AGENT_BUS_NAME:-}" >>"$FAKE_LOG.env"
case " $* " in
    *" ls "*) n=$(cat "$FAKE_LOG.lsn" 2>/dev/null || echo 0); echo $((n + 1)) >"$FAKE_LOG.lsn"
        if [[ -n ${FAKE_LS_AFTER:-} ]] && (( n >= 1 )); then printf '%s\n' "$FAKE_LS_AFTER"; else printf '%s\n' "${FAKE_LS:-[]}"; fi ;;
    *" config "*) cat >"$FAKE_LOG.config"; [[ -z ${FAKE_CONFIG_FAIL:-} ]] || { rm -f "$FAKE_CONFIG_FAIL"; exit 1; } ;;
    *" call "*" restart "*) printf 'restart\n' >>"$FAKE_LOG.restarts"
        [[ -z ${FAKE_RESTART_FAIL:-} ]] || exit 1; echo '{"body":"fake restart"}' ;;
    *" call "*" list"*) jq -cn --arg b "${FAKE_LIST:-fake list}" '{body: $b}' ;;
    *" call "*) for m in list restart start stop; do [[ " $* " == *" $m"* ]] && { printf '{"body":"fake %s"}\n' "$m"; exit 0; }; done ;;
esac
exit 0
EOF
# kitty: `@ ... ls` works only when FAKE_KITTY_READY=1; everything else is logged.
cat >"$bin/kitty" <<'EOF'
#!/bin/bash
printf 'kitty %s\n' "$*" >>"$FAKE_LOG"
if [[ " $* " == *" ls "* ]]; then [[ ${FAKE_KITTY_READY:-0} == 1 ]] && echo '[{"tabs":[]}]' && exit 0; exit 1; fi
exit 0
EOF
printf '#!/bin/bash\nprintf "tmux %%s\\n" "$*" >>"$FAKE_LOG"\n' >"$bin/tmux"
# Launchers print what they were given.
for l in ab-claude ab-codex ab-opencode; do printf '#!/bin/bash\nprintf "%s"; printf " [%%s]" "$@"; echo\n' "$l" >"$bin/$l"; done
chmod +x "$bin"/*
export FAKE_LOG=$log
PATH=$bin:/usr/bin:/bin
unset KITTY_LISTEN_ON AGENT_BUS_NAME DISPLAY WAYLAND_DISPLAY NO_COLOR

config=$base/config.json
cfg() { # window lines "NAME BUSNAME ACCOUNT COMMAND..." → $config
    local name bus acct cmd first=1
    { echo '{"session":"AB-DVP","windows":['
      while read -r name bus acct cmd; do
          ((first)) || echo ','; first=0
          jq -n --arg n "$name" --arg b "$bus" --arg a "$acct" --arg c "$cmd" \
              '{name: $n, cwd: "/", command: $c, env: ({AB_ACCOUNT: $a} + (if $b == "-" then {} else {AGENT_BUS_NAME: $b} end))}
               | if $a == "omit" then .env |= del(.AB_ACCOUNT) else . end'
      done
      echo ']}'; } >"$config"
}
L=/usr/local/src/ai-agent-bus/.ai-team/launch.sh
P=/usr/local/src/ai-agent-bus/Plans/Team.v2/roles
good_cfg() {
    cfg <<EOF
DIR #ab-dir claude-4 env -u CLAUDE_CODE_CHILD_SESSION $L --restart --tag ab-dvp --descr Director --append-system-prompt-file $P/dir.md
W2B #ab-w2b claude-4 env -u CLAUDE_CODE_CHILD_SESSION $L --restart --tag ab-dvp --descr Worker-2b --append-system-prompt-file $P/worker2.md
LEAD1 #ab-lead1 claude-1 env -u CLAUDE_CODE_CHILD_SESSION $L --restart --tag ab-dvp --descr Lead-1 --append-system-prompt-file $P/lead1.md
W2C #ab-w2c codex env -u CLAUDE_CODE_CHILD_SESSION $L --restart --tag ab-dvp --descr Worker-2c 'Read $P/worker2.md'
QA2 #ab-qa2 glm env -u CLAUDE_CODE_CHILD_SESSION $L --restart --tag ab-dvp --descr QA-2 --prompt 'Read $P/qa2.md'
GATE - none agent-bus run '#ab-gate' --algo=json --tags=ab-dvp /x/gate.sh
EOF
}
holds=$base/holds.local
sa() { rm -f "$log.lsn" "$log.restarts"; : >"$log"; out=$(HOME=$home AB_DVP_CONFIG=$config AB_DVP_HOLDS=$holds "$@" 2>&1); rc=$?; calls=$(cat "$log"); }
run_sa() { sa bash "$script" "$@"; }

echo '# the roster without ai-usage: blank usage, exit 0'
good_cfg
run_sa -r
check 'no ai-usage: exit 0' "$rc" 0
has 'no ai-usage: says so' "$out" 'no usage: ~/bin/ai-usage is missing'
check 'no ai-usage: W2B row, account, blanks' "$(row W2B)" 'W2B #ab-w2b claude-4 - - - - stopped'
check 'no ai-usage: the gate is known by its run name' "$(row GATE)" 'GATE #ab-gate none - - - - stopped'
lacks 'not a terminal: no colour' "$out" $'\033['

echo '# the roster with ai-usage'
mkdir -p "$home/bin"
cat >"$home/bin/ai-usage" <<'EOF'
#!/bin/bash
[[ $1 == -c ]] || exit 2
echo '{"claude":{"5hr":[10,137],"weekly":[94,1757]},"claude-4":{"5hr":[48,27],"weekly":[47,8837]},"codex":{"weekly":[73,7492]},"glm":{"5hr":[3,284],"weekly":[1,10062]}}'
EOF
chmod +x "$home/bin/ai-usage"
FAKE_LS='[{"name":"#ab-w2b@parf.us","readers":1},{"name":"#ab-dir","readers":0}]' run_sa -r
check 'ai-usage: exit 0' "$rc" 0
check 'ai-usage: claude-4 usage and time left' "$(row W2B)" 'W2B #ab-w2b claude-4 48% 27m 47% 6d3h live'
check 'ai-usage: claude-1 reads the key claude' "$(row LEAD1)" 'LEAD1 #ab-lead1 claude-1 10% 2h17m 94% 1d5h stopped'
check 'ai-usage: codex has no 5h window' "$(row W2C)" 'W2C #ab-w2c codex - - 73% 5d4h stopped'
check 'ai-usage: a window with no reader is stopped' "$(row DIR)" 'DIR #ab-dir claude-4 48% 27m 47% 6d3h stopped'
FAKE_LS='[{"name":"#ab-w2b@parf.us","readers":1}]' sa python3 -c 'import pty, sys; pty.spawn(sys.argv[1:])' bash "$script" -r
has 'a terminal: usage is coloured' "$out" $'\033[31m94%'
has 'a terminal: a stopped window is dim' "$out" $'\033[2m'
printf '#!/bin/bash\nsleep 30\n' >"$home/bin/ai-usage"
start=$SECONDS; AB_USAGE_TIMEOUT=1 run_sa -r
check 'a hanging ai-usage: exit 0' "$rc" 0
check 'a hanging ai-usage: bounded by the timeout' "$(( SECONDS - start < 10 ))" 1
has 'a hanging ai-usage: blank usage' "$out" 'no usage'
printf '#!/bin/bash\necho not json; exit 3\n' >"$home/bin/ai-usage"
run_sa -r
check 'a failing ai-usage: exit 0' "$rc" 0
has 'a failing ai-usage: blank usage' "$out" 'no usage'
rm "$home/bin/ai-usage"

echo '# the config names each account once'
good_cfg
run_sa --status
check 'the status shows the roster' "$(grep -c '^  W2B ' <<< "$out")" 1
lacks 'status starts nothing' "$calls" ' start'
sed -i "s| $L --restart --tag ab-dvp --descr Worker-2b| ab-claude -4 --restart --tag ab-dvp --descr Worker-2b|" "$config"
run_sa -r
check 'a command naming its launcher is refused' "$rc" 65
has 'refused: says why' "$out" 'W2B (claude-4) must start through'
good_cfg; sed -i "s|$L --restart --tag ab-dvp --descr Worker-2b|$L -3 --restart --tag ab-dvp --descr Worker-2b|" "$config"
run_sa -r
check 'a command naming -N is refused' "$rc" 65
has 'refused -N: says AB_ACCOUNT decides' "$out" 'W2B names its launcher or account in its command; AB_ACCOUNT=claude-4 decides it'
good_cfg; sed -i 's/"claude-1"/"claude-9"/' "$config"
run_sa -r
check 'an unknown account is refused' "$rc" 65
good_cfg; jq '.windows[1].env |= del(.AB_ACCOUNT)' "$config" >"$config.n" && mv "$config.n" "$config"
run_sa -r
check 'a missing account is refused' "$rc" 65
has 'a missing account: names the window' "$out" 'W2B has no env AB_ACCOUNT'
sa env AB_DVP_CONFIG="$(dirname "$script")/ab-dvp-v2-config.json" bash "$script" -r
check "the team's own config passes" "$rc" 0
has "the team's config: QA1 on glm" "$(row QA1)" 'QA1 #ab-qa1 glm'
[[ $(row W2A) =~ ^W2A\ \#ab-w2a\ claude-[1-5]\  ]]; check "the team's config: W2A on a Claude account" "$?" 0

echo '# --run WINDOW and --dry-run'
good_cfg
FAKE_KITTY_READY=1 run_sa --run w2b '#ab-w2c' --dry-run --to unix:/x
check 'run two windows: exit 0' "$rc" 0
has 'run two windows: one start call naming them' "$out" "dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 60s start W2B W2C"
lacks 'run two windows: no CEO tab' "$out" 'CEO'
lacks 'dry-run: no start reaches the bus' "$calls" ' start'
lacks 'dry-run: no tab is opened' "$calls" 'launch'
FAKE_KITTY_READY=1 run_sa --run W2B CEO --dry-run --to unix:/x
has 'CEO named: its tab opens' "$out" 'dry-run: kitty @ --to unix:/x launch --type=tab --tab-title CEO'
FAKE_KITTY_READY=1 run_sa --run w2b '#ab-w2b' W2B --dry-run --to unix:/x
check 'aliases are one window' "$(grep 'start W2B' <<< "$out")" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 60s start W2B'
: >"$log.env"; AGENT_BUS_ADDR=unix:/other.sock AGENT_BUS_TOKEN=tok AGENT_BUS_NAME='#ab-w2b' run_sa -r
check 'owner(): the daemon address is kept, the identity dropped' "$(sort -u "$log.env")" 'ADDR=unix:/other.sock TOKEN= NAME='
run_sa --run W9 --dry-run
check 'an unknown window is refused' "$rc" 64
has 'unknown window: lists the windows' "$out" "unknown window 'W9'; windows: DIR W2B LEAD1 W2C QA2 GATE"
rm "$bin/ab-codex"
FAKE_KITTY_READY=1 run_sa --run W2C --dry-run --to unix:/x
check 'a missing launcher stops the run' "$rc" 69
has 'missing launcher: named' "$out" 'missing launcher: ab-codex'
lacks 'missing launcher: before any start' "$out" 'start W2C'
FAKE_KITTY_READY=1 run_sa --run W2B GATE --dry-run --to unix:/x
check 'a run without the missing launcher goes on' "$rc" 0
printf '#!/bin/bash\nprintf "ab-codex"; printf " [%%s]" "$@"; echo\n' >"$bin/ab-codex"; chmod +x "$bin/ab-codex"

echo '# nothing to start opens no Kitty'
export DISPLAY=:0
FAKE_LS='[{"name":"#ab-w2b@parf.us","readers":1}]' run_sa --run W2B --dry-run
check 'all selected live: exit 0' "$rc" 0
has 'all selected live: says so' "$out" 'Every selected window already runs: no Kitty opened.'
lacks 'all selected live: no Kitty' "$calls$out" '--detach'
run_sa --run W2B --dry-run
has 'one missing: a detached Kitty would open' "$out" 'dry-run: kitty --detach'
has 'one missing: it reruns only that window' "$out" 'start-agents.sh --run W2B --to'
run_sa --run --hold-full --dry-run
has 'the Kitty rerun keeps --hold-full' "$out" 'start-agents.sh --run --hold-full --to'
unset DISPLAY

echo '# --stop'
good_cfg
run_sa --stop --dry-run
check 'bare stop: exit 0' "$rc" 0
has 'bare stop: DIR is left running' "$out" 'Leaving DIR running: name it to stop it.'
has 'bare stop: every other window' "$out" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 120s stop W2B LEAD1 W2C QA2 GATE'
lacks 'stop dry-run: nothing reaches the bus' "$calls" ' stop'
AGENT_BUS_NAME='#ab-w2b' run_sa --stop w2b DIR qa2 --dry-run
has 'named stop: the others first' "$out" 'stop DIR QA2'
check "named stop: the caller's own window in a last call" "$(grep 'dry-run:' <<< "$out" | tail -1)" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 120s stop W2B'
AGENT_BUS_NAME='#ab-w2b@parf.us' run_sa --stop --dry-run
check 'a bare stop from a window: its own last' "$(grep 'dry-run:' <<< "$out" | tail -1)" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 120s stop W2B'
run_sa --stop CEO
check 'stop CEO is refused' "$rc" 64
FAKE_KITTY_READY=1 run_sa --stop W2B --to unix:/x
has 'a real stop calls #tmux-sessions with the window' "$calls" "agent-bus call #tmux-sessions/ab-dvp@parf.us --wait 120s stop W2B"

echo '# --roles --dry-run'
run_sa --roles --dry-run
has 'roles dry-run: prints the send' "$out" "dry-run: owner send --topic=role --tag=ab-dvp-role-ab-w2b #ab-w2b Read your role again now: $P/worker2.md"
lacks 'roles dry-run: nothing sent' "$calls" ' send '

echo '# holds'
good_cfg; rm -f "$holds"
run_sa --hold w2b --dry-run
check 'hold dry-run: no file written' "$([[ -e $holds ]] && echo written || echo none)" none
has 'hold dry-run: says what it would do' "$out" "dry-run: add W2B to $holds"
run_sa --hold '#ab-w2b'
check 'hold: the window is listed' "$(cat "$holds")" W2B
run_sa --hold LEAD1; run_sa --hold w2b; has 'hold twice: one line' "$out" 'W2B is already held'
check 'hold: two windows' "$(sort "$holds" | paste -sd' ')" 'LEAD1 W2B'
run_sa -r; check 'roster: a held window says so' "$(row W2B)" 'W2B #ab-w2b claude-4 - - - - stopped, held'
FAKE_KITTY_READY=1 run_sa --run --dry-run --to unix:/x
has 'run: a held window is skipped, saying so' "$out" 'Skipping W2B: held (--unhold W2B).'
has 'run: the others start by name' "$out" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 60s start DIR W2C QA2 GATE'
FAKE_KITTY_READY=1 run_sa --run W2B LEAD1 --dry-run --to unix:/x
has 'run only held windows: nothing to start' "$out" 'Nothing to start: every selected window is held.'
lacks 'run only held windows: no start' "$out" 'wait 60s start'
printf '%s\n' DIR W2B LEAD1 W2C QA2 GATE >"$holds"
FAKE_KITTY_READY=1 run_sa --run --dry-run --to unix:/x
lacks 'every window held, CEO run: never a bare start' "$out" 'wait 60s start'
printf '%s\n' W2B LEAD1 >"$holds"
run_sa --unhold w2b; check 'unhold: removed' "$(cat "$holds")" LEAD1
run_sa --unhold w2b; has 'unhold twice: not held' "$out" 'W2B is not held'
run_sa --hold W9; check 'hold an unknown window: refused' "$rc" 64
rm -f "$holds"
echo '# concurrent hold edits lose nothing'
hsa() { HOME=$home AB_DVP_CONFIG=$config AB_DVP_HOLDS=$holds bash "$script" "$@" >/dev/null 2>&1; }
exec 8<"$base"; flock 8
hsa --hold W2B & hp=$!; sleep 1
check 'hold waits while another writer has the lock' "$([[ -e $holds ]] && echo written || echo waiting)" waiting
t0=$SECONDS; run_sa --unhold W2B --dry-run
check 'dry-run answers at once under a held lock' "$rc $((SECONDS - t0 < 3))" '0 1'
has 'dry-run under a held lock: says what it would do' "$out" 'W2B is not held'
echo LEAD1 >"$holds"; flock -u 8; exec 8<&-; wait $hp
check 'hold after the lock: the other edit survives' "$(sort "$holds" | paste -sd' ')" 'LEAD1 W2B'
rm -f "$holds"
sa env AB_DVP_HOLDS=$base/no-such-dir/holds.local bash "$script" --unhold W2B
check 'unhold, no list directory: its own refusal' "$rc" 69; has 'unhold, no list directory: names --unhold' "$out" '--unhold: the hold list'"'"'s directory'
rm -f "$holds"
for i in 1 2 3; do
    for x in W2B LEAD1 W2C QA2; do hsa --hold $x & done; wait
    check "parallel holds, round $i: all four kept" "$(sort "$holds" | paste -sd' ')" 'LEAD1 QA2 W2B W2C'
    for x in W2B LEAD1 W2C QA2; do hsa --unhold $x & done; wait
    check "parallel unholds, round $i: list empty" "$([[ -s $holds ]] && cat "$holds" || echo empty)" empty
done
rm -f "$holds"

echo '# --run --hold-full'
printf '%s\n' '#!/bin/bash' "echo '{\"claude\":{\"weekly\":[94,1757],\"week-P\":\"X\"},\"claude-4\":{\"weekly\":[47,8837],\"week-P\":6},\"codex\":{\"weekly\":[99,100],\"P\":\"X\"},\"glm\":{\"weekly\":[1,10]}}'" >"$home/bin/ai-usage"
chmod +x "$home/bin/ai-usage"
FAKE_KITTY_READY=1 run_sa --run --hold-full --dry-run --to unix:/x
has 'hold-full: an account at its cap is skipped' "$out" 'Skipping LEAD1: account claude-1 is at its cap.'
has 'hold-full: codex at its cap (P) is skipped' "$out" 'Skipping W2C: account codex is at its cap.'
has 'hold-full: the rest start' "$out" 'start DIR W2B QA2 GATE'
rm "$home/bin/ai-usage"
FAKE_KITTY_READY=1 run_sa --run --hold-full --dry-run --to unix:/x
has 'hold-full without ai-usage: says so' "$out" 'No usage data'
lacks 'hold-full without ai-usage: skips nothing' "$out" 'Skipping'

echo '# --switch'
good_cfg
run_sa --switch w2b claude-5 --dry-run
check 'switch dry-run: exit 0' "$rc" 0
check 'switch dry-run: config unchanged' "$(jq -r '.windows[] | select(.name == "W2B") | .env.AB_ACCOUNT' "$config")" claude-4
has 'switch dry-run: would apply' "$out" 'dry-run: owner config #tmux-sessions/ab-dvp@parf.us -'
has 'switch dry-run: would restart' "$out" 'dry-run: owner call #tmux-sessions/ab-dvp@parf.us --wait 120s restart W2B'
lacks 'switch dry-run: nothing reaches the bus' "$calls" 'config'
rm -f "$log.config"
OLD='[{"name":"#ab-w2b@parf.us","readers":1,"at":"2026-12-09T10:00:00-05:00"}]'
NEW='[{"name":"#ab-w2b@parf.us","readers":1,"at":"2026-12-09T10:05:00-05:00"}]'
FAKE_LS=$OLD FAKE_LS_AFTER=$NEW run_sa --switch w2b claude-5
check 'switch: exit 0' "$rc" 0
check 'switch: the config names the new account' "$(jq -r '.windows[] | select(.name == "W2B") | .env.AB_ACCOUNT' "$config")" claude-5
check 'switch: the other windows keep theirs' "$(jq -r '.windows[] | select(.name == "DIR") | .env.AB_ACCOUNT' "$config")" claude-4
check 'switch: the applied config is the new file' "$(jq -r '.windows[] | select(.name == "W2B") | .env.AB_ACCOUNT' "$log.config")" claude-5
has 'switch: the window restarts' "$calls" 'agent-bus call #tmux-sessions/ab-dvp@parf.us --wait 120s restart W2B'
has 'switch: asks for the commit' "$out" 'commit .ai-team/ab-dvp-v2-config.json'
acct() { jq -r '.windows[] | select(.name == "W2B") | .env.AB_ACCOUNT' "$1"; }
good_cfg; mv "$bin/ab-claude" "$bin/ab-claude.off"
run_sa --switch W2B claude-5
check 'switch without its launcher: refused before any change' "$rc $(acct "$config")" '69 claude-4'
lacks 'switch without its launcher: no config applied' "$calls" ' config '
mv "$bin/ab-claude.off" "$bin/ab-claude"
FAKE_LIST='"W2B": present; pane alive=no' AB_SWITCH_VERIFY=2 run_sa --switch W2B claude-5
check 'switch, a dead pane and no reader: fails' "$rc" 70
check 'switch not back up: the config file is restored' "$(acct "$config")" claude-4
check 'switch not back up: the restored config is applied' "$(acct "$log.config")" claude-4
has 'switch not back up: restarted on the old account' "$out" 'W2B did not register a new reader within 2 s; restored W2B to claude-4 in the config and #tmux-sessions, and restarted W2B on claude-4.'
check 'switch not back up: two restarts, new then old' "$(wc -l < "$log.restarts")" 2
FAKE_LIST='"W2B": present; pane alive=yes' FAKE_LS=$OLD AB_SWITCH_VERIFY=2 run_sa --switch W2B claude-5
check 'switch, live before and never re-registered: fails' "$rc $(acct "$config")" '70 claude-4'
FAKE_RESTART_FAIL=1 run_sa --switch W2B claude-5
check 'switch restart fails: restored' "$rc $(acct "$config") $(acct "$log.config")" '70 claude-4 claude-4'
has 'switch restart fails: says the window may be down, with the fix' "$out" "it may be down or still on claude-5. Fix: agent-bus call '#tmux-sessions/ab-dvp@parf.us' 'restart W2B'"
touch "$base/cfgfail"; FAKE_CONFIG_FAIL=$base/cfgfail run_sa --switch W2B claude-5
check 'switch apply fails: restored and re-applied' "$rc $(acct "$config") $(acct "$log.config")" '70 claude-4 claude-4'
check 'switch apply fails: the window is not restarted' "$([[ -e $log.restarts ]] && echo restarted || echo untouched)" untouched
FAKE_LS_AFTER=$NEW AB_SWITCH_VERIFY=2 run_sa --switch W2B claude-5
check 'switch: a name with no record before counts once it registers' "$rc $(acct "$config")" '0 claude-5'
good_cfg
run_sa --switch CEO claude-1; check 'switch CEO: refused' "$rc" 64
AGENT_BUS_NAME='#ab-w2b@parf.us' run_sa --switch W2B claude-1; check "switch the caller's own window: refused" "$rc" 64
run_sa --switch W2B codex; check 'switch to another runtime: refused' "$rc" 64
run_sa --switch W2B claude-9; check 'switch to an unknown account: refused' "$rc" 64
run_sa --switch GATE claude-1; check 'switch a window with no AI: refused' "$rc" 64
check 'refused switches: config unchanged' "$(jq -r '.windows[] | select(.name == "W2B") | .env.AB_ACCOUNT' "$config")" claude-4

echo '# launch.sh'
la() { out=$(PATH=$bin:/usr/bin:/bin AB_ACCOUNT=$1 "$launch" "${@:2}" 2>&1); rc=$?; }
la claude-4 --which; check 'claude-4: ab-claude -4' "$out" 'ab-claude -4'
la claude-1 --which; check 'claude-1: ab-claude alone' "$out" 'ab-claude'
la codex --which; check 'codex: ab-codex' "$out" 'ab-codex'
la glm --which; check 'glm: ab-opencode' "$out" 'ab-opencode'
la none --which; check 'none is not an AI account' "$rc" 64
la '' --restart; check 'no account is refused' "$rc" 64
la claude-4 --model opus --effort max --restart --descr Worker-2a --append-system-prompt-file /r.md
check 'launch: flag from the account, descr gains it, the rest unchanged' "$out" \
    'ab-claude [-4] [--model] [opus] [--effort] [max] [--restart] [--descr] [Worker-2a, account claude-4] [--append-system-prompt-file] [/r.md]'
la codex --descr=W --restart 'a prompt'
check 'launch: --descr= form' "$out" 'ab-codex [--descr=W, account codex] [--restart] [a prompt]'

echo
(( fails == 0 )) && echo "all passed" || echo "$fails failed"
exit $(( fails > 0 ))
