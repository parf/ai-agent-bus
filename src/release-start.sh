#!/bin/bash
# The programs of a finished release start on this machine, whose system and CPU the archives
# must be for: the release workflow runs it on a Mac before anything is published.
#
#   src/release-start.sh <archive.tar.gz>...
#
# No account, no bus and no AI program is needed; HOME and PATH are its own.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
[ $# -gt 0 ] || { echo 'usage: release-start.sh <archive.tar.gz>...' >&2; exit 2; }
fail() { echo "release-start: $*" >&2; exit 1; }
# Manifest and files, and every program's --version against the source; "read" is what it says
# of an archive for another machine, where it starts nothing.
said=$(LC_ALL=C "$here/release-verify.sh" "$@") || fail 'release-verify.sh refused an archive'
echo "$said"
[ "$(grep -c ', queried)$' <<<"$said")" = $# ] || fail 'an archive is not for this machine: its programs were not started'
work=$(mktemp -d "${TMPDIR:-/tmp}/release-start.XXXXXX")
trap 'rm -rf "${work:?}"' EXIT
mkdir "$work/home"
for archive; do
  name=$(basename "$archive" .tar.gz)
  mkdir "$work/$name.d"
  tar -xzf "$archive" -C "$work/$name.d"
  root=$work/$name.d/$name
  # Only the full macOS edition carries one.
  [ ! -e "$root/tools/tmux" ] || "$root/tools/tmux" -V || fail "$name: tools/tmux -V"
  for script in ab-claude ab-codex ab-opencode ab-agy; do
    rc=0
    out=$(env -i HOME="$work/home" PATH=/usr/bin:/bin "$root/launchers/$script" --help </dev/null 2>&1) || rc=$?
    [ $rc = 0 ] && [[ $'\n'$out == *$'\n'"$script: "* ]] || fail "$name: $script --help: exit $rc, $out"
  done
  # The line by which Claude's plugin starts the bus tools. Without ab-claude they say so and end.
  python3 -I - "$root" "$work/home" <<'PYTHON' || fail "$name: Claude's start line"
import json, subprocess, sys
root, home = sys.argv[1:]
with open(root + '/plugin/.claude-plugin/plugin.json') as f:
    server = json.load(f)['mcpServers']['agent-bus']
ask = {'jsonrpc': '2.0', 'id': 1, 'method': 'initialize',
       'params': {'protocolVersion': '2025-06-18', 'capabilities': {}, 'clientInfo': {'name': 'release-start', 'version': '1'}}}
got = subprocess.run([server['command'], *server['args']], input=json.dumps(ask) + '\n', capture_output=True, text=True, timeout=60,
                     env={'HOME': home, 'PATH': root + ':/usr/bin:/bin', **server['env']})
if got.returncode or got.stdout or 'agent-bus channel: start this session with ab-claude' not in got.stderr.splitlines():
    sys.exit(f'exit {got.returncode}, {got.stdout!r}, {got.stderr!r}')
PYTHON
  echo "release-start: $name: ab-claude, ab-codex, ab-opencode, ab-agy and Claude's start line ok"
done
