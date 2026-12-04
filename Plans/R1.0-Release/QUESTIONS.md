# R1 questions

<!-- AB: #ab-ceo -->

## Open questions

Only unresolved choices live here. Accepted answers and their threads are in
[resolved questions](resolved.md#resolved-questions) and
[decisions](DECISIONS.md#recorded-decisions). Pick an option, or answer the
suggestion with `✅ 💡` or `🚫 💡`.

## T-76 server install

The fixed-release install on the `agent-bus` server (AlmaLinux 10.3), with the web face and mdhouse `2.3.4`.

- ❓ Q444 What realm should the new node use?
  - ( ) Use `agent-bus`, the server's hostname. Keep `parf` as the local Owner. 🌟
  - ( ) Use a DNS-qualified realm. Supply its exact name before setup. ⭐
  > 💡👾 Use `agent-bus` for this fresh, local node. The realm can name the bus while SSH provides access.

- ❓ Q445 How should people reach the Web Face?
  - ( ) Bind to `127.0.0.1:6780` and use SSH local forwarding. Keep public DNS and TLS changes for a later decision. 🌟
  - ( ) Publish it over HTTPS. Supply the DNS name, certificate or TLS-termination plan, and allowed client networks before setup. ⭐
  > 💡👾 Use the authenticated SSH connection for now. The host already listens on TCP 80, and this choice requires no changes to that listener.

- ❓ Q446 Which new ports may this install expose?
  - ( ) Keep daemon TCP `6767` and web TCP `6780` on IPv4 loopback. Add no inbound firewall openings. Bind mdhouse to `127.0.0.1:7777`. 🌟
  - ( ) Open a specific service to a specific network. Name the service, allowed source range and port before any listener or firewall change. ⭐
  > 💡👾 Open no new inbound ports. TCP 22 and 80 are already listening. The probe found no listeners on 6767, 6780 or 7777.

- ❓ Q447 Which directory should mdhouse serve?
  - ( ) Create `$HOME/notes` as parf for this install. 🌟
  - ( ) Serve an existing directory. Supply its exact path and confirm that parf should be able to edit it. ⭐
  > 💡👾 Start with `$HOME/notes`, a dedicated directory with permissions limited to parf.

- ❓ Q448 Who may use mdhouse on this multi-account host?
  - ( ) Keep Personal mode with no mdhouse logins only if parf is the sole interactive account. Recheck before starting the service and stop if that condition is false.
  - ( ) Configure mdhouse logins before starting its listener or service, following mdhouse's access guide. 🌟
  > 💡👾 Configure logins first. The probe found root, hb, dev, parf and gitapi with interactive shells. wheel contains parf and dev. The sudoers.d directory was inaccessible to the login, so the probe cannot enumerate its grants.

## Agent ownership transfers

<a id="Q465"></a>

- ❓ Q465 What happens to an Agent's credentials when its Owner changes?
  - Context: Q129 kept the Agent online by retaining its tokens. A former Owner who has a live token can still act as the transferred Agent under the new Owner's ACLs. [J192 design note](../issues/2026-12/2026-12-04.md#j192) · [Q129 decision archive](../done/decisions-register-before-doc-cleanup.md#access-and-credentials)
  - ( ) Revoke the Agent's tokens and sessions when the transfer commits. The new Owner issues a replacement and provisions their runner. If the record is the runner itself, its bus control and inbox go offline until a correctly owned runner starts with a new token. 🌟
  - ( ) Hard-rotate at transfer. Invalidate the old tokens and sessions and create a replacement immediately, available only through the normal credential authority after transfer. The running process still needs re-provisioning, so service pauses until it picks up the replacement. ⭐
  - ( ) Require the recipient's consent and keep the tokens. No credential needs to be re-provisioned and authentication continues. Runner ownership checks can still stop service on restart or reload. After consent, existing holders can still act as the transferred Agent.
  > 💡👾 Revoke on transfer and plan a short service interruption. The recipient can issue when ready, and the handoff has a clear point after which old credentials stop working.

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

