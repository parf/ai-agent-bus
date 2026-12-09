# R1.1 future

📌 **TL;DR:** Follow-up not part of R1.1. The runner-backup entries name the decision that deferred them and what would start them.

- Optional configured list of extra denied names and IP addresses for [Ask AI egress](ai-setup.md#network-egress).
- Consider an explicit setup action to merge the Ask AI channel grant into Claude's managed policy while preserving its other entries.
- Have setup check the Web Face TLS rule for remote Ask AI access and Claude's full effective channel policy, including managed-settings drop-ins and overrides.
- Extend the development Ask AI launcher's trust check to local TypeScript imports. The current check covers the launcher entry point.
- Investigate a first-use Claude sign-in flow under the installing person's account, with their approval.

## Configuration at service registration

- Let the Web Face's **Register service** form accept Configuration using the same JSON validation and permissions as **Edit settings**. See [Services](TODO.md#services-secrets-and-configs).

## Linux Bun installation

- Pin the Bun used by `src/build.sh` to the same version and SHA-256 as setup.
- Verify the pinned hashes against Bun's signed `SHASUMS256.txt.asc`.

## SSH onboarding acceptance image

- Give the standalone `src/acceptance/ssh-onboarding.sh` fixture an image with the system tmux and Bun that its offline `--exec` setup needs. The bare Arch image lacks those tools, and the gate does not call this harness.

## Where each package came from

- **What:** an origin record per `agent.d` package (a git URL and commit, written at install), so a [runner restore](../../docs/runner/operations.md#restoring-a-backup) could fetch each package again instead of naming it to reinstall.
- **Deferred:** RBK1 (lead1, 2026-12-02): no origin record. Nothing records an origin today: a git install strips `.git`, and a linked or hand-copied package has none.
- **To start it:** the owner asks for restores that reinstall by themselves.

## Runner backups on macOS need age

- **What:** a runner [backup](../../docs/runner/operations.md#backing-up-the-runner) on macOS, where `age` is not part of the system.
- **Deferred:** RBK1 (lead1, 2026-12-02): no new dependency. Without `age` the backup is refused by name, never written unencrypted ([macOS](macos.md#runner-backups-on-macos)).
- **To start it:** the owner chooses how a Mac gets `age`.

## Mac upgrade recovery at boot

- Check the upgrade journal at boot and automatically complete or recover an interrupted upgrade. See the [current swap limit](macos.md#the-current-swap) and the [native upgrade results](DONE.md#mac-setup-upgrade).

## Mac native acceptance gaps

Left from T-110 (2026-12-07). See the [UI.6 and MACP1 results](TODO.md#r11-release-step).

- UI.6's kitty-absent path: run the user install and its kitty step on a Mac without `/Applications/kitty.app`. The owner's Mac has kitty installed system-wide.
- The MACP1 runtime matrix, run natively with Codex and OpenCode installed: start each from the chooser, get one complete answer, reopen, **Start again** and sign out. T-110 ran it with Claude only.

## Post-1.1

Release and test follow-ups from the 1.1.2 publication, for the [post-1.1](README.md#post-11) scope ([RD243](DECISIONS.md#recorded-decisions)).

- Smoke's port span is full: 66 port-using shards × 15 = 990 of the 1000-port block (`src/smoke-port.sh`). The next shard that needs fixed ports must widen the block or exempt itself in `smoke_shard_uses_ports`.
- `ab-agy` follow-ups from T-114 ([first-turn limit](ab-agy.md#architecture)):
  - `ab_reply` for launcher-pushed messages: share the reply context from the launcher with the face, so a pushed message can be answered with `ab_reply`, not only `ab_send` on its route (CEO: FUTURE). Proposal: the launcher writes each pushed envelope's route (id → from, topic, tag; the last 200, mode 0600) to a file in its private run dir and passes the path to the face in a new environment variable. On a miss in its own map, `ab_reply` and `ab_receipt` look it up there. This is a new launcher↔face contract, the face trusting a file for addressing, so it needs its own design and two readers. For `agy`, check that the variable reaches the plugin's MCP subprocess, or pass it in the one-launch `--settings`.
  - Persist a held or kept message, so one consumed but undelivered when the session quits (the bootstrap hold included) is delivered at the next start, rather than only named on exit. Codex, OpenCode and `agy` share the in-memory keep. Size L.
- A Codex resume, and its newest-turn page, still arrive as one WebSocket message, which Bun drops over about 128 MB: page turn items, or bound a single turn, if one turn or thread preview ever grows that large ([J225](../issues/2026-12/2026-12-08.md#codex-launcher)).

## Batch cancel

- **What:** a `batch-cancel` method in `#ai`.
- **Deferred:** BAT1 (#ab-dir, 2026-12-09): OpenRouter's `POST /api/v1/batches/{id}/cancel` stops only OpenAI and Google Vertex batches, and only where the organization has it enabled; elsewhere a cancel would keep billing and mislead.
- **To start it:** the owner asks for cancel on the providers that support it, or OpenRouter extends it to every provider.

## Per-owner batch results

- **What:** per-owner batch results: serve them through `batch-get` only, with no bigfile every allowed caller can read.
- **Deferred:** BAT1 (#ab-dir, 2026-12-09): the result bigfile is readable within `#ai`'s allowed list, as pictures are ([RD249](DECISIONS.md#recorded-decisions): ACL plus caps).
- **To start it:** the owner asks for batch results private to their caller.

## Pruning finished batch jobs

- **What:** delete a finished batch job from `#ai`'s KV once the provider's 30-day retention has passed; today each final job stays, and every poll lists it.

## Bedrock cost and more

- **What:** `#bedrock` cost reporting: prices per model in Configuration, or from the AWS Price List API; `#ai`'s `model <id>` lookup; an opt-in live test.
- **Deferred:** T-116 (owner via #ab-dir, 2026-12-09): v1 is a minimal proxy, `ask` and `models` only.
- **To start it:** the owner asks for cost on Bedrock calls.
