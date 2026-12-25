#!/bin/sh
# Package the Nextcloud Talk agent for a runner's agent.d: one bundled nc-talk.js (the agent, the shared
# router and subscription engine, and the TypeScript client) with agent.json. The sandbox mounts only
# this package; no runtime import reaches the checkout.
#   src/agents/nc-talk/package.sh /var/lib/agent-bus/agent.d/nc-talk
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dest=${1:?usage: package.sh <agent.d/nc-talk>}
tmp=$(mktemp -d "${dest%/}.new.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
# The client reads the bus's version file beside the checkout; the bundle has no checkout around it,
# so the version is written in at build time.
AGENT_BUS_BUILD_VERSION=$(cat "$here/../../internal/version/VERSION") \
  bun build "$here/nc-talk.ts" --target=bun --outfile "$tmp/nc-talk.js" --env 'AGENT_BUS_BUILD_*' >/dev/null
install -d -m 0755 "$tmp/licenses"
install -m 0644 "$here/../../../licenses/NOTICE.md" "$tmp/licenses/NOTICE.md"
sed 's|"command": "./nc-talk.ts"|"command": "./nc-talk.js"|' "$here/agent.json" >"$tmp/agent.json"
grep -q '"command": "./nc-talk.js"' "$tmp/agent.json"
install -m 0644 "$here/env.dist" "$tmp/env.dist"
# The runner's account reads it: the code holds no secret.
chmod 0755 "$tmp" "$tmp/nc-talk.js"
chmod 0644 "$tmp/agent.json"
rm -rf "$dest.old"; [ ! -e "$dest" ] || mv "$dest" "$dest.old"
mv "$tmp" "$dest"; trap - EXIT
rm -rf "$dest.old"
echo "packaged the Nextcloud Talk agent into $dest"
