# Distribution

📌 **TL;DR:** Install with `npm install -g ai-agent-bus`, or `npm install -g ai-agent-bus-client` to join an existing bus. Both wrap the release binaries; no checkout or local Go build. The owner chose npm, without release signing, on 2026-10-30 ([RD178](DECISIONS.md#recorded-decisions)). [Publication evidence](done/release-1.0-publication.md#published-release) records the tagged archives and clean-container checks.

## Why

- One install command for a laptop, a server or a team’s nodes.
- The installed package carries the programs and MCP assets it needs.

## Release artifacts

| Artifact | Contract |
|---|---|
| Installable npm packages | The full bus or client-only edition, with executable and MCP runtime assets; explicit runtime prerequisites and startup instructions |
| Ready-to-use Docker image | Pull and start without building locally; include a working message-delivery example |

### Two editions

| Edition | Contains | Install |
|---|---|---|
| Full | daemon, setup and admin tools, web face, runner, CLI, token helper, MCP face, launchers and bundled agents | `npm install -g ai-agent-bus` |
| Client-only | CLI, token helper, runner and shared starter, MCP face and launchers; no daemon or web face | `npm install -g ai-agent-bus-client` |

The client joins an existing bus with `AGENT_BUS_ADDR`, a token and, for a self-signed node, `AGENT_BUS_TLS_FINGERPRINT`. The full package depends on the client at exactly its own version; ship both together ([RD167](DECISIONS.md#recorded-decisions)).

## Simple install

Install the selected npm package, then use its commands. Installing the full package creates no service or account: explicitly run its setup from a root-owned Node executable and global prefix, as the [setup guide](../../docs/07-setup.md#manual-installation) describes. A user-owned prefix is suitable for the client, never for sudo setup.

| Need | Contract |
|---|---|
| Runtime | Node 18 or later for the npm command shims; release binaries contain the TypeScript runtime, so no separate bun or Go; Python for Python agents; Linux sandbox prerequisites remain in the [runner guide](../../docs/runner/security.md#isolation-today) |
| Update | Install the selected package at the new shared version, then explicitly upgrade the node; preserve configuration, credentials and data |
| Platforms | Linux x64 and arm64 packages exist in the builder; the macOS client platform package is built from the Apple silicon client archive ([which Macs](../../docs/platforms/macos.md#which-macs); [MAC.1](macos.md#mac1-client-and-runner-on-macos)); the Mac run proves them. Windows is [R1.1](../R1.2/windows-cli.md#windows-cli-client) |
| Other installers | `curl … \| sh` and the `install.sh` path are [deferred](FUTURE.md#shell-installer), not an R1 publication prerequisite |

## npm

Owner, 2026-10-30, superseding the earlier installer and signing choices ([RD178](DECISIONS.md#recorded-decisions)):

| Choice | Decision |
|---|---|
| Names | Unscoped `ai-agent-bus` for the bus and `ai-agent-bus-client` for the client; platform packages derive those stems, such as `ai-agent-bus-linux-x64` and `ai-agent-bus-client-linux-x64` |
| Account | The owner’s only npm account, `parf73`; no npm organisation and no `@agent-bus/` scope for published packages |
| Publication | Only after the owner gives the go. Workers do not run npm publish or npm login; acceptance uses local tarballs |
| Trust | npm’s registry integrity; the wrapper builder also checks release archive checksums and each archive’s manifest |
| Signature, key and spare key | None: no release signature, owner-held release key or attestation |
| Build source | Actions builds stamped full/client archives on a version tag and publishes the GitHub release with `SHA256SUMS`; npm wrapping uses those artifacts, not a separate source build |
| Release path | Verify each HTTPS-downloaded archive against that release’s `SHA256SUMS`, then its `MANIFEST.sha256`; produce the platform and command packages with `npm pack`. No draft waiting for a signature |
| Layout | npm owns its package files and command shims; explicit full-node setup stages a checked release and uses the existing releases/current layout and rollback |

The installed command stays `agent-bus`. `src/npm/pack.py` emits the split platform and command manifests under the approved names. The TypeScript client library is the exception, published ahead of the release as unscoped `ai-agent-bus-sdk` at the bus's shared version, built by `src/clients/typescript/build.mjs` and published by the owner ([RD190](DECISIONS.md#recorded-decisions)). The other tracked `@agent-bus/` manifests are private development projects and stay unpublished. The [publication record](done/release-1.0-publication.md#registry-publication) owns the live registry result.

### Install acceptance

Use local `npm pack` tarballs on a clean supported host in a disposable container with npm, without the checkout, Go or bun. A private loopback registry may serve the tarballs for exact dependency resolution; no public registry write or login.

| Exercise | Must |
|---|---|
| Install only the full command package | Resolve its exact-version client and platform dependencies from the local tarballs; all installed commands and licenses are present |
| Explicit setup and start | Start the installed daemon and an installed agent, complete a request/reply, then call an MCP tool through the installed face |
| Client-only package, another account | Join the fixture node without installing a daemon or writing outside its prefix; complete a request/reply |
| Omit an executable or MCP runtime asset, repack | The corresponding installed-program or MCP assertion fails; a build error is not the mutant proof |
| Wrong archive checksum or incomplete manifest | Package assembly or setup refuses before installing unchecked files |
| Update | Keep configuration, data and credentials; preserve the setup rollback behavior |

Existing local checks are in [npm packaging](../../src/npm/README.md#local-checks). P.1 must record the clean-container result and the named assertion-red omitted-asset mutant. [Earlier curl-installer evidence](done/installer-acceptance.md#checks) is historical, not proof of this npm acceptance.

Artifacts follow the shared [versioning and build evidence](../../.claude/docs/versioning.md#versioning-detail) and [licensing](../../CLAUDE.md#licensing) rules. Native Linux aarch64 build evidence is [recorded](done/p3-aarch64-mac-run.md#steps); remaining native install work is in the [Mac run list](mac-run-list.md#a-linux-aarch64).

## Publishing a version tag

The release operator cuts the version tag on the checked release commit of
main, with `VERSION` already set for that release. Create and push the tag
through Git, not the GitHub Releases page:

```sh
version=$(tr -d '[:space:]' < src/internal/version/VERSION)
git tag "v$version"
git push origin "v$version"
```

The [release workflow](../../.github/workflows/release.yml) is triggered by that
tag push. It checks tag/version agreement and main ancestry, builds and verifies
the archives, and prepares the same checked assets for either publication path:

- No release for the tag: `gh release create` creates it with the workflow's title and notes.
- Release already exists (including a re-run): `gh release upload --clobber` replaces matching assets while preserving the existing release title and notes.

The [local publication check](../../src/release-publish.test.py) executes the
workflow step with a `gh` shim and asserts both paths' arguments. It contacts no
GitHub service; the [1.0.0 hosted run](done/release-1.0-publication.md#published-release) proves runner wiring, permissions and actual upload.

## macOS

The owner’s Mac is the test host ([RD164](DECISIONS.md#recorded-decisions)); Apple code signing and notarization are not required ([RD165](DECISIONS.md#recorded-decisions)). The [macOS plan](macos.md#order) owns the supported parts. The macOS npm package follows [which Macs](../../docs/platforms/macos.md#which-macs); local-tarball installation and a bus call passed on arm64 ([P.1c evidence](done/p1c-macos-npm.md#native-acceptance)). Registry publication is recorded [separately](done/release-1.0-publication.md#registry-publication).

### Prepared tagged release path

The release builds the full and client archives for Apple silicon only; the macOS npm package follows [which Macs](../../docs/platforms/macos.md#which-macs).

#### History: two CPUs, to 2026-12-26

The owner settled [Q313](DECISIONS.md#recorded-decisions): macOS ships in 1.0.0 (`be60a2eb`). The workflow landed at `c6b8f8ec` (0.9.288); the first real tag run remained the proof of its hosted release path.
Its proof is local execution of the stamped `src/package.sh`, `src/release-verify.sh`
and `src/npm-pack.sh` commands: full and client archives for both Darwin CPUs,
with the two client-only macOS npm packages. The Ubuntu Go/Bun cross-build job
and release-job npm packing have not run on GitHub. Foreign verification reads
Mach-O headers, versions, build stamps and manifests; it executes no macOS binary.

The directory verifier deliberately accepts a client-only Darwin set when both
full archives are absent. The workflow's full-archive guarantee comes from each
build's explicit expected-filename checks plus its `dist/*.tar.gz` upload.
Only a real tag run proves `GITHUB_REF_NAME` against `VERSION`, main ancestry,
hosted runner setup, artifact upload/download/merge, token permissions and
`gh release` asset creation. One pack invocation wraps both Darwin clients;
only their two npm tarballs are attached, alongside all Linux and Darwin archives.
The incidental Linux platform and command tarballs are not a complete Linux npm
set and are not attached by this workflow.

## Container runtime


Target runtimes: Docker and Podman.

One image supports separate daemon and runner roles in separate containers,
preserving their [secret domains](../../docs/administration.md#the-two-accounts).

| Concern | Contract |
|---|---|
| Persistence | Mount the daemon's [storage](../../docs/administration.md#storage) on a persistent volume so replacing a container preserves registry and credentials |
| Access | People authenticate over the port with tokens; the local socket serves the container's own processes ([access](../../docs/02-access.md#what-a-call-carries)) |
| Registry | `docker.io/parf/agent-bus`, tagged with the release's VERSION and `latest` |
| Sandboxing | The container is the boundary; document that script sandboxing is off. Explicitly requesting unavailable sandboxing must fail under the existing [sandbox contract](../../docs/06-dedicated-runner.md#sandboxing) |

The later [catalogue image](../R1.2/image.md#the-image) extends this distribution.

## Final release gate

For this release, the owner delegated the prepared daemon/Go-CLI cutover to W1C
and accepted the independent Codex fix reviews plus the full slow run in place
of the unavailable CEO/Fable delta pass. The reviews remain labelled Codex; this
is a one-release substitution. [№Q329 and №Q330](DECISIONS.md#recorded-decisions)
retain the exact approval, evidence and scope.

Local STABLE preparation is authorized for review. Existing MCP/pusher sessions
are outside the binary cutover; pushing, tagging and publication are separate
steps and are not authorized by these two decisions.
