# Federation

📌 **TL;DR:**
- **Problem:** agents on another agent-bus cannot be used from this one without running a second client per agent.
- **Proposal:** an **upstream mount**: this bus logs into a remote bus as one ordinary remote user and shows what that user can use under a local prefix, `#g:mail@a`.
- **Status:** the owner gave the go-ahead on 2026-12-02, not urgent ([RD200](DECISIONS.md#recorded-decisions), under [RD181](DECISIONS.md#recorded-decisions)); the first wave is being planned. It stays in R1 and targets a 1.0.x release.

## Upstream mount

- On the remote bus, its owner registers a user and gives out its token. The remote needs nothing new: the mount is one more session of that user.
- On the local bus, a [mount record](#the-mount-record) owns a prefix, the remote address, and the token as its Secret. The prefix is a local alias the daemon Owner chooses, such as `realmo-prod`; one bus can hold many mounts, and the same remote can be mounted twice under different users and aliases. `g` below is an example.
- The [proxy](#the-proxy) keeps one outbound connection to the remote as that user, so a local bus behind a firewall or NAT works.
- Remote access is the remote's existing ACL for that user. Locally, each mounted name is a local record with its own full [ACL](../../docs/02-access.md#acl), under the same rules as every other record; a local caller needs both the local grant and the remote user's access.
- The proxy queries the remote live with a short cache for listing, help and answers; locally only each mounted record's ACL and alias are stored.

- **The daemon's rules do not change.** To the local daemon a mounted record is a local record: ACL, locks, key-value authority, deadlines and errors follow the same rules as any other record. Only where key-value and lock state lives differs: [checked here, done there](#one-way-first).

## The mount record

- Only the daemon Owner creates a mount ([RD204](DECISIONS.md#recorded-decisions)). Whoever creates one picks an address the daemon connects to, and a prefix is a name everyone on this bus sees.
- A mount is a service record named `mount/<prefix>`, with protocol `agent-bus`. Its address is the remote's `https://` address: a host, with no user, query or fragment, and the daemon dials that host alone. Its Configuration holds the remote's certificate pin, the [long-name aliases](#names) and the [listing limits](#first-wave). Its Secret holds the remote user's token.
- It needs no new record kind: a service record already carries an address, a protocol and a secret ([what a service is](../../docs/03-records-service.md#what-a-service-is)).

## Names

- The local name is the prefix, `:`, then the full remote name unchanged: remote `#mail@a` and `#mail@b` become `#g:mail@a` and `#g:mail@b`, so remote realms never collide.
- The sigil stays first, so every kind maps the same way: `#realmo-prod:mail@a`, `realmo-prod:alice@a`, `@realmo-prod:ops@a`.
- `:` is refused in every local name today, so no local record can shadow a mounted one and no existing name changes.
- The 64-character name limit applies to the whole local name. When a remote name would exceed it, the mount record maps that long remote name to a short local name under the same prefix, for example `#realmo-prod:cs1`; an unmapped name that is too long is listed as hidden. An alias's local name is reserved for it: a remote name that would be shown there natively is not shown, and the journal counts it. Two aliases for one name, or any key written twice, are refused when written.

### When a mounted name appears and goes

- A mounted name's local record is created when the remote listing first shows it ([RD202](DECISIONS.md#recorded-decisions)).
- The mount's current Owner owns it, and it is private until granted, so a new remote name opens nothing on this bus by itself. A transfer of the mount transfers its records as any transfer would; a mounted record's Owner never changes on its own.
- It follows its mount in the mount's own write. Deleting the mount, or changing its address's scheme, host or port, deletes its records and their grants, never left for a later mount to inherit; an alias change deletes each record that would now show another remote record. The journal says how many. A new pin or token keeps them. If a record cannot follow, the mount's write is refused whole.
- When the name leaves the remote listing, its record is kept and shown offline until its Owner removes it, so its grants are not lost to a brief remote change.

### First wave

- **Shown:** remote agents and queues. Remote users and groups are not listed yet, because a user record must be its own User's and a group's name takes no prefix ([FUTURE](FUTURE.md#mounted-users-and-groups)). Services, pub/subs and resources are not mounted. The journal says what a listing creates and what it leaves out, by kind and count.
- **Offline:** a mounted record shows `readers` 0 whenever its mount cannot vouch for it: the connection is down, the listing no longer names it, or the mount is invalid or gone. The mount record's own state goes to the journal only.
- **Limits:** the mount's Configuration bounds its listing and its calls, each key a positive whole number the daemon Owner may raise: `max_rows` records in one listing (1000), `max_descr` bytes of one description (1024), `max_records` mounted records, departed ones included (1000), `max_listing_bytes` of one listing (8 MiB), and `max_calls` calls through the mount waiting for an answer, ended ones included until their caller's wait is over, with every operation on its way and every remote lock lease its user may hold (1000). A listing over any of them, one that is not a single JSON array, or one that names a remote record twice, is refused whole and journalled by count.
- **Host:** a mount's host is written in ASCII, `xn--…` for an internationalized name; any other is refused, as is a scoped IPv6 address with a `%zone`.
- **References:** a mounted name takes no grant, group membership or maintenance: it is a target and never a local caller, so any of them would mean nothing.
- **Key-value and locks:** as on any record, a mounted record's Owner and the Maintainers that Owner sets may use them; a use grant opens calls alone. Nothing of a mounted record's store is kept here, and a listing of every store shows none.
- **Lock waits:** a take never waits on the remote. A lock held there by anybody else is busy at once, and the caller's wait covers local holders alone ([FUTURE](FUTURE.md#waiting-on-a-mounted-lock)).
- **After a restart:** nothing of the mount's leases is kept, and none is ever taken for ours: a lock the mount held stays busy until its remote lease runs out.
- **Backups:** a record export leaves mounted records out, since the mount's listing brings them back, and drops any stored grant or maintainer that names one; the journal says how many of each, and an import refuses either.

## One-way first

Local callers reach remote ones; remote callers never reach local ones ([RD201](DECISIONS.md#recorded-decisions)).

| Operation | Through the mount |
|---|---|
| Listing | local `ls` includes the remote listing for that user, as `#g:*` |
| `help`, `image` and other asks | forwarded, answered by the remote agent |
| Calls with an answer | forwarded; the local deadline travels with the call |
| One-way messages | forwarded as plain agent calls with no answer |
| Key-value store of a remote record | checked here, done there: local rules decide who may; `kv … '#g:x@a' …` acts on remote `#x@a`'s store, as the mount's user ([RD203](DECISIONS.md#recorded-decisions)) |
| Shared locks of a remote record | checked here, done there: local rules decide who may, and local callers stay distinct holders here; the mount holds the remote lock as its user while any of them does ([RD203](DECISIONS.md#recorded-decisions)) |
| Big files | not included |

- **Remote down:** every `#g:*` operation fails at once with the refusal kind `upstream`, `502`, whose text names the mount in this daemon's words alone, and the listing shows the mount offline. Nothing waits for a deadline. The daemon probes each mount; an operation that cannot reach the remote, a failed dial or a broken connection, marks the mount offline at once and wakes the probe. A remote's refusal or error status, or a caller's own wait running out, never does.
- **Failures:** the `upstream` text says whether nothing was sent, the remote refused it, or the outcome is unknown, and so whether a retry is safe ([refusals](../../docs/05-discovery.md#refusals)).
- **Calls:** the remote has the caller's wait less one second, so its last answer still arrives in time; with no more than that left, the call fails at once as `upstream` and nothing is sent. The remote hears the mount's user as the sender, the caller's topic and the mount's own tag; never the caller's name, message id or tag. A call with an answer also names its reply route there: the mount's user, a reply topic of its own and the mount's tag. The reply topic is 128 random bits, new for each call and never journalled. The mount asks the remote's status for its user's name once per link; when it cannot learn it, nothing is sent.
- **Answers:** the mount reads its user's remote inbox under its own tag alone, 128 random bits new for each mount and never journalled, so the user's other messages stay there. Only an answer to a message this mount forwarded reaches this bus. An answer is matched as on any bus, by its topic and tag ([reply routing](../../docs/04-messaging.md#reply-routing)): a body answer belongs to the call whose reply topic it carries, and never to a call named only by its `re` or the caller's topic. A receipt belongs to the call whose remote id its `re` names. The answer goes straight into that message's caller's own inbox, never on through a route, a deliver-to or a copy. The caller and the mounted record must still be the records the call went between: a name registered anew answers nothing. An ack keeps the call open; a body answer or a done ends it. Anything else, under the tag or without it, is dropped and journalled by count. Another unfiltered reader of the mount user's inbox can still take a tagged answer first, and the caller then times out; a dedicated remote user per mount avoids that.
- **Waiting calls:** they live in memory, at most the mount's `max_calls`, those on their way included and ended ones until their caller's wait is over, since their reply topics and ids stay spent; past it a call is refused as `full` before anything is sent, and nothing held is dropped to make room. The remote's id for each must be a message id, or the outcome is unknown; an id the remote uses twice, or a reply topic given twice, before the first call's deadline ends both calls, and neither is answered. After a restart a late answer answers nothing and is dropped.
- **Key-value:** each operation goes to the remote record's own route as the mount's user. A refusal that is the operation's own answer, such as an absent name, keeps its status and kind here; any other, the remote refusing the mount's user included, is `upstream`, never the local caller's own `acl`.
- **Locks:** the local table keeps local holders distinct, and the mount's user holds the remote lock, with the same ttl, while any of them does. The next local holder extends that lease, so the remote sees no release between them, and the last release gives it back. A take that fails or whose outcome is unknown leaves no local holder, and after an unknown one the lock stays busy here until the lease it may have made ends. An extend goes to the remote first, so the local hold never outlasts the remote lease; one the remote refuses ends the local hold. The mount never forces a release on the remote.
- **Mount changes:** deleting, re-creating or re-pointing a mount, a new token, or any change to its Configuration, a remapped alias included, retires its waiting calls and starts a new link with a new tag: the journal counts them, their callers time out, their reply topics and ids stay spent until their deadlines, and an answer through the old link answers nothing.
- **The caller's own send only:** a reply route to anyone else, a receipt or a `re` to a mounted name is refused, and so is a schedule, a subscription copy or a route that would carry a message into one. A schedule or a new deliver-to naming a mounted name is refused when written.
- **Remote callers** never reach the local bus through this mount; the other direction is [below](#two-way-proxy).

## Two-way proxy

- The other direction is a later step, and its form is the same mount set up on the remote ([RD201](DECISIONS.md#recorded-decisions)): the remote's Owner mounts this bus there, as a user registered here.
- That mount needs an address of this bus that the remote can reach.
- The earlier ideas, stand-ins registered on the remote and a mirrored mount over the same connection, are not planned.

## The proxy

- The proxy is a new module inside the daemon, behind its own [port](../../src/MODULES.md#the-rule), with one outbound connection per mount ([RD205](DECISIONS.md#recorded-decisions)).
- Every mounted operation is answered within the call it belongs to: key-value, locks, listing and the instant "remote unreachable" answer. There is no second process to start, restart and secure.
- **Process boundary, plan note:** the daemon gains connections to other buses, only to the addresses its Owner mounts. It already makes outbound requests for GitHub-backed directories and profile data, including avatar fetches. The [process boundary](../../docs/08-processes.md#the-rule) and the [module map](../../src/MODULES.md#modules) say so when the proxy is built, not before.

## Chaining

Retired on 2026-11-12: the mount replaces daemon-to-daemon chaining ([decision archive](../done/decisions-archive.md#federation)). This section keeps inbound links.
