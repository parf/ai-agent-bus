#!/bin/bash
# Development install of the TypeScript web face (Plans/done/R0.8-MVP/web/README.md#process-and-account):
# the agent-bus-web account with this checkout's web directory as home,
# and the locked-down unit; then the admin MCP (docs/admin-mcp.md), under the
# same account and walls. Run with sudo. Idempotent; --remove undoes both.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
here=$(cd "$(dirname "$0")" && pwd -P)
case "$here" in /home/*) echo "the checkout must sit outside /home (ProtectHome=yes): $here" >&2; exit 1 ;; esac
unit=/etc/systemd/system/agent-bus-web.service
admin=/etc/systemd/system/agent-bus-admin-mcp.service
link=/var/lib/agent-bus/web

if [ "${1:-}" = --remove ]; then
  systemctl disable --now agent-bus-admin-mcp.service agent-bus-web.service 2>/dev/null || true
  rm -f "$admin" "$unit"; systemctl daemon-reload
  [ -L "$link" ] && rm -f "$link"
  echo "removed the units and any obsolete link; the agent-bus-web account is kept"
  exit 0
fi

# The hooks belong to the checkout owner. Never install them as a root Git job.
checkout=$(cd "$here/../.." && pwd -P)
if [ -d "$checkout/.git" ] && [ ! -L "$checkout/.git" ]; then
  owner=$(stat -c %U -- "$checkout")
  if ! owner_uid=$(id -u "$owner") || [ "$owner_uid" -eq 0 ]; then
    echo "web install: refusing Ask AI Git hooks in a checkout without a non-root owner" >&2
  elif runuser -u "$owner" -- /bin/sh "$checkout/src/checkout-trust.sh" --install "$checkout"; then
    echo "web install: Ask AI Git hooks installed with .git, .git/hooks and .git/config protected"
  else
    echo "web install: could not install this checkout's Ask AI Git hooks" >&2
  fi
fi

[ -x /usr/bin/bun ] || { echo "the unit runs /usr/bin/bun; install bun there" >&2; exit 1; }
# Its home is its code: it owns nothing and writes nowhere.
if id agent-bus-web >/dev/null 2>&1; then
  if [ "$(getent passwd agent-bus-web | cut -d: -f6)" != "$here" ]; then
    # An account in use cannot be changed: both units that run as it stop
    # first, and restart below.
    systemctl stop agent-bus-admin-mcp.service agent-bus-web.service 2>/dev/null || true
    usermod --home "$here" agent-bus-web
  fi
else
  useradd --system --no-create-home --home-dir "$here" --shell /usr/sbin/nologin agent-bus-web
fi
# The unit may execute bun and the libraries it links here, resolved, and
# nothing else; where a distribution keeps them differs.
paths="ExecPaths=/usr/bin/bun $(ldd /usr/bin/bun | grep -o '/[^ ]* (0x' | cut -d' ' -f1 | xargs -r -n1 readlink -f | tr '\n' ' ')"
sed -e "s|@WEB_DIR@|$here|g" -e "s|^ExecPaths=.*|${paths% }|" "$here/agent-bus-web.service" > "$unit"; chmod 0644 "$unit"

# The admin MCP runs ts-main.ts from the directory above the web code; up is
# its refusal, 401, of a request with no token.
install_admin_mcp() {
  sed -e "s|@WEB_DIR@|$here|g" -e "s|@ROOT@|$(dirname "$here")|g" -e "s|^ExecPaths=.*|${paths% }|" "$here/agent-bus-admin-mcp.service" > "$admin"; chmod 0644 "$admin"
  systemctl daemon-reload
  systemctl enable agent-bus-admin-mcp.service >/dev/null
  systemctl restart agent-bus-admin-mcp.service
  local at
  at=$(sed -n 's/^Environment=AGENT_BUS_ADMIN_MCP_ADDR=//p' "$admin")
  for _ in $(seq 1 50); do
    if [ "$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' -X POST "http://$at/mcp")" = 401 ]; then
      echo "agent-bus-admin-mcp answers on http://$at/mcp"
      return 0
    fi
    sleep 0.2
  done
  echo "agent-bus-admin-mcp did not answer on $at; journalctl -u agent-bus-admin-mcp" >&2
  systemctl status --no-pager agent-bus-admin-mcp.service | tail -15 >&2
  exit 1
}
systemctl daemon-reload
systemctl enable agent-bus-web.service >/dev/null
systemctl restart agent-bus-web.service
addr=$(sed -n 's/^Environment=AGENT_BUS_WEB_ADDR=//p' "$unit")
for _ in $(seq 1 50); do
  if curl -sf --noproxy '*' -o /dev/null "http://$addr/healthz"; then
    [ ! -L "$link" ] || rm -f "$link"
    echo "agent-bus-web answers on http://$addr/"
    install_admin_mcp
    exit 0
  fi
  sleep 0.2
done
echo "agent-bus-web did not answer on $addr; journalctl -u agent-bus-web" >&2
systemctl status --no-pager agent-bus-web.service | tail -15 >&2
exit 1
