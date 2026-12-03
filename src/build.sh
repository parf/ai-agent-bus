#!/bin/bash
# One invocation, one build stamp, every Go program. No source rewriting.
set -euo pipefail
cd "$(dirname "$0")"
out=${1:-.}
build_info="$(id -un)@$(hostname) $(date '+%Y-%m-%d %H:%M:%S')"
# A release names the commit it was built from (release.sh passes it).
[ -n "${BUILD_COMMIT:-}" ] && build_info="$build_info $BUILD_COMMIT"
# A source archive inside a checkout would inherit that checkout's VCS metadata.
# PROGRAMS names the packages to build; every program unless a platform builds fewer.
# shellcheck disable=SC2206 # split the optional package list the same as go build
packages=(${PROGRAMS:-./cmd/...})
targets=$(GOBIN= go list -f '{{if eq .Name "main"}}{{.Target}}{{end}}' "${packages[@]}")
go build -buildvcs=false -ldflags "-X 'github.com/parf/ai-agent-bus/internal/version.Build=$build_info'" -o "$out/" "${packages[@]}"
# Go applies the caller's umask and can reuse an up-to-date executable.
while IFS= read -r target; do
    [ -n "$target" ] || continue
    chmod 0755 -- "$out/${target##*/}"
done <<<"$targets"
# A self-contained runtime tree; npm publication remains an R1 deliverable.
if [ "$out" != . ]; then
    install -m 0755 agent-bus-token "$out/agent-bus-token"
    mkdir -p "$out/mcp" "$out/launchers" "$out/internal/version"
    # The MCP face, the launcher and the web face as one self-contained
    # binary (ts-main.ts): a release needs no bun or Node. BUN_TARGET picks
    # another platform, e.g. bun-linux-arm64 beside GOARCH=arm64.
    AGENT_BUS_BUILD_VERSION=$(cat internal/version/VERSION) AGENT_BUS_BUILD_INFO="$build_info" \
        bun build --compile --target="${BUN_TARGET:-bun}" ts-main.ts --outfile "$out/agent-bus-ts" --env 'AGENT_BUS_BUILD_*' >/dev/null
    cp internal/version/VERSION "$out/internal/version/VERSION"
    mkdir -p "$out/.claude-plugin" "$out/plugin/.claude-plugin" "$out/plugin/commands"
    cp .claude-plugin/marketplace.json "$out/.claude-plugin/"
    # The plugin starts the compiled face by its name on PATH (setup links it).
    sed 's|"command": "bun",|"command": "agent-bus-mcp",|; s|"args": \["${CLAUDE_PLUGIN_ROOT}/channel.ts"\]|"args": ["channel"]|' \
        plugin/.claude-plugin/plugin.json >"$out/plugin/.claude-plugin/plugin.json"
    # Both halves, or the face would start outside ab-claude in every session.
    grep -q '"command": "agent-bus-mcp"' "$out/plugin/.claude-plugin/plugin.json"
    grep -q '"args": \["channel"\]' "$out/plugin/.claude-plugin/plugin.json"
    ! grep -q 'channel\.ts\|"bun"' "$out/plugin/.claude-plugin/plugin.json"
    cp mcp/tags.ts "$out/mcp/"
    cp plugin/channel.ts "$out/plugin/"
    cp plugin/commands/ls.md plugin/commands/send.md "$out/plugin/commands/"
    # The web face is TypeScript run from source by the system bun, under its
    # own account and unit (docs/08-processes.md#the-web-face): its sources and
    # unit, without tests, development scripts or build tooling.
    mkdir -p "$out/web"
    tar -C web --exclude=node_modules --exclude=test --exclude=bun.lock \
        --exclude=install-dev.sh --exclude=probe-unit.sh --exclude='*.local*' -cf - . | tar -xf - -C "$out/web"
    # The release's unit runs the compiled face; setup fills @ROOT@.
    sed 's|^ExecStart=/usr/bin/bun run @WEB_DIR@/server.ts$|ExecStart=@ROOT@/agent-bus-ts web|; s|^ExecPaths=/usr/bin/bun |ExecPaths=@ROOT@/agent-bus-ts |' \
        web/agent-bus-web.service >"$out/web/agent-bus-web.service"
    grep -q '^ExecStart=@ROOT@/agent-bus-ts web$' "$out/web/agent-bus-web.service"
    grep -q '^ExecPaths=@ROOT@/agent-bus-ts ' "$out/web/agent-bus-web.service"
    cp launchers/ab-claude launchers/ab-codex launchers/ab-opencode launchers/ab-opencode1 "$out/launchers/"
    cp launchers/review-settings.json.dist "$out/launchers/"
    ln -sf launchers/ab-claude "$out/ab-claude"
    ln -sf launchers/ab-codex "$out/ab-codex"
    ln -sf launchers/ab-opencode "$out/ab-opencode"
    ln -sf launchers/ab-opencode1 "$out/ab-opencode1"
    cp ../LICENSE.md "$out/LICENSE.md"
    install -d -m 0755 "$out/licenses"
    cp ../licenses/NOTICE.md "$out/licenses/NOTICE.md"
    cp INSTALL.md "$out/INSTALL.md"
    agents/package.sh "$out" >&2
fi
