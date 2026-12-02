# Agent inbox access

📌 **TL;DR:** A caller currently admitted to send to an Agent can also
take messages from its inbox. Reserve Agent consumes for the Agent, its
Owner and its Maintainers. The runner already reads as the Agent it serves.
The live registry shows possible readers, while the daemon cannot identify
which principal consumed from a named inbox.

## Current rule

`ConsumeAddressed` resolves the selected live record by exact name, then
calls the general `may` check. `may` admits record authority and matches
`Allow` by actor, group, runtime term or wildcard. The actor part of a
role-bearing entry has the same effect as a plain entry. The same check
covers immediate dequeues, waiting readers and filtered reads, including
asks-only, shared readers and `original_to`. A filter selects messages in
the chosen inbox. [Consume check](../../src/internal/core/bus.go#L1986)
· [ACL matcher](../../src/internal/core/acl.go#L19)
· [Actor terms](../../src/internal/protocol/roles.go#L92)

| Other callers of `may` | What they authorize |
|---|---|
| [`acl.go:61`](../../src/internal/core/acl.go#L61) | Agent-to-User delivery checks whether the recipient User may reach the sending Agent |
| [`bus.go:1309`](../../src/internal/core/bus.go#L1309) | Destination admission for Send and MaySend, including admission checked on behalf of a principal |
| [`manage.go:251`](../../src/internal/core/manage.go#L251), [`bus.go:1240`](../../src/internal/core/bus.go#L1240) | Discovery of live and inactive records |
| [`manage.go:524`](../../src/internal/core/manage.go#L524) | Reading group membership |
| [`bus.go:1879`](../../src/internal/core/bus.go#L1879) | Visibility on the PubSub unsubscribe path |
| [`big.go:65`](../../src/internal/core/big.go#L65) | Reading a record's bigfiles. RAG uses this access for FileScan content |

- **Daemon Owner and Administrators.** Neither office directly grants
  consume. The same record authority or matching `Allow` is required today.
  The daemon Owner can manage other records and obtain an Agent token
  separately. A read with that token acts as the Agent. Membership in
  `@administrators` by itself gives neither the read nor the token.
  [Record authority](../../src/internal/core/manage.go#L143)
  · [Management override](../../src/internal/core/manage.go#L244)
  · [Administrator check](../../src/internal/core/users.go#L131)
  · [Token authority](../../src/internal/core/users.go#L85)
- **Name and Owner.** `#agent@node` and `#template/instance@node` each use
  their own registered record's Owner and Maintainers. The template prefix
  and realm confer no inbox authority. `@owner` in `Allow` reaches both
  the User Owner and that User's directly owned Agents. In Maintainers,
  it still gives that cohort record authority under the proposal.
  [Exact lookup](../../src/internal/core/status.go#L38)
  · [Ownership at registration](../../src/internal/core/bus.go#L625)
  · [Runtime terms](../../src/internal/core/manage.go#L147)
  · [Agent names](../../docs/03-records-agent.md#agent-templates)
- **Peek and receipts.** There is no AgentBus inbox-body peek. Registry and
  web cards show counters and reader hosts. HTTP explicitly rejects
  `HEAD /consume`. Reading an ack, done or answer follows the same consume
  path as any other envelope. Sending a receipt or reply follows the send
  path using routing retained by the client or supplied by a push adapter.
  [HEAD guard](../../src/internal/api/server.go#L311)
  · [List fields](../../src/internal/core/bus.go#L1160)
  · [CLI receipt](../../src/cmd/agent-bus/main.go#L518)
  · [MCP receipt](../../src/mcp/server.ts#L539)
  · [Receipt delivery](../../docs/04-messaging.md#receipts)
- **Reserved inbox.** `#bus` only consumes internally as `#bus`. The core
  refuses other callers before the generic `Allow` check, including the
  daemon Owner.
  [Internal consumer](../../src/internal/api/daemon_agent.go#L34)
  · [Reserved-name guard](../../src/internal/core/bus.go#L1991)

## Consume entry points

`GET /consume` is the only network read route. HTTP authenticates a token or
the mapped local socket principal. An eligible Agent token on the Owner's
local socket selects the Agent principal. The handler defaults to the
authenticated name and passes caller and inbox separately to
`ConsumeAddressed`. In-process `ConsumeAs` calls the same method.
`Consume` supplies the same name for both arguments. The only production
in-process reader is the reserved `#bus` loop above.
[HTTP auth](../../src/internal/api/server.go#L414)
· [Local sockets](../../src/internal/api/server.go#L449)
· [HTTP consume](../../src/internal/api/server.go#L992)
· [In-process wrappers](../../src/internal/core/bus.go#L1975)

| Entry | Source | Consumes as → inbox | Impact and fix |
|---|---|---|---|
| CLI `consume` | [`main.go:672`](../../src/cmd/agent-bus/main.go#L672), [`run.go:453`](../../src/cmd/agent-bus/run.go#L453) | CLI credential → own by default or explicit `--inbox`, including follow | An Allow-only Agent read would fail. Use that Agent's credential for a worker. An independent third-party reader needs an explicit grant if one is approved |
| CLI `call` and `run` | [`call.go:67`](../../src/cmd/agent-bus/call.go#L67), [`run.go:127`](../../src/cmd/agent-bus/run.go#L127) | Calling credential → own reply inbox. Launched Agent token → launched Agent inbox | No change |
| MCP `ab_consume`, `ab_call`, push | [`server.ts:471`](../../src/mcp/server.ts#L471), [`server.ts:481`](../../src/mcp/server.ts#L481), [`bus.ts:249`](../../src/mcp/bus.ts#L249), [`push.ts:128`](../../src/mcp/push.ts#L128) | MCP session credential → own or explicit inbox for `ab_consume`. Calls and push read that session's inbox | An Allow-only explicit Agent read would fail. Run as the Agent to serve it. Independent third-party readers need a grant |
| Web face | [`ctx.ts:108`](../../src/web/ctx.ts#L108), [`ctx.ts:159`](../../src/web/ctx.ts#L159) | Signed-in visitor → visitor's own reply inbox, including runner calls | No change. Record pages read registry metadata |
| Python | [`client.py:259`](../../src/clients/python/agent_bus/client.py#L259), [`client.py:282`](../../src/clients/python/agent_bus/client.py#L282), [`client.py:525`](../../src/clients/python/agent_bus/client.py#L525) | Client credential → own, explicit consume/serve inbox, or call's configured reply inbox | Only an Allow-only Agent selection would fail. Workers can consume as the served Agent. Callers can use their own inbox or an admitted Queue for replies |
| TypeScript | [`bus.ts:121`](../../src/clients/typescript/src/bus.ts#L121), [`bus.ts:129`](../../src/clients/typescript/src/bus.ts#L129), [`bus.ts:257`](../../src/clients/typescript/src/bus.ts#L257) | Client credential → own, explicit consume/serve inbox, or call's configured reply inbox | Same as Python |
| Go | [`bus.go:556`](../../src/clients/go/bus.go#L556), [`bus.go:628`](../../src/clients/go/bus.go#L628), [`serve.go:107`](../../src/clients/go/serve.go#L107) | Client credential → own, `WithInbox`, or call's reply route | Same as Python |
| Rust | [`lib.rs:687`](../../src/clients/rust/src/lib.rs#L687), [`lib.rs:798`](../../src/clients/rust/src/lib.rs#L798), [`lib.rs:846`](../../src/clients/rust/src/lib.rs#L846) | Client credential → own, configured consume/serve inbox, or call's reply inbox | Same as Python |
| Java and PHP | [Java `Bus.java:134`](../../src/clients/java/src/main/java/agentbus/Bus.java#L134), [Java `Server.java:107`](../../src/clients/java/src/main/java/agentbus/Server.java#L107), [PHP `Bus.php:141`](../../src/clients/php/src/Bus.php#L141), [PHP `Bus.php:248`](../../src/clients/php/src/Bus.php#L248) | Client credential → own or explicit consume/reply inbox. Serve reads its own | Same effect for explicit consumes and reply inboxes |
| Setup sample cleanup | [`samples.go:423`](../../src/cmd/agent-bus-setup/samples.go#L423) | Sample Agent token → that Agent. Setup credential → explicit Queue | No change |
| Runner's control inbox | [`main.go:237`](../../src/cmd/agent-bus-runner/main.go#L237) | Runner's Agent token → runner inbox | No change |
| Runner-managed one-shot and JSONL work | [`serve.go:311`](../../src/cmd/agent-bus-runner/serve.go#L311), [`serve.go:805`](../../src/cmd/agent-bus-runner/serve.go#L805), [`main.go:885`](../../src/cmd/agent-bus-runner/main.go#L885) | Runner holds the served Agent's token → served Agent's own inbox. `share` only changes whether authorized reads may wait together | No change. All pool members behind the same name use that name's credential |
| Self-serving process and temporary asks reader | [`itself.go:243`](../../src/cmd/agent-bus-runner/itself.go#L243), [`asks_reader.go:65`](../../src/cmd/agent-bus-runner/asks_reader.go#L65), [`main.go:899`](../../src/cmd/agent-bus-runner/main.go#L899) | Process receives the Agent token and name. Runner's temporary asks loop also uses that token and defaults to its inbox | No change. The older forwarding design's `original_to` filter remains in the API. The [runner reads each actual inbox as itself](runner-implementation.md#many-names-into-one-inbox) |

## Fixture impact

| Name | Source | Consumes as → inbox | Breaks? | Fix in the implementation step |
|---|---|---|---|---|
| CLI crash durability | [`smoke.sh:2267`](../../src/smoke.sh#L2267) | `caller@srv1` → `#loose@srv1`, owned by `launcher@srv1`, via wildcard | Yes | Consume as `#loose@srv1` using its fixture token |
| CLI conflicting reader | [`smoke.sh:2277`](../../src/smoke.sh#L2277) | `#asker@srv1` → `#clash@srv1`, owned by `launcher@srv1`, via wildcard | Yes | Hold the read as `#clash@srv1` using its fixture token, so the competing runner still exercises the reader limit |
| MCP explicit read beside push | [`smoke-push.ts:103`](../../src/mcp/smoke-push.ts#L103) | Session `PUSH_NAME` → `#push-shared@srv1`, via Allow | Yes | Use a Queue to preserve the test of an authorized explicit read beside own push. Add a separate denial assertion for an Allow-only Agent selection |
| MCP pull-mode foreign inbox mock | [`face.test.ts:254`](../../src/mcp/face.test.ts#L254) | Session → `#other@test`, using a stub HTTP server | No runtime break. It tests face behavior with an authorized foreign read and has no daemon ACL | Keep the stub, with an explicit record-authority premise if needed |
| Real cross-name reads with explicit record authority | [Core ACL fixture](../../src/internal/core/empty_acl_test.go#L53), [asks-only](../../src/internal/core/asks_only_test.go#L143), [daemon JSON](../../src/internal/api/daemon_agent_json_test.go#L75), [runner host](../../src/cmd/agent-bus-runner/reader_host_test.go#L57), [CLI host](../../src/cmd/agent-bus/consume_host_test.go#L32), [Web counters](../../src/web/test/contract.test.ts#L311), [webhook](../../src/agents/webhook/test_runtime.py#L165), [autopull](../../src/agents/standalone/git/test_autopull_e2e.py#L155) | Agent Owner or assigned Maintainer → Agent inbox | No | No fixture credential change |
| Explicit Queue consumers and reply inboxes | [CLI Queue](../../src/smoke.sh#L1234), [HTTP Queue](../../src/internal/api/inbox_test.go#L55), [client fixture example](../../src/clients/go/daemon_test.go#L206) | Authorized User or Agent → Queue, through authority or Allow | No | Preserve Queue behavior |

The live callers below are an inventory of eligible principals. The three
real fixture reads above are the repository consumers identified as relying
on another Agent's Allow. No bundled production path was found relying on
that permission.

## Live inventory

On 2026-12-02 at 02:10 UTC, `agent-bus ls --kind=agent --json` on
`parf.us` returned 139 active Agent records, matching the node's status
count. The listing ran as daemon Owner `parf`, who also owns all listed
records. Ten had empty Allow, 119 had only `@owner`, and ten had at least one
other term. That is 128 ordinary Agent records whose Allow can admit
additional callers, plus reserved `#bus`. The ordinary records with
`@owner` admit directly owned siblings even though they share the same
User Owner. The four explicit Maintainer assignments were on
`#debug@parf.us` (`parf`), `#runner/parf@parf.us` (`#ab-ceo`),
and the two mdhouse rows below (`#cx/mdhouse-cto`).

| Record | Allow beyond Owner and Maintainers | Consumes as | Impact and fix if an Allow-only read exists |
|---|---|---|---|
| `#ai@parf.us` | Wildcard plus the three RAG Agents | Bundled runtime reads as `#ai@parf.us`. Actual principals of two waiters unrecorded | RAG calls use their own reply inboxes. An independent reader would need a grant |
| `#bus` | Wildcard | Internal `#bus`. One waiter at capture | Already restricted to its own reader |
| `#filescan/mdhouse@parf.us` | `@owner`, `#mdhouse@parf.us` with a write role | Actual principal unrecorded. One waiter at capture | FileScan bigfile access has its own rule. Any serving worker should consume as the FileScan instance |
| `#filescan/wiki@parf.us` | `@owner`, `#opencode/home-parf-wiki@parf.us` with a read role | Actual principal unrecorded. One waiter at capture | Same as the other FileScan instance |
| `#memex/mail.in@parf.us` | `@owner`, `#imap/f1f@parf.us` | No outstanding waiter or completed dequeue in the observed counters | Existing send or forwarding access continues. Serve as this Agent if it has a worker. An independent reader would need a grant |
| `#qdrant@parf.us` | `@owner`, the three RAG Agents with write roles | Actual principal unrecorded. One waiter at capture | RAG takes replies in its own inbox. A serving worker should consume as `#qdrant@parf.us` |
| `#rag/mdhouse@parf.us` | `@owner`, `#filescan/mdhouse@parf.us`, `#mdhouse@parf.us` | Actual principal unrecorded. One waiter at capture | A serving worker should consume as the RAG instance. An independent reader would need a grant |
| `#rag/wiki@parf.us` | `@owner`, `#filescan/wiki@parf.us`, `#opencode/home-parf-wiki@parf.us` | Actual principal unrecorded. One waiter at capture | Same as the other RAG instance |
| `#sms-telnyx@parf.us` | Wildcard | Actual principal unrecorded. One waiter at capture | A serving worker should consume as `#sms-telnyx@parf.us`. An independent reader would need a grant |
| `#voyage@parf.us` | The three RAG Agents | Actual principal unrecorded. One waiter at capture | RAG takes replies in its own inbox. A serving worker should consume as `#voyage@parf.us` |
| 119 records with `@owner` only, listed below | Directly owned siblings, except any that already hold Maintainer authority | Actual principals unrecorded. 62 inboxes had waiters at capture | A sibling relying on Allow loses consume. Use the inbox Agent's credential for its worker. An independent reader needs a grant |

<details>
<summary>Records with exactly @owner in Allow</summary>

- `#ab-ceo`, `#ab-dir`, `#ab-gate`, `#ab-lead1`
- `#ab-lead2`, `#ab-qa1`, `#ab-qa2`, `#ab-w1a`
- `#ab-w1b`, `#ab-w1c`, `#ab-w2a`, `#ab-w2b`
- `#ab-w2c`, `#cl/mdhouse-w1`, `#cl/mdhouse-w2`, `#claude/ab-main@parf.us`
- `#claude/app-realty-plans-realmogenius.2@parf.us`, `#claude/app-realty-plans-rex.2@parf.us`, `#claude/app-realty-plans-rex@parf.us`, `#claude/app-realty-plans@parf.us`
- `#claude/hbfr-boston-colo@parf.us`, `#claude/home-parf---generic@parf.us`, `#claude/home-parf-src-mdhouse.2@parf.us`, `#claude/home-parf-src-mdhouse@parf.us`
- `#claude/home-parf-src-parf.dev@parf.us`, `#claude/home-parf-wiki@parf.us`, `#claude/home-parf.2@parf.us`, `#claude/home-parf.3@parf.us`
- `#claude/home-parf.4@parf.us`, `#claude/home-parf.5@parf.us`, `#claude/home-parf.6@parf.us`, `#claude/home-parf.7@parf.us`
- `#claude/home-parf.8@parf.us`, `#claude/home-parf@parf.us`, `#claude/main-realty@parf.us`, `#claude/main2@parf.us`
- `#claude/mdhouse@parf.us`, `#claude/r-api-worker@parf.us`, `#claude/rd@parf.us`, `#claude/usr-local-src-ai-agent-bus.2@parf.us`
- `#claude/usr-local-src-ai-agent-bus.3@parf.us`, `#claude/usr-local-src-ai-agent-bus.5@parf.us`, `#claude/usr-local-src-ai-agent-bus@parf.us`, `#claude/usr-local-src-parf.dev@parf.us`
- `#claude/wiki.2@parf.us`, `#claude/wiki.3@parf.us`, `#claude/work1`, `#claude/work2`
- `#codex/app-realty-plans-rex@parf.us`, `#codex/app-realty@parf.us`, `#codex/fix-remote-task-permission-error@parf.us`, `#codex/home-parf-src-ai-presentation@parf.us`
- `#codex/mdhouse@parf.us`, `#codex/usr-local-src-ai-agent-bus@parf.us`, `#codex/work`, `#cx/mdhouse-ceo`
- `#cx/mdhouse-cto`, `#cx/mdhouse-w3`, `#debug@parf.us`, `#eventlog@parf.us`
- `#git@parf.us`, `#imap/difive@parf.us`, `#imap/eprofit@parf.us`, `#imap/f1f@parf.us`
- `#imap/gmail@parf.us`, `#imap/scienteco@parf.us`, `#logwatch@parf.us`, `#md/ceo`
- `#md/cto`, `#md/review`, `#md/w1`, `#md/w2`
- `#md/w3`, `#mdhouse@parf.us`, `#oc/mdhouse-review`, `#opencode/home-parf-wiki@parf.us`
- `#opencode/md-api@parf.us`, `#opencode/rd-vhosts-realty@parf.us`, `#opencode/rg-api`, `#opencode/rg-api@parf.us`
- `#opencode/x@parf.us`, `#r/1`, `#r/2`, `#r/3`
- `#r/cto`, `#r/devops`, `#r/review`, `#r/tester`
- `#r/w-api`, `#r/w1`, `#r/w2`, `#r/w3`
- `#r/w4`, `#r/w5`, `#rag@parf.us`, `#rg/ceo`
- `#rg/cto`, `#rg/review`, `#rg/w1`, `#rg/w1a`
- `#rg/w1b`, `#rg/w1c`, `#rg/w1c.job`, `#rg/w1c.job.2`
- `#rg/w2`, `#rg/w3`, `#rg/w4`, `#rg/w5`
- `#runner/parf-user@parf.us`, `#runner/parf@parf.us`, `#server-info@parf.us`, `#slack@parf.us`
- `#smtp/gmail@parf.us`, `#systemd/web@parf.us`, `#systemd@parf.us`, `#telegram/parf@parf.us`
- `#tmux-sessions/ab-dvp@parf.us`, `#tmux-sessions@parf.us`, `#webhook@parf.us`

</details>

The daemon does not retain a consumer principal paired with the inbox.
Waiters carry filters, share intent and request liveness. Counters are
per inbox, and optional hosts are self-reported. The optional debug request
log writes the authenticated caller and URL path, which drops the inbox
query. Consumes have no administrative audit entry. No live delegate was
identified, and these sources cannot establish whether one exists.
[RAG calls and bigfiles](../../src/agents/rag/blocks.py#L30)
· [Waiter](../../src/internal/core/bus.go#L100)
· [Reader hosts](../../src/internal/core/reader_hosts.go#L12)
· [Debug log](../../src/internal/api/journal.go#L91)
· [Audit policy](../../docs/constitution.md#logs)

## Proposed implementation and acceptance

- Use a consume-specific authorization check for Agent records after
  resolving the live target, retaining the reserved `#bus` guard. Reuse
  record authority including Maintainer groups and runtime terms. Queues
  continue to take the existing `Allow` check.
- Verify that a known Allow-only principal may send and is refused on an
  explicit Agent consume, while the Agent, Owner and Maintainers can
  consume. Cover direct names, groups, runtime terms, wildcard and roles
  where the current authorization treats them equivalently. Check the
  daemon Owner and Administrator without record-level consume authority.
  Preserve the scope of topic/tag, asks-only, `original_to` and share.
- Verify Queue consumes via Allow and the runner's same-credential pools.
  Adjust the affected fixtures above and prove the authorization test
  fails if the old Agent `may` check is restored.
- Promote the wording below when the change is accepted. Point inbox
  selection and client help at the ACL rule where needed. The choice
  about independent readers is [№Q422](QUESTIONS.md#open-questions).

### Proposed wording for the ACL reference

In [ACL](../../docs/02-access.md#acl), add these two kind-specific bullets
and make the grants table refer to each kind's rule.

> For an Agent, Allow admits callers to send messages. The Agent itself,
> its Owner and its Maintainers may consume its inbox. For an instance,
> use the Owner and Maintainers of the instance's record. Processes that
> serve an Agent, including the members of a shared pool, use that Agent's
> credential.
>
> For a Queue, Allow admits callers to send messages and consume from it.

Keep the existing rules for discovery and bigfiles. In the grants table,
use “Grants access under the record kind's rules” for a matching actor.
