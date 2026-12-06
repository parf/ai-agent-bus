#!/bin/bash
# git-install-agents.sh against a fake unit directory, a recording systemctl stub and
# fake people's homes. No host unit, home or service is touched.
set -eu
cd "$(dirname "$0")"
mkdir -p ../tmp
d=$(mktemp -d "$(cd .. && pwd)/tmp/git-install-agents.XXXXXX")
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/bin" "$d/units" "$d/state"
# The stub keeps each unit's state in a file: try-restart restarts only an active unit,
# restart starts any, the way systemctl does.
cat >"$d/bin/systemctl" <<'FAKE'
#!/bin/bash
printf '%s\n' "$*" >>"$CALLS"
u=${!#}; s=$STATE/$u
case $1 in
  try-restart) [ "$u" != "$FAIL_UNIT" ] || exit 1; [ "$(cat "$s" 2>/dev/null)" != active ] || echo restarted >"$s.restarts" ;;
  restart) [ "$u" != "$FAIL_UNIT" ] || exit 1; echo active >"$s"; echo restarted >"$s.restarts" ;;
esac
FAKE
chmod +x "$d/bin/systemctl"
printf '# agent-bus standalone: #up@example.org\n[Unit]\n' >"$d/units/agent-bus-up.service"
printf '# agent-bus standalone: #down@example.org\n[Unit]\n' >"$d/units/agent-bus-down.service"
# Unmarked: the marker text later in the file does not make it ours.
printf '[Unit]\n# agent-bus standalone: #other@example.org\n' >"$d/units/other.service"
echo active >"$d/state/agent-bus-up.service"; echo inactive >"$d/state/agent-bus-down.service"; echo active >"$d/state/other.service"
# One person: a current pack package, a stale one, and an agent of their own.
home=$d/home/alice; pkgs=$home/.local/share/agent-bus/agent.d
mkdir -p "$pkgs/mine"
agents/standalone/tmux-sessions/package.sh "$pkgs/tmux-sessions" >/dev/null
agents/eventlog/package.sh "$pkgs/eventlog" >/dev/null
echo '# an older build' >>"$pkgs/eventlog/agent.json"
echo '{"description": "her own"}' >"$pkgs/mine/agent.json"
# Fixed person ids, never the caller's: run as root, alice would be uid 0, which is not
# a person, and the run would skip her without a word. AB_AS_PERSON=direct runs as the
# caller whatever the ids say.
printf 'alice:x:4242:4242::%s:/bin/bash\nsvc:x:990:990::%s:/sbin/nologin\n' "$home" "$home" >"$d/passwd"
# The fixture checks itself: a pack package the listing would not count fails here.
for p in tmux-sessions eventlog; do
  [ -f "$pkgs/$p/support/agents/VERSION" ] || { echo "fixture: $p was not built as a pack package"; exit 1; }
done
# A tree's bytes: every file's hash and path, and every entry's mode.
tree() { (cd "$1" && find . -type f -print0 | sort -z | xargs -0r sha256sum; find . -printf '%m %p\n' | sort); }
built=$d/built; agents/eventlog/package.sh "$built/eventlog" >/dev/null
mine_before=$(tree "$pkgs/mine"); tmux_before=$(tree "$pkgs/tmux-sessions")
export AB_TEST=1 AB_UNIT_DIR=$d/units AB_SYSTEMCTL=$d/bin/systemctl AB_PASSWD=$d/passwd AB_AS_PERSON=direct CALLS=$d/calls STATE=$d/state FAIL_UNIT=""
: >"$CALLS"
rc=0; out=$(bash ./git-install-agents.sh 2>&1) || rc=$?
# Standalone units: the running marked one restarted, the stopped one still stopped, the unmarked one untouched.
[ -f "$d/state/agent-bus-up.service.restarts" ] || { echo "the running standalone unit was not restarted"; exit 1; }
[ "$(cat "$d/state/agent-bus-down.service")" = inactive ] && [ ! -f "$d/state/agent-bus-down.service.restarts" ] || { echo "the stopped standalone unit was started"; exit 1; }
[ ! -f "$d/state/other.service.restarts" ] || { echo "an unmarked unit was restarted"; exit 1; }
# And exactly the two marked ones, each once, by try-restart.
[ "$(grep -c . "$CALLS")" = 2 ] || { echo "want 2 systemctl calls, got: $(cat "$CALLS")"; exit 1; }
for u in up down; do
  [ "$(grep -cx "try-restart -- agent-bus-$u.service" "$CALLS")" = 1 ] || { echo "agent-bus-$u.service did not get exactly one try-restart: $(cat "$CALLS")"; exit 1; }
done
! grep -q other.service "$CALLS" || { echo "an unmarked unit was touched: $(cat "$CALLS")"; exit 1; }
# User-runner packages: the stale pack package is reinstalled from the build and
# confirmed, one line names it, and nothing else in agent.d changes.
! grep -q '^warning: ' <<<"$out" || { echo "a refreshed package warned: $out"; exit 1; }
grep -Fxq "alice's user-runner packages refreshed: eventlog" <<<"$out" || { echo "no line names the refreshed package: $out"; exit 1; }
[ "$rc" = 0 ] || { echo "a refreshed package exited $rc, want 0: $out"; exit 1; }
[ "$(tree "$pkgs/eventlog")" = "$(tree "$built/eventlog")" ] || { echo "the stale package does not match the build after its refresh: $out"; exit 1; }
[ "$(tree "$pkgs/mine")" = "$mine_before" ] || { echo "the person's own agent changed"; exit 1; }
[ "$(tree "$pkgs/tmux-sessions")" = "$tmux_before" ] || { echo "a current pack package changed"; exit 1; }
# Current packages and the unit failure path: a failed try-restart warns by name and the rest still run.
agents/eventlog/package.sh "$pkgs/eventlog" >/dev/null
: >"$CALLS"; rm -f "$d/state/"*.restarts; FAIL_UNIT=agent-bus-down.service
rc=0; out=$(bash ./git-install-agents.sh 2>&1) || rc=$?
[ "$rc" = 1 ] || { echo "a failed try-restart exited $rc, want 1: $out"; exit 1; }
[[ $out == *"warning: standalone agent-bus-down.service did not restart"* ]] || { echo "no warning naming the failed unit: $out"; exit 1; }
[ "$(grep -c '^warning: ' <<<"$out")" = 1 ] || { echo "current packages warned: $out"; exit 1; }
grep -qx 'try-restart -- agent-bus-up.service' "$CALLS" || { echo "the other unit was skipped after a failure: $(cat "$CALLS")"; exit 1; }
# Everything current and healthy: success, no warning.
FAIL_UNIT=""
out=$(bash ./git-install-agents.sh 2>&1) || { echo "a healthy run failed: $out"; exit 1; }
! grep -q '^warning: ' <<<"$out" || { echo "a healthy run warned: $out"; exit 1; }
# A listing over the cap is not compared: one warning naming the person.
out=$(AB_LIST_CAP=10 bash ./git-install-agents.sh 2>&1) && { echo "an over-cap listing exited 0: $out"; exit 1; }
[ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && [[ $out == *"warning: alice's user-runner package listing is over 10 bytes; not compared"* ]] || { echo "an over-cap listing was not refused by name: $out"; exit 1; }
# --no-package-refresh only names a stale package, with the command that refreshes it.
echo '# an older build' >>"$pkgs/eventlog/agent.json"
stale_before=$(tree "$pkgs/eventlog")
rc=0; out=$(bash ./git-install-agents.sh --no-package-refresh 2>&1) || rc=$?
[ "$rc" = 1 ] || { echo "a stale package under --no-package-refresh exited $rc, want 1: $out"; exit 1; }
[ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && [[ $out == *"warning: alice's user-runner package eventlog differs from this checkout's build; as alice run: $(pwd -P)/agents/eventlog/package.sh ~/.local/share/agent-bus/agent.d/eventlog"* ]] || { echo "the warning does not name the stale package and its refresh: $out"; exit 1; }
[ "$(tree "$pkgs/eventlog")" = "$stale_before" ] || { echo "--no-package-refresh changed the stale package"; exit 1; }
! grep -q refreshed <<<"$out" || { echo "--no-package-refresh reported a refresh: $out"; exit 1; }
out=$(bash ./git-install-agents.sh --no-such-flag 2>&1) && { echo "an unknown option was accepted"; exit 1; }
agents/eventlog/package.sh "$pkgs/eventlog" >/dev/null
# A staging tree package-tree.sh left behind is named, never listed, refreshed or removed.
cp -a "$pkgs/eventlog" "$pkgs/eventlog.new.x"; echo '# an older build' >>"$pkgs/eventlog.new.x/agent.json"
left_before=$(tree "$pkgs/eventlog.new.x")
rc=0; out=$(bash ./git-install-agents.sh 2>&1) || rc=$?
[ "$rc" = 1 ] && [ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && grep -Fxq "warning: alice has a leftover package staging tree ~/.local/share/agent-bus/agent.d/eventlog.new.x; as alice remove it" <<<"$out" || { echo "the leftover staging tree was not named alone: $out"; exit 1; }
[ "$(tree "$pkgs/eventlog.new.x")" = "$left_before" ] || { echo "the leftover staging tree was changed"; exit 1; }
! grep -q refreshed <<<"$out" || { echo "a leftover staging tree was refreshed: $out"; exit 1; }
rm -rf "$pkgs/eventlog.new.x"
# A failed refresh keeps that person's old tree, names the command, and the next person
# is still refreshed. Root writes through 0555, so only a non-root run can check it.
if [ "$(id -u)" != 0 ]; then
  bob=$d/home/bob; agents/eventlog/package.sh "$bob/.local/share/agent-bus/agent.d/eventlog" >/dev/null
  [ -f "$bob/.local/share/agent-bus/agent.d/eventlog/support/agents/VERSION" ] || { echo "fixture: bob's eventlog was not built as a pack package"; exit 1; }
  echo '# an older build' >>"$bob/.local/share/agent-bus/agent.d/eventlog/agent.json"
  echo '# an older build' >>"$pkgs/eventlog/agent.json"; stale_before=$(tree "$pkgs")
  printf 'bob:x:4243:4243::%s:/bin/bash\n' "$bob" >>"$d/passwd"
  mode=$(stat -c %a "$pkgs"); chmod 0555 "$pkgs"
  rc=0; out=$(bash ./git-install-agents.sh 2>&1) || rc=$?
  chmod "$mode" "$pkgs"
  [ "$rc" = 1 ] || { echo "a failed refresh exited $rc, want 1: $out"; exit 1; }
  [ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && [[ $out == *"warning: could not refresh alice's user-runner package eventlog ("*"); as alice run: $(pwd -P)/agents/eventlog/package.sh ~/.local/share/agent-bus/agent.d/eventlog"* ]] || { echo "the failed refresh does not name its command: $out"; exit 1; }
  [ "$(tree "$pkgs")" = "$stale_before" ] || { echo "a failed refresh changed the person's agent.d"; exit 1; }
  grep -Fxq "bob's user-runner packages refreshed: eventlog" <<<"$out" || { echo "the next person was not refreshed after a failure: $out"; exit 1; }
  [ "$(tree "$bob/.local/share/agent-bus/agent.d/eventlog")" = "$(tree "$built/eventlog")" ] || { echo "the next person's package does not match the build"; exit 1; }
  agents/eventlog/package.sh "$pkgs/eventlog" >/dev/null
  sed -i '/^bob:/d' "$d/passwd"
fi
# Both failed listings can leave partial output. Neither may compare it as a package listing.
cat >"$d/bin/timeout" <<'FAKE'
#!/bin/bash
printf '%s\n' 'eventlog partial ./agent.json'
exit "$LISTING_EXIT"
FAKE
chmod +x "$d/bin/timeout"
for listing_exit in 124 7; do
  if [ "$listing_exit" = 124 ]; then
    want="warning: listing alice's user-runner packages timed out; not compared"
  else
    want="warning: could not list alice's user-runner packages; not compared"
  fi
  rc=0; out=$(PATH="$d/bin:$PATH" LISTING_EXIT="$listing_exit" bash ./git-install-agents.sh 2>&1) || rc=$?
  [ "$rc" = 1 ] || { echo "listing exit $listing_exit returned $rc, want 1: $out"; exit 1; }
  [ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && grep -Fxq "$want" <<<"$out" || { echo "listing exit $listing_exit did not give only the expected warning: $out"; exit 1; }
done
# A checkout package that does not build is named, fails the run and changes nothing:
# the script runs from a copy whose eventlog packager fails.
mkdir -p "$d/fake/src/agents/eventlog" "$d/fake/tmp"
cp git-install-agents.sh "$d/fake/src/"
printf '#!/bin/sh\necho "no VERSION here" >&2\nexit 1\n' >"$d/fake/src/agents/eventlog/package.sh"
chmod +x "$d/fake/src/agents/eventlog/package.sh"
echo '# an older build' >>"$pkgs/eventlog/agent.json"; stale_before=$(tree "$pkgs")
rc=0; out=$(bash "$d/fake/src/git-install-agents.sh" 2>&1) || rc=$?
[ "$rc" = 1 ] && [ "$(grep -c '^warning: ' <<<"$out")" = 1 ] && grep -Fxq "warning: could not build eventlog to compare alice's copy" <<<"$out" || { echo "a failed checkout build was not named alone: $out"; exit 1; }
[ "$(tree "$pkgs")" = "$stale_before" ] || { echo "a failed checkout build changed the person's agent.d"; exit 1; }
agents/eventlog/package.sh "$pkgs/eventlog" >/dev/null
# Without AB_TEST the seams are ignored: the real unit directory, systemctl, getent and
# setpriv from PATH (all mocks here), never the listing or the reinstall as the caller.
# The mock lists a stale eventlog every time, so the reinstall runs and its check fails.
mkdir "$d/prod"
printf '#!/bin/bash\nprintf "%%s\\n" "$*" >>"%s/prod-systemctl"\n' "$d" >"$d/prod/systemctl"
printf '#!/bin/bash\necho "alice:x:1234:1235::%s:/bin/bash"\n' "$home" >"$d/prod/getent"
printf '#!/bin/bash\nprintf "%%s\\n" "$@" >>"%s/setpriv-argv"\ncase " $* " in *" sh -c "*) echo "eventlog 0000 ./agent.json" ;; esac\n' "$d" >"$d/prod/setpriv"
chmod +x "$d/prod/"*
: >"$CALLS"
rc=0; out=$(env -u AB_TEST PATH="$d/prod:$PATH" bash ./git-install-agents.sh 2>&1) || rc=$?
[ "$rc" = 1 ] && grep -Fxq "warning: alice's user-runner package eventlog still differs after its refresh; as alice run: $(pwd -P)/agents/eventlog/package.sh ~/.local/share/agent-bus/agent.d/eventlog" <<<"$out" || { echo "the production path did not check its reinstall: $out"; exit 1; }
[ ! -s "$CALLS" ] || { echo "AB_SYSTEMCTL was honoured without AB_TEST: $(cat "$CALLS")"; exit 1; }
[ -f "$d/setpriv-argv" ] || { echo "the listing did not go through setpriv without AB_TEST: $out"; exit 1; }
ids="--reuid=1234
--regid=1235
--init-groups
env
-i
HOME=$home
PATH=/usr/bin:/bin"
want="$ids
sh
-c"
[ "$(head -9 "$d/setpriv-argv")" = "$want" ] || { echo "setpriv argv is not the person's ids, groups and a clean environment: $(cat "$d/setpriv-argv")"; exit 1; }
# List, reinstall, list again: each as the person, the reinstall by the checkout's package.sh.
[ "$(grep -c '^--reuid=' "$d/setpriv-argv")" = 3 ] || { echo "want three setpriv calls: $(cat "$d/setpriv-argv")"; exit 1; }
reinstall=$(awk '/^--reuid=/ { n++ } n == 2' "$d/setpriv-argv")
[ "$reinstall" = "$ids
$(pwd -P)/agents/eventlog/package.sh
$home/.local/share/agent-bus/agent.d/eventlog" ] || { echo "the reinstall is not the checkout's package.sh as the person: $reinstall"; exit 1; }
echo 'git-install try-restarts marked standalone units only and reinstalls stale user-runner pack packages as their person: green'
