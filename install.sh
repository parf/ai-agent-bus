#!/bin/sh
# agent-bus installer: curl -fsSL https://raw.githubusercontent.com/parf/ai-agent-bus/main/install.sh | sh
#
#   sh install.sh                 the full node: needs root (asks for sudo), then agent-bus-setup
#   sh install.sh --client        the client edition into ~/.local, no root
#   sh install.sh --version <MAJOR.MINOR.PATCH> a given release instead of the latest; also the only way to go back
#   sh install.sh --client --rollback   switch the client edition back to its previous release
#   sh install.sh -- <setup args> everything after -- goes to agent-bus-setup (full node)
#
# Nothing is unpacked before the release archive's SHA256SUMS hash is verified; a full node verifies again as root. Running it
# again updates, keeping configuration and data and the previous release for
# rollback. Docs: docs/07-setup.md#simple-install
#
# The whole script is functions, and main is called on its last line, so a
# download cut short runs nothing.

set -eu

RELEASES="https://github.com/parf/ai-agent-bus/releases"

say() { printf 'agent-bus install: %s\n' "$*" >&2; }
die() { say "$*"; exit 1; }

fetch() { # url file
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 -o "$2" "$1"
    elif command -v wget >/dev/null 2>&1; then
        wget -q --https-only -O "$2" "$1"
    else
        die "needs curl or wget"
    fi
}

# Whether version $1 is older than $2.
older() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$1" ]; }

# macOS has shasum, not sha256sum, and neither find -printf nor mv -T: the
# helpers say what they mean with tools both systems have.
sha256() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
sha256_ok() { sha256 -c "$@" >/dev/null 2>&1; } # sha256_ok <list>: every file in it matches

# The names of the release directories in $1 other than $2 and $3.
other_releases() {
    for d in "$1"/releases/*/; do
        [ -d "$d" ] || continue
        b=$(basename "$d")
        [ "$b" = "$2" ] || [ "$b" = "$3" ] || printf '%s\n' "$b"
    done
}

# The client keeps two releases: current, and the one it replaced.
client_rollback() { # root bin
    current=$(readlink "$1/current" 2>/dev/null) || die "no client edition is installed in $1"
    current=$(basename "$current")
    previous=$(other_releases "$1" "$current" "$current")
    [ -n "$previous" ] && [ "$(printf '%s\n' "$previous" | wc -l)" -eq 1 ] || die "no single previous release is kept in $1/releases"
    client_switch "$1" "$2" "$previous"
    say "rolled back from $current to $previous"
}

client_links="agent-bus agent-bus-runner agent-bus-mcp ab-claude ab-codex ab-opencode ab-agy"
# What those links point at, in the release.
client_files="agent-bus agent-bus-runner agent-bus-ts launchers/ab-claude launchers/ab-codex launchers/ab-opencode launchers/ab-agy"

# Refuse before anything is moved when a command name is a real file.
client_preflight() { # bin
    for p in $client_links; do
        if [ -e "$1/$p" ] && [ ! -L "$1/$p" ]; then
            die "$1/$p is not a link this installer made; move it and run again"
        fi
    done
}

client_validate() { # release directory
    (cd "$1" && sha256_ok MANIFEST.sha256) || die "client release does not match its manifest"
    for p in $client_files; do
        grep -qxE "[0-9a-f]{64}  $p" "$1/MANIFEST.sha256" && [ -f "$1/$p" ] && [ -x "$1/$p" ] ||
            die "client release is not the current layout: $p is missing"
    done
}

client_switch() { # root bin release
    client_validate "$1/releases/$3"
    ln -sfn "releases/$3" "$1/current.new"
    # Atomic where mv -T exists; where it does not (macOS), the link is replaced in place.
    mv -T "$1/current.new" "$1/current" 2>/dev/null || { ln -sfn "releases/$3" "$1/current"; rm -f "$1/current.new"; }
    mkdir -p "$2"
    for p in agent-bus agent-bus-runner; do ln -sfn "$1/current/$p" "$2/$p"; done
    # The Claude plugin starts the compiled MCP face by this name on PATH.
    ln -sfn "$1/current/agent-bus-ts" "$2/agent-bus-mcp"
    for p in ab-claude ab-codex ab-opencode ab-agy; do ln -sfn "$1/current/launchers/$p" "$2/$p"; done
}

# Run as root on a full node: copy the archive into a root-owned directory,
# check its checksum and manifest again there, and only then run its
# setup. A user-owned tree is never executed by root. $1 archive, $2 hash,
# $3 name, the rest for setup.
# shellcheck disable=SC2016 # expanded by the root shell that runs it
ROOT_INSTALL='set -eu
archive=$1 want=$2 name=$3; shift 3
umask 022
mkdir -p /usr/local/lib
stage=$(mktemp -d /usr/local/lib/.agent-bus-install.XXXXXX)
trap "rm -rf \"$stage\"" EXIT INT TERM
cp "$archive" "$stage/release.tar.gz"
[ "$(sha256sum "$stage/release.tar.gz" | cut -d" " -f1)" = "$want" ] || { echo "agent-bus install: the archive changed after verification: nothing installed" >&2; exit 1; }
mkdir "$stage/x"
tar -xzf "$stage/release.tar.gz" -C "$stage/x" --no-same-owner
[ "$(ls -A "$stage/x")" = "$name" ] || { echo "agent-bus install: the archive does not hold exactly $name" >&2; exit 1; }
(cd "$stage/x/$name" && sha256sum -c --quiet MANIFEST.sha256) || { echo "agent-bus install: the archive does not match its own manifest" >&2; exit 1; }
"$stage/x/$name/agent-bus-setup" "$@"'

main() {
    edition=full version="" rollback=""
    while [ $# -gt 0 ]; do
        case $1 in
            --client) edition=client ;;
            --version) [ $# -ge 2 ] || die "--version needs a version"; version=$2; shift ;;
            --version=*) version=${1#--version=} ;;
            --rollback) rollback=1 ;;
            --) shift; break ;;
            --help) sed -n '2,14p' "$0" 2>/dev/null || true; exit 0 ;;
            *) die "unknown option $1 (setup options go after --)" ;;
        esac
        shift
    done
    croot=$HOME/.local/lib/agent-bus cbin=$HOME/.local/bin
    if [ -n "$rollback" ]; then
        [ "$edition" = client ] || die "--rollback is for --client; a full node rolls back with agent-bus-setup"
        client_preflight "$cbin"
        client_rollback "$croot" "$cbin"
        return
    fi

    case $(uname -s) in
        Linux) os=linux ;;
        Darwin) os=darwin ;;
        *) die "Linux and macOS only, not $(uname -s)" ;;
    esac
    cpu=$(uname -m) || cpu=unknown
    if [ "$os" = darwin ] && [ "$cpu" != arm64 ]; then
        # A shell under Rosetta says x86_64 on Apple silicon too; the hardware's own answer counts.
        [ "$(PATH=$PATH:/usr/sbin; sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ] ||
            die "AgentBus for macOS is now made for Apple silicon only, no longer for Intel. Nothing was downloaded, and an installed version stays as it is"
        cpu=arm64
    fi
    [ "$os" = linux ] || [ "$edition" = client ] || die "on macOS only the client edition installs: use --client"
    case $cpu in
        x86_64|amd64) arch=x86_64 ;;
        aarch64|arm64) arch=aarch64 ;;
        *) die "no release for CPU $cpu" ;;
    esac
    if ! command -v tar >/dev/null 2>&1; then
        case $os in
            linux)
                if command -v dnf >/dev/null 2>&1; then die "needs tar; run sudo dnf install tar"; fi
                if command -v apt >/dev/null 2>&1; then die "needs tar; run sudo apt install tar"; fi
                die "needs tar; install tar with your distribution's package manager (src/INSTALL.md)" ;;
            darwin) die "needs tar; restore the system tar command (/usr/bin/tar)" ;;
        esac
    fi
    command -v sort >/dev/null 2>&1 || die "needs sort"
    command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 || die "needs sha256sum or shasum"
    # The runner sandboxes its agents with bubblewrap by default and refuses
    # one it cannot sandbox; the install works without it, so only say so.
    # macOS has no sandbox at all, so there the warning would only mislead.
    [ "$os" = darwin ] || command -v bwrap >/dev/null 2>&1 ||
        say "warning: bubblewrap (bwrap) is not installed: the runner will refuse sandboxed agents until it is"
    case $version in
        "") ;;
        *[!0-9.]*|.*|*.|*..*) die "a version is MAJOR.MINOR.PATCH, not $version" ;;
    esac

    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT INT TERM
    if [ -n "$version" ]; then base="$RELEASES/download/v$version"; else base="$RELEASES/latest/download"; fi
    fetch "$base/SHA256SUMS" "$work/SHA256SUMS" || die "cannot download $base/SHA256SUMS"

    prefix=agent-bus
    [ "$edition" = client ] && prefix=agent-bus-client
    # Only lines of the exact form "<64 hex>  <prefix>-<version>-linux-<arch>.tar.gz";
    # the checksum selects exactly that version and platform.
    line=$(grep -E "^[0-9a-f]{64}  $prefix-[0-9]+\.[0-9]+\.[0-9]+-$os-$arch\.tar\.gz\$" "$work/SHA256SUMS" || true)
    [ -n "$line" ] && [ "$(printf '%s\n' "$line" | wc -l)" -eq 1 ] || die "the checksum list names no single $prefix archive for $os-$arch"
    want=${line%% *}
    archive=${line##* }
    name=${archive%.tar.gz}
    release=${name#"$prefix"-}; release=${release%-"$os"-"$arch"}
    [ -z "$version" ] || [ "$release" = "$version" ] || die "the checksum list is for $release, not $version"

    # An older release served as the latest is a downgrade nobody asked for.
    installed=""
    if [ "$edition" = client ]; then
        installed=$(basename "$(readlink "$croot/current" 2>/dev/null || true)")
    else
        current=$(readlink /usr/local/lib/agent-bus/current 2>/dev/null || true)
        [ -z "$current" ] || installed=$(cat "/usr/local/lib/agent-bus/$current/internal/version/VERSION" 2>/dev/null || true)
    fi
    if [ -n "$installed" ] && [ -z "$version" ] && older "$release" "$installed"; then
        die "the latest release is $release, older than the installed $installed: nothing installed (name a version with --version to go back)"
    fi
    if [ "$edition" = client ] && [ "$installed" = "$release" ]; then
        say "client edition $release is already current in $croot"
        return
    fi

    fetch "$base/$archive" "$work/$archive" || die "cannot download $archive"
    got=$(sha256 "$work/$archive" | cut -d' ' -f1)
    [ "$got" = "$want" ] || die "$archive does not match its SHA256SUMS checksum: nothing installed"

    if [ "$edition" = full ]; then
        upgrade=""
        [ -z "$installed" ] || upgrade=--upgrade
        if [ "$(id -u)" = 0 ]; then
            sh -c "$ROOT_INSTALL" sh "$work/$archive" "$want" "$name" $upgrade "$@"
        else
            command -v sudo >/dev/null 2>&1 || die "the full node needs root; run as root or install sudo, or use --client"
            say "the full node needs root: verifying again and running agent-bus-setup with sudo"
            sudo sh -c "$ROOT_INSTALL" sh "$work/$archive" "$want" "$name" $upgrade "$@"
        fi
        return
    fi

    mkdir "$work/x"
    tar -xzf "$work/$archive" -C "$work/x" --no-same-owner
    [ "$(ls -A "$work/x")" = "$name" ] || die "$archive does not hold exactly $name"
    (cd "$work/x/$name" && sha256_ok MANIFEST.sha256) || die "$archive does not match its own manifest"
    # Every command client_switch links must be in the release and its manifest, as setup requires of the full node.
    for p in $client_files; do
        grep -qxE "[0-9a-f]{64}  $p" "$work/x/$name/MANIFEST.sha256" && [ -f "$work/x/$name/$p" ] && [ -x "$work/x/$name/$p" ] ||
            die "$archive is incomplete: $p is missing: nothing installed"
    done
    client_preflight "$cbin"
    mkdir -p "$croot/releases"
    rm -rf "$croot/releases/$release"
    mv "$work/x/$name" "$croot/releases/$release"
    client_switch "$croot" "$cbin" "$release"
    # Keep the release now current and the one it replaced.
    for old in $(other_releases "$croot" "$release" "${installed:-none}"); do rm -rf "${croot:?}/releases/$old"; done
    say "client edition $release is in $croot; commands are linked into $cbin"
    case :$PATH: in *":$cbin:"*) ;; *) say "add $cbin to PATH" ;; esac
}

main "$@"
