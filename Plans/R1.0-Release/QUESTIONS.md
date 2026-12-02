# R1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices live here. Accepted answers and their threads are in
[resolved questions](resolved.md#resolved-questions) and
[decisions](DECISIONS.md#recorded-decisions). Pick an option, or answer the
suggestion with `✅ 💡` or `🚫 💡`.

## Federation

Owner proposal, 2026-11-12: [upstream mount](federation.md#upstream-mount), undecided.

- ❓ Q407 Is the two-way proxy part of the mount's first form
  - Context: [two-way proxy](federation.md#two-way-proxy): a local agent opts in, and the proxy user registers a 1-to-1 stand-in for it on the remote
  - Context: alternative, the mirrored mount: the remote owner gives the mount's user a prefix there (`parf-home:`), and offered local agents appear as `#parf-home:worker@parf.us` over the same outbound connection; one mechanism both ways, no remote name collisions, each local caller a distinct remote identity
  - Owner, 2026-11-12: "i'll decide"
  - ( ) One-way first; two-way as a later step
  - ( ) Both in the first form
  - ( ) Two-way by stand-ins the proxy user registers
  - ( ) Two-way by the mirrored mount
- ❓ Q408 When does a mounted name's local record appear and go
  - Context: each mounted name is a local record with its own ACL ([RD182](DECISIONS.md#recorded-decisions))
  - ( ) Created when the remote listing first shows it, owned by the mount's Owner; kept and shown offline when it leaves, until its Owner removes it
  - ( ) Created only when the mount's Owner adds the name; removed with it

## Runner

<a id="Q423"></a>

- ❓ Q423 Should the user runner deploy shared-project agents from installed packages
  - [J143](runner.md#j143-package-digests-and-user-runner-deploys) found that one unrelated runner control moved two existing FileScan instances onto newly landed checkout code. FileScan's package is shared by `wiki`, `mdhouse` and `memex`.
  - With the checkout path, any edit under src/agents/shared (or the clients) restarts every checkout agent on the next reload.
  - ( ) Install reviewed packages on this node's user runner, starting with FileScan. An explicit deploy updates all instances of that package. A checkout landing can wait for a deploy. 🌟
  - ( ) Keep running these instances from the checkout. Treat each reload or rereading control after a package or shared-code change as a deploy and warn the instance owners first. ⭐
  > 💡👾 Install reviewed packages. This gives mdhouse and memex a deploy hold and uses the same package replacement as the system runner. Coordinate the first FileScan cutover with the three instance owners.

## Upgrading pre-1.0 data

- ✅ 🔴 Q338 How does a pre-1.0 store reach 1.0.x
  - Context: on 2026-11-05 the 1.0.9 daemon refused to start on this node's store (`record #ab-ceo: unsupported field "personal"`); the node runs 0.9.303 again until this is settled. 1.0 dropped every pre-1.0 form (CLAUDE.md "one canonical interface"), and 0.9.303 wrote some of them: `personal` and `reading` members, maintainers as a string, non-canonical tags, credentials bound lazily, and old runner inventory members
  - Context: the `docker.io/parf/agent-bus` images were pushed with 0.9.x tags since 10-30, so other people may hold 0.9 stores that 1.0.x refuses
  - ( ) A one-time offline conversion: run with the daemon stopped, after a backup; for this node now, and shipped as a documented `agent-bus-admin` upgrade step for 0.9 users 🌟
  - ( ) A one-time conversion for this node only; 0.9 container users start fresh ⭐
  - ( ) A loader that accepts the old forms again and reports them: a permanent exception to "one canonical interface"
  > 💡👾 The upgrade step: it keeps one canonical interface, costs about 30 minutes to build and 10 to run here, and helps anyone on a 0.9 image.
  > 
  > 💬👾 First step either way: a names-only check of a copy of this node's store, to see every refused form. The script is ready (`tmp/scripts/j98-store-check.sh`, read by me), but this session is not allowed to run it as root because it copies the credential store; run it yourself: `! sudo bash /usr/local/src/ai-agent-bus/tmp/scripts/j98-store-check.sh`
  >
  > 💬 👤parf (in chat) we do not care about pre 1.0 at all
  >
  > 💬👾 Understood: no upgrade step for 0.9 users and no compatible loader. Your check of this node found one form only, the retired `personal` member on ~120 records, plus 3 records with no owner (`agent-bus-runner`, `newcomer@h`, `rtest`). One choice left for this node:
  - ( ) Convert this node once, offline after a backup: drop `personal`, delete the 3 ownerless test leftovers; every record, token, KV value and queue is kept 🌟
  - ( ) Start this node on an empty 1.0 store: every agent, user, token and stored value is lost and set up again ⭐

- ✅ Q340 Which legacy records to delete in the same offline pass as №Q338
  - Context: owner, 2026-11-05: "clean up all legacy records if we have some". These have no reader now. Deleting is done in the offline conversion, after the backup; this session may not unregister records itself. AI-session names come back by themselves the next time that session starts
  - [x] The old AB team (13): `#claude/ab-dvp-b`, `#claude/ab-dvp`, `#claude/ab`, `#claude/ab2`, `#claude/ab2-review`, `#codex/xab`, `#codex/xab2`, `#codex/ab-dvp`, `#codex/ab-dvp-3`, `#opencode/oab`, `#opencode/oc-ab`, `#opencode/oc-ab2`, and W1A's stale forks `#ab-w1a.job`, `#ab-w1a.job.2` 🌟
  - [x] Idle AI sessions of other projects, unused for 7 days or more (about 30: the `hbfr-*`, `rd*`, `home-parf-*`, `radaris`, `realmomove`, `spartan-test`, `cod-misc`, `run-dnf-update`, `j60-live`, `random`, `oc-main` names) 🌟
  - [x] Demo and example agents from September and October: `#demo@localhost`, `#stats-go`, `-java`, `-php`, `-python`, `-rust`, `-ts@localhost`, `#kv-example`, `#agent1@parf-dvp.difive.com`, `#dev-runner@rdvp` 🌟
  - [x] Test users and fixtures: `alice@`, `bob@`, `carol@`, `dave@`, `eve@fresh`, `newcomer@h`, `rtest`, the Star Wars and Spaceballs fixture records (`luke@tatooine`, `leia@alderaan`, `han@corellia`, `vader@empire`, `yoda@dagobah`, `dark-helmet@spaceball`, `lone-starr@druidia`, `vespa@druidia`, `yogurt@vega`), and the ownerless `agent-bus-runner` 🌟
  - [ ] Unclear, keep unless you say: the user `maxavg`, the service `hdb3`, the group `@ops`
  > ✅ 💡👾 The first four groups; the fifth only if you know they are unused. Recent sessions (used in the last week) and `#db`, `#discord` (disabled, configured) stay.
  >
  > 💬 👤parf agree
  >
  > 💬👾 → №Q338: convert this node once, offline after a backup (implied by the cleanup); no legacy support for anyone else. №Q340: groups 1–4 are deleted in the same pass; the list is node-local in `local/ceo/j102-delete.txt` (74 names); `maxavg`, `hdb3` and `@ops` stay.

