#!/bin/bash
# One invocation, one build stamp, every Go program. No source rewriting.
set -euo pipefail
cd "$(dirname "$0")"
# Build outputs are public code and data. Keep the caller's mask outside this script.
umask 022
out=${1:-.}
# An in-place development build and the Git hooks normalize the same paths.
if [ "$out" = . ] && [ -e ../.git ]; then
    sh ./checkout-trust.sh ..
fi
# Create public output directories without inheriting setgid from a shared
# parent. Existing parents belong to the caller.
make_output_dir() {
    [ ! -d "$1" ] || return 0
    make_output_dir "$(dirname "$1")"
    mkdir -- "$1"
    chmod g-s -- "$1"
}

existing_setgid=("")
if [ "$out" != . ]; then
    make_output_dir "$out"
    # Packagers underneath an existing output directory can create or
    # replace directories too. Preserve existing setgid directories by inode
    # and path, so a package staged and renamed onto an old path is still new.
    while IFS= read -r -d '' dir; do
        existing_setgid+=("$(ls -di -- "$dir")")
    done < <(find -H "$out" -type d -perm -2000 -print0)
fi
build_info="$(id -un)@$(hostname) $(date '+%Y-%m-%d %H:%M:%S')"
# A release names the commit it was built from (release.sh passes it).
[ -n "${BUILD_COMMIT:-}" ] && build_info="$build_info $BUILD_COMMIT"
# A source archive inside a checkout would inherit that checkout's VCS metadata.
# PROGRAMS names the packages to build; every program unless a platform builds fewer.
# shellcheck disable=SC2206 # split the optional package list the same as go build
packages=(${PROGRAMS:-./cmd/...})
targets=$(GOBIN= go list -f '{{if eq .Name "main"}}{{.Target}}{{end}}' "${packages[@]}")
go build -buildvcs=false -ldflags "-X 'github.com/parf/ai-agent-bus/internal/version.Build=$build_info'" -o "$out/" "${packages[@]}"
# An up-to-date executable may still have the mode from an earlier build.
while IFS= read -r target; do
    [ -n "$target" ] || continue
    chmod 0755 -- "$out/${target##*/}"
done <<<"$targets"
# A self-contained runtime tree; npm publication remains an R1 deliverable.
if [ "$out" != . ]; then
    install -m 0755 agent-bus-token "$out/agent-bus-token"
    mkdir -p "$out/mcp" "$out/launchers" "$out/internal/version" "$out/internal/capabilities"
    # The MCP face, the launcher and the web face as one self-contained
    # binary (ts-main.ts): a release needs no bun or Node. BUN_TARGET picks
    # another platform, e.g. bun-linux-arm64 beside GOARCH=arm64.
    AGENT_BUS_BUILD_VERSION=$(cat internal/version/VERSION) AGENT_BUS_BUILD_INFO="$build_info" \
        bun build --compile --target="${BUN_TARGET:-bun}" ts-main.ts --outfile "$out/agent-bus-ts" --env 'AGENT_BUS_BUILD_*' >/dev/null
    chmod 0755 -- "$out/agent-bus-ts"
    install -m 0755 launchers/agent-bus-mcp "$out/agent-bus-mcp"
    install -m 0644 internal/version/VERSION "$out/internal/version/VERSION"
    # The admin capability list: the web face imports it from ../internal, as it reads VERSION.
    install -m 0644 internal/capabilities/capabilities.json "$out/internal/capabilities/capabilities.json"
    mkdir -p "$out/.claude-plugin" "$out/plugin/.claude-plugin" "$out/plugin/commands"
    install -m 0644 .claude-plugin/marketplace.json "$out/.claude-plugin/"
    # The plugin starts the compiled face by its name on PATH (setup links it).
    sed 's|"command": "bun",|"command": "agent-bus-mcp",|; s|"args": \["${CLAUDE_PLUGIN_ROOT}/channel.ts"\]|"args": ["channel"]|' \
        plugin/.claude-plugin/plugin.json >"$out/plugin/.claude-plugin/plugin.json"
    # Both halves, or the face would start outside ab-claude in every session.
    grep -q '"command": "agent-bus-mcp"' "$out/plugin/.claude-plugin/plugin.json"
    grep -q '"args": \["channel"\]' "$out/plugin/.claude-plugin/plugin.json"
    ! grep -q 'channel\.ts\|"bun"' "$out/plugin/.claude-plugin/plugin.json"
    chmod 0644 -- "$out/plugin/.claude-plugin/plugin.json"
    install -m 0644 mcp/tags.ts "$out/mcp/"
    install -m 0644 plugin/channel.ts "$out/plugin/"
    install -m 0644 plugin/commands/ls.md plugin/commands/send.md "$out/plugin/commands/"
    for skill in plugin/skills/*/SKILL.md; do
        install -d -m 0755 "$out/${skill%/*}"
        install -m 0644 "$skill" "$out/$skill"
    done
    # The web face is TypeScript run from source by the system bun, under its
    # own account and unit (docs/08-processes.md#the-web-face): its sources and
    # unit, without tests, development scripts or build tooling.
    web_stage=$(mktemp -d "$out/.web.XXXXXX")
    trap 'rm -rf -- "$web_stage"' EXIT
    tar -C web --exclude=node_modules --exclude=test --exclude=bun.lock \
        --exclude=install-dev.sh --exclude=probe-unit.sh --exclude='*.local*' -cf - . | tar -xf - -C "$web_stage"
    # The release's unit runs the compiled face; setup fills @ROOT@.
    sed 's|^ExecStart=/usr/bin/bun run @WEB_DIR@/server.ts$|ExecStart=@ROOT@/agent-bus-ts web|; s|^ExecPaths=/usr/bin/bun |ExecPaths=@ROOT@/agent-bus-ts |' \
        web/agent-bus-web.service >"$web_stage/agent-bus-web.service"
    grep -q '^ExecStart=@ROOT@/agent-bus-ts web$' "$web_stage/agent-bus-web.service"
    grep -q '^ExecPaths=@ROOT@/agent-bus-ts ' "$web_stage/agent-bus-web.service"
    # The admin MCP's unit runs the same compiled binary (docs/admin-mcp.md).
    sed 's|^ExecStart=/usr/bin/bun run @ROOT@/ts-main.ts admin-mcp$|ExecStart=@ROOT@/agent-bus-ts admin-mcp|; s|^ExecPaths=/usr/bin/bun |ExecPaths=@ROOT@/agent-bus-ts |' \
        web/agent-bus-admin-mcp.service >"$web_stage/agent-bus-admin-mcp.service"
    grep -q '^ExecStart=@ROOT@/agent-bus-ts admin-mcp$' "$web_stage/agent-bus-admin-mcp.service"
    grep -q '^ExecPaths=@ROOT@/agent-bus-ts ' "$web_stage/agent-bus-admin-mcp.service"
    # Source files may themselves come from an archive unpacked with a private mask.
    # Normalize only the staged Web Face files before copying them to the output.
    find "$web_stage" -type d -exec chmod 0755 {} +
    find "$web_stage" -type f -exec chmod u=rwX,go=rX {} +
    mkdir -p "$out/web"
    cp -pR "$web_stage/." "$out/web/"
    install -m 0755 launchers/ab-claude launchers/ab-codex launchers/ab-opencode launchers/ab-agy "$out/launchers/"
    install -m 0644 launchers/review-settings.json.dist "$out/launchers/"
    ln -sf launchers/ab-claude "$out/ab-claude"
    ln -sf launchers/ab-codex "$out/ab-codex"
    ln -sf launchers/ab-opencode "$out/ab-opencode"
    ln -sf launchers/ab-agy "$out/ab-agy"
    install -m 0644 ../LICENSE.md "$out/LICENSE.md"
    install -d -m 0755 "$out/licenses"
    install -m 0644 ../licenses/NOTICE.md "$out/licenses/NOTICE.md"
    install -m 0644 INSTALL.md "$out/INSTALL.md"
    install -m 0644 INSTALL-linux.md "$out/INSTALL-linux.md"
    install -m 0644 INSTALL-macos-user.md "$out/INSTALL-macos-user.md"
    install -m 0644 INSTALL-macos.md "$out/INSTALL-macos.md"
    agents/package.sh "$out" >&2
    # Include modes copied from sources (e.g. the staged Web Face).
    while IFS= read -r -d '' dir; do
        entry=$(ls -di -- "$dir")
        for old in "${existing_setgid[@]}"; do
            [ "$entry" != "$old" ] || continue 2
        done
        chmod g-s -- "$dir"
    done < <(find -H "$out" -type d -perm -2000 -print0)
    # Check the final stage, including Bun and ELF files copied by packagers.
    target_os=$(go env GOOS)
    if [ "$target_os" = linux ]; then
        bash ./check-linux-glibc.sh "$out"
    fi
fi
