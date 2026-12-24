#!/usr/bin/env bash
# Deploy one commit to this node: the only way the live daemon and launchers
# change. Nothing is served from the working tree, so uncommitted edits —
# yours or another worker's — never reach the live node.
#
#   sudo ./release.sh             build HEAD, switch to it, restart, verify
#   sudo ./release.sh <commit>    the same for any commit
#   sudo ./release.sh --rollback  switch back to the previous release
#
# Layout: /usr/local/lib/agent-bus/releases/<version>-<sha>/ holds one built
# program directory (build.sh <out>); /usr/local/lib/agent-bus/current points
# at the live one and is switched with one rename; /usr/local/bin links go
# through current. The last five releases are kept for --rollback.
set -euo pipefail
cd "$(dirname "$0")"
src="$(pwd -P)"
root=/usr/local/lib/agent-bus
bindir=/usr/local/bin
unit=agent-busd.service
progs=(agent-bus agent-busd agent-bus-admin agent-bus-runner agent-bus-setup)
scripts=(agent-bus-token)
launchers=(ab-claude ab-codex ab-opencode ab-agy)
keep=5

[ "$(id -u)" = 0 ] || { echo "run as root: sudo $0 $*" >&2; exit 1; }
owner=$(stat -c %U "$src")
as_owner() { sudo -u "$owner" -- "$@"; }

prepare_release_dirs() (
    umask 022
    mkdir -p "$(dirname "$root")"
    for dir in "$root" "$root/releases"; do
        if [ ! -d "$dir" ]; then
            mkdir -- "$dir"
            chmod g-s -- "$dir"
        fi
    done
    # The requested commit may have an older build.sh. Normalize its staged
    # output before cp -a carries those modes into the installed tree.
    find "$1" -type d -perm -2000 -exec chmod g-s -- {} +
)

validate_release() { # current build layout only, before changing any installed link
    for p in "${progs[@]}" "${scripts[@]}" agent-bus-ts; do
        [ -f "$1/$p" ] && [ -x "$1/$p" ] || { echo "unsupported release layout: missing executable $p" >&2; return 1; }
    done
    for p in "${launchers[@]}"; do
        [ -f "$1/launchers/$p" ] && [ -x "$1/launchers/$p" ] || { echo "unsupported release layout: missing launcher $p" >&2; return 1; }
    done
    for p in agent-bus-web mcp/server.js launchers/launcher.js; do
        [ ! -e "$1/$p" ] && [ ! -L "$1/$p" ] || { echo "unsupported release layout: obsolete $p" >&2; return 1; }
    done
    [ -f "$1/internal/version/VERSION" ] && [ -f "$1/agents/VERSION" ] && [ -f "$1/agents/protocol.json" ] && [ -f "$1/web/agent-bus-web.service" ] || { echo "unsupported release layout: incomplete metadata" >&2; return 1; }
}

# check_admin_mcp asks the admin MCP, where systemd runs it, for its refusal of
# a request with no token. Only this host is asked: a numeric loopback address
# or one this host holds, on a numeric port; anything else is not checked.
check_admin_mcp() {
    local env addr tls host port dial at url name probe
    env=$(systemctl show agent-bus-admin-mcp.service -p Environment --value | tr ' ' '\n')
    addr=$(echo "$env" | sed -n 's/^AGENT_BUS_ADMIN_MCP_ADDR=//p')
    tls=$(echo "$env" | sed -n 's/^AGENT_BUS_ADMIN_MCP_TLS_DIR=//p')
    addr=${addr:-127.0.0.1:6782}
    host=${addr%:*} port=${addr##*:}
    host=${host#[} host=${host%]}
    case $host in 0.0.0.0|''|localhost) dial=127.0.0.1 ;; ::) dial=::1 ;; *) dial=$host ;; esac
    if ! { loopback_literal "$dial" || ip -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 | grep -qxF -- "$dial"; } \
        || ! [[ $port =~ ^[0-9]{1,5}$ ]] || (( 10#$port < 1 || 10#$port > 65535 )); then
        echo "admin MCP: AGENT_BUS_ADMIN_MCP_ADDR=$addr is not an address and port of this host; not checked" >&2
        return 0
    fi
    at=$dial
    case $at in *:*) at="[$at]" ;; esac
    # No .curlrc, no proxy, no redirect followed, no token sent; so the certificate is not checked.
    probe=(-q -s --noproxy '*' -o /dev/null -w '%{http_code}' -X POST)
    url="http://$at:$port/mcp"
    # Over TLS it answers only to its certificate's names: ask by one, dialed on this host.
    if [ -n "$tls" ]; then
        name=$(openssl x509 -in "$tls/cert.pem" -noout -ext subjectAltName 2>/dev/null | tr ',' '\n' | sed -n 's/^ *DNS://p; s/^ *IP Address://p' | head -1 | sed 's/^\*/setup-probe/')
        case $name in
            ''|*[!A-Za-z0-9.:-]*) echo "admin MCP: its certificate names no host to ask; not checked" >&2; return 0 ;;
            *:*) name="[$name]" ;;
        esac
        url="https://$name:$port/mcp"
        probe+=(-k --resolve "$name:$port:$at")
    fi
    for _ in $(seq 1 50); do [ "$(curl "${probe[@]}" "$url")" = 401 ] && break; sleep 0.2; done
    [ "$(curl "${probe[@]}" "$url")" = 401 ] && echo "admin MCP: agent-bus-admin-mcp answers on $url" \
        || echo "admin MCP: agent-bus-admin-mcp did not answer at $url; journalctl -u agent-bus-admin-mcp" >&2
}

# loopback_literal: 127.x.y.z with octets 0-255 written without leading zeros, or ::1; never a name.
loopback_literal() {
    local o
    [ "$1" = ::1 ] && return 0
    # No leading zero: curl reads 127.0.0.01 as a name, not an address.
    [[ $1 =~ ^127\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$ ]] || return 1
    for o in "${BASH_REMATCH[@]:1}"; do (( 10#$o <= 255 )) || return 1; done
}

switch() { # release-dir
    validate_release "$1"
    # Relative, as a packaged install writes it: agent-bus-setup refuses an
    # absolute current link.
    ln -sfn "releases/$(basename "$1")" "$root/current.new"
    mv -T "$root/current.new" "$root/current"
    for p in "${progs[@]}" "${scripts[@]}"; do ln -sfn "$root/current/$p" "$bindir/$p"; done
    for p in "${launchers[@]}"; do ln -sfn "$root/current/launchers/$p" "$bindir/$p"; done
    if command -v restorecon >/dev/null && [ "$(getenforce 2>/dev/null)" != Disabled ]; then
        restorecon -RF "$root" >/dev/null
    fi
    systemctl restart "$unit"
    want=$(cat "$1/internal/version/VERSION")
    for _ in $(seq 1 50); do
        systemctl is-active --quiet "$unit" && "$bindir/agent-busd" --version 2>/dev/null | grep -x "$want" >/dev/null && break
        sleep 0.2
    done
    systemctl is-active --quiet "$unit" || { echo "$unit did not start; roll back with: sudo $0 --rollback" >&2; exit 1; }
    echo "live: $(basename "$1") ($("$bindir/agent-busd" --version | tail -1); agents: $(tr -d '[:space:]' < "$1/agents/VERSION"))"
    # The web face is its own unit: restarted so it serves the same release.
    if [ -f /etc/systemd/system/agent-bus-web.service ]; then
        systemctl restart agent-bus-web.service
        addr=$(systemctl show agent-bus-web.service -p Environment --value | tr ' ' '\n' | sed -n 's/^AGENT_BUS_WEB_ADDR=//p')
        for _ in $(seq 1 50); do curl -sf --noproxy '*' -o /dev/null "http://${addr:-127.0.0.1:6780}/healthz" && break; sleep 0.2; done
        curl -sf --noproxy '*' -o /dev/null "http://${addr:-127.0.0.1:6780}/healthz" && echo "web: agent-bus-web answers on http://${addr:-127.0.0.1:6780}/" \
            || echo "web: agent-bus-web did not answer; journalctl -u agent-bus-web" >&2
    fi
    # The admin MCP runs the same release; up is its refusal of a request with no token.
    if [ -f /etc/systemd/system/agent-bus-admin-mcp.service ]; then
        systemctl restart agent-bus-admin-mcp.service
        check_admin_mcp
    fi
}

if [ "${1:-}" = --rollback ]; then
    now=$(readlink -f "$root/current")
    prev=$(ls -1dt "$root"/releases/*/ | sed 's:/$::' | { grep -vxF "$now" || :; } | sed -n 1p)
    [ -n "$prev" ] || { echo "no earlier release to roll back to" >&2; exit 1; }
    switch "$prev"
    exit 0
fi

commit=$(as_owner git -C "$src" rev-parse --verify "${1:-HEAD}^{commit}")
sha=${commit:0:7}
version=$(as_owner git -C "$src" show "$commit:src/internal/version/VERSION" | tr -d '[:space:]')
dest="$root/releases/$version-$sha"
if [ ! -x "$dest/agent-busd" ]; then
    work=$(as_owner mktemp -d "$src/../tmp/release.XXXXXX")
    trap 'rm -rf "$work"' EXIT
    as_owner chmod g-s -- "$work"
    as_owner sh -c "git -C '$src/..' archive '$commit' src LICENSE.md licenses | tar -x -C '$work'"
    # The MCP face's dependencies are not in Git; hard links cost nothing.
    as_owner cp -al "$src/mcp/node_modules" "$work/src/mcp/node_modules"
    as_owner cp -al "$src/clients/typescript/node_modules" "$work/src/clients/typescript/node_modules"
    as_owner env BUILD_COMMIT="$sha" "$work/src/build.sh" "$work/out" >/dev/null
    prepare_release_dirs "$work/out"
    cp -a "$work/out" "$dest.new"
    chown -R root:root "$dest.new"
    chmod -R go-w "$dest.new"
    mv -T "$dest.new" "$dest"
fi
switch "$dest"
# Keep the newest few, and always the live one.
live=$(readlink -f "$root/current")
ls -1dt "$root"/releases/*/ | sed 's:/$::' | tail -n +$((keep + 1)) | while read -r old; do
    [ "$old" = "$live" ] || rm -rf "$old"
done
