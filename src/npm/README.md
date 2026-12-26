# npm packaging

📌 **TL;DR:** This contributor guide builds npm packages from checked release archives and tests local tarballs. For an installed bus, follow the [installation guide](../../docs/07-setup.md#manual-installation).

The client package contains the CLI, runner, MCP face and launchers. The bus
package adds the daemon, setup and admin, and depends on the client at the exact
same version. The packaging tooling never publishes. Package
names have one default map in `pack.py`, with `NPM_BUS_NAME` and
`NPM_CLIENT_NAME` overrides. Platform package names derive from those names.

Use the ordinary stamped full and client archives from the GitHub build release, downloaded over HTTPS with its `SHA256SUMS`. Verify those checksums and the manifests before wrapping; release signatures and signing keys are not required. The wrapping command is:

```sh
src/npm-pack.sh FULL.tar.gz CLIENT.tar.gz SHA256SUMS OUTPUT
```

The builder checks the archive hashes and each archive's manifest, and records
the `SHA256SUMS` hash in every npm package. It emits a client platform package,
a bus platform package, and two thin command packages. Both thin packages pin
their platform dependencies. Linux x64 and arm64 are declared; the release set must include matching platform artifacts for both before publishing the command packages.
macOS npm packaging has the client edition only, for Apple silicon: `pack.py ... --darwin-client agent-bus-client-<version>-darwin-aarch64.tar.gz` (checked against `SHA256SUMS`, the same version and the Linux client's file list, except the db agent's per-platform `psycopg_binary` wheel tree, which the macOS archive must carry in its macOS form) adds the platform package `<client>-darwin-arm64` and lists it in both command packages, so `agent-bus` resolves on a Mac; the daemon commands there refuse with `unsupported platform darwin-arm64`. No Darwin package is declared before its archive is built. Thin packages built from the
same complete `SHA256SUMS` have the same content on either architecture.

The bus platform contains the full release's files absent from the client,
plus its full manifest. The large client binaries are stored only once. Bus
command shims expose the transitive client's commands because npm does not put
transitive dependencies' bins in a global install's bin directory.

Installation trusts npm’s registry integrity. The wrapper builder verifies the release checksums and manifests; there is no release-signing stage. The package names are `ai-agent-bus` / `ai-agent-bus-client`; the command remains `agent-bus`.

## Intel Macs

No package has programs for them. npm installs the command packages and the macOS platform package there all the same, so every command refuses, and names the last npm version for Intel Macs: `lastForIntelMacs` in `launch.cjs`.

- **Why not at the installation:** a package lists `os` and `cpu` separately, so leaving out `x64` would leave out Linux x64 too. An install script is no way either: npm 12 blocks it, and on Linux npm 11 and 12 warn about it each time.
- **Why the macOS platform package allows `x64`:** npm goes by the build of Node.js. An Intel build runs on Apple silicon too, through Rosetta, and can start the programs. `launch.cjs` asks the Mac itself: `sysctl -n hw.optional.arm64`. Linux programs run on their own CPU only, so each Linux package names one.
- **What has to stay on npm:** that last version of both command packages and of `<client>-darwin-x64`. The command in the refusal installs them.

## Explicit setup

No lifecycle hook runs at installation. `agent-bus-setup` requires an explicit
sudo invocation for a real installation from a root-owned global prefix.
The Node executable, package directories, verifier, command shim, release files and every parent
must be root-owned and not group/other-writable; unsafe paths are named in the
refusal. Do not sudo a command from nvm or another user-owned npm prefix: a
replacement verifier could bypass its own checks. The administrator must
install into the trusted prefix before invoking sudo setup.
Only a sole help or version argument is informational; combining it with setup
arguments still requires all installation guards and manifest staging.
It checks client/bus package and
platform versions, creates a root-owned 0700 temporary directory under `/run`
outside the npm prefix, and copies the split files according to the full
manifest. Every copied byte is checked before the packaged setup program runs.
The unchanged installer then installs into the ordinary releases/current tree.
The staging directory is removed on success, failure and handled termination.

## Local checks

`src/npm-pack.test.sh` builds archives and tests installing **only the bus**
from a private loopback fixture registry. `NPM_DIST` reuses an existing directory
of archives. Test reports cover the exact pins, installed commands, build
stamps, license/provenance, request/reply, MCP and clear missing-platform
refusal. All prefixes and registry state are temporary; nothing is published.
`src/npm/container-check.sh <tarball-directory>` exercises explicit setup on a clean systemd host with npm but without Go or bun, using only local `npm pack` tarballs. The fixtures do not require npm publication or login.

## Clean-install acceptance

`src/acceptance/npm-clean-install.sh` runs clean-install checks on local tarballs only. `src/npm/acceptance.py` runs on the host: an unchanged release passes the binary and MCP-tool-call assertions and installs exactly the bytes its manifest lists; a release without an executable, or without the compiled MCP face, still wraps and installs and fails its own runtime assertion; a corrupt archive, an altered file and a file the manifest does not check are each refused before any package is built. The container half (`container-check.sh`) adds an installed agent that answers a call and the client package alone installed by a second account, which has no daemon or setup command, starts no daemon, writes only under its prefix and npm cache, and calls the installed agent over the running bus. Before running the container half, take the `slow` lock on the `smoke-gate` resource and release it afterwards ([gate lock](../../.claude/docs/testing.md#the-gate-lock)).

`src/npm/darwin_check.py` is the macOS build check: `os` and `cpu` of every package, the files of the macOS one and its pin in both command packages, `agent-bus` from an `--os=darwin` install with both builds of Node.js, the refusal of every command on an Intel Mac, and the refusal of a mismatched archive. `src/npm-pack.test.sh` runs it after `check.py`, using stand-in archives. Native Mac checks are needed to exercise the actual binaries.
