# Record lifetime

Status: proposed, not built. Open choices are in [questions](QUESTIONS.md#open-questions).

Manual removal of idle addresses is now [built in MVP](../../docs/01-identity-and-authority.md#unregistering).
Automatic lifetime and removal while served remain future scope below.

## Down and retired

**A record says what its owner means it to be, and what separates the words is
what a caller is told to do about it.** One verb sets it, the existing status
edit, with `status` set to `active`, `down` or `retired`. The state is
**declared**, never inferred — the same distinction the hostname field is built
on ([where a member says it is](../R1.0-Release/runner-implementation.md#where-a-member-says-it-is)).

| Declared | Means | What a caller should do | Answer |
|---|---|---|---|
| **down** | out of service, back eventually — this is [today's disabled record](../../docs/01-identity-and-authority.md#record-authority), not a state beside it | back off hard; roughly one retry an hour, not a loop | `409` |
| **retired** | gone for good | stop, and fix the code that still sends here | `410` |

*"Not today"* and *"not ever"* are different, and a caller can act on the
difference: back off, or stop. Collapsing them throws away the only thing the
owner knew and the caller did not.

**Both are the record's owner or its assigned maintainers, in both
directions** — the [record management
authority](../../docs/01-identity-and-authority.md#record-authority) that already
disables and deletes. Declaring and undoing are the same authority: whoever may
retire a name may bring it back. That adds no new authority, needs no new
group, and leaves nobody able to make a change they cannot reverse. The daemon
Owner keeps the node-wide management override it already has over a record, as
it does for reactivating a disabled one today. A record nobody can reach is not an exception: it is
[deleted, not adopted](../../docs/01-identity-and-authority.md#orphaned-records), so
there is no record left to hold authority over.

**The daemon does not retry on anybody's behalf.** These say what a caller
should do; nothing in the bus holds a refused send and tries again later, and
nothing here proposes that it should. The states already settled what happens
to traffic meanwhile: what is queued stays, what is new is refused.

**Neither is a `500`, because neither is a fault.** `500` keeps the one meaning
it has: something actually went wrong, and it was ours. A record that is down
is down *on purpose* — somebody decided it — so the two are opposite claims.
The distinction is also counted: a 500 is deliberately **left out of the
refusal totals**, so that
*"how often am I refusing callers?"* is not answered with a number that
includes our bugs ([refusals](../../docs/05-discovery.md#refusals)). An owner's
decision answered as a server fault would be invisible there and
indistinguishable from a daemon bug in the log.

**Both are listed, with their state.** A disabled record used to be no such
entity: hidden from every listing and answered `404`, which is the *no such
name* this section rules out. `down` replaces that answer with `409`, and the
stored `inactive` is renamed `down` when the state format changes. *Conflicts
with the state this resource is in* is what an administrative state is.

Implementation notes (#ab-dir, 2026-12-09, within the owner's answers):

- A record whose own state is active but whose User is suspended stays no such entity, `404`. Only a record's own declared state answers `409` or `410`.
- A User keeps `active` and `inactive`; the rename touches records only.
- The ACL is asked before the state, so a caller who may not send never learns it.

**Nothing new accumulates is not the same as nothing is there.** A backlog
already in the inbox is kept; what is refused is anything new. That is exactly
what disabling does today ([owner control](../../docs/01-identity-and-authority.md#record-authority)),
and it holds for retirement too: work somebody already accepted is not thrown
away because the name it was for has been given up. Nothing is kept forever by
it either — what is in a queue is subject to the TTL it already had
([message ttl](../../docs/04-messaging.md#message-ttl)), so a backlog nobody
will ever read empties itself rather than becoming permanent.

**410 is chosen for what it means, not because it was free.** *Gone* is the
one code that says a name was real, is not coming back, and that this is
intentional — and a caller may cache that answer, which is the correct thing to
do about something permanent.

**A retired name must never answer *no such name*.** That is the one refusal it
must not borrow: a caller cannot tell it from a typo, and telling a caller its
own name is wrong when the name is right is the answer that sends somebody
looking in the wrong place. Each declared state answers with its own code and
its own words, and a caller acts on them. The daemon already works this way —
one table turns a refusal into a status and a counted reason, so the reason and
the code cannot drift apart ([refusals](../../docs/05-discovery.md#refusals)) —
and `down` already has an answer of its own there. Retirement needs one too;
which code it is belongs to whoever writes it.

**A retired name keeps no credential.** It is dropped with the address, exactly
as [unregistering](../../docs/01-identity-and-authority.md#unregistering) drops it, and for
the reason MVP found: a credential per given-up name is what filled a person's
list. Holding the name costs the record that is already there; holding a
working credential is the expensive half, and this does not.

So **undoing retirement is a person's act, not the agent's.** The agent
cannot ask — it has nothing left to ask with. Whoever manages the record can,
as themselves: a record's owner and maintainers are on the record, and a
person's own credential is the one thing removing a record never takes.
A name brought back needs a credential again the ordinary way, by the owner
asking for one for a name they own
([getting a token](../../docs/02-access.md#getting-a-token)), or by the agent
re-registering when it starts.

**The health checker ignores both**, because both are declared: a record that
was turned off on purpose is not one that failed
([health checker](discovery.md#health-checker)). What the checker reports
is observed, what this verb writes is stated, and a listing that cannot tell
them apart cannot answer *did this break, or did you mean it*.

### Coming back in a moment is not one of them

**A service that is restarting says so itself, and nothing writes it down.**
*Briefly unavailable* is a `503`, and it comes from the service over the
protocol — the thing knows it is warming up, and it is the only thing that
does. It is **not settable**: no verb declares it, the registry has no such
state, and an owner reaching for one is reaching for `down`.

That keeps the axis clean. A **declared** state is a decision somebody made and
the registry holds; **observed** is what the health checker concluded
([health checker](discovery.md#health-checker)); and this is neither —
it is the service answering for itself, in the moment, and gone the moment it
is true again. A record that could be marked briefly-down would be a third
thing to keep in step with the other two, and stale the second nobody updated
it.

**`503` says one thing here, and a full inbox no longer says it.** A full
inbox answers `429` — the sender is outrunning the reader, which is what that
code is for — leaving `503` to the service alone. That is
[built in MVP](../../docs/04-messaging.md#overflow); without it a caller cannot
tell *the service is restarting* from *the reader is behind*, two problems with
different owners and different fixes.

A daemon refusal arrives from the bus; a service's own answer arrives from the
service, where [`protocol`](../../docs/03-records-service.md#how-to-call-it)
says the caller speaks to it directly. Different endpoints, and usually a
caller that knows which one it asked.

**For a bus inbox, the daemon reports what it can observe.** An agent has no
`protocol` and receives work through its inbox. The send result carries
`readers`, the number of outstanding reads when the daemon accepts the send,
including reads restricted to a topic or tag. Zero is reported as “no read is
waiting on `<name>` now”. Mounted names carry no such claim: their queues are
on the remote bus.

**A send still accepts and queues work.** A call may end its wait early only
after the recipient has had zero waiting reads continuously for more than
30 seconds. An intervening reader resets the interval. The caller's deadline
still applies, and ending the wait leaves the message queued. A missing
`ack` is separate evidence: the caller has not heard that the recipient took it.

A busy worker, a restart and a stopped process can all leave no read waiting.
The [health checker](discovery.md#health-checker) owns observed health. A runner
or gateway ([adapters](../../docs/06-launchers.md#adapters)) can still answer
with a service-level `503`. A declaration of `down` is the registry's answer
at send time.

### Retired is not the reservation that was removed

[MVP removed name reservation](../../docs/01-identity-and-authority.md#unregistering) because
every `unregister` bought one, including for every throwaway launcher address.
Retirement is the opposite shape: somebody decides, on a record that already
exists, and nothing accumulates on its own. Unregistering still keeps nothing
and still frees the name; retiring is the other way out, for a name worth not
reusing. **Protecting a name is this, and nowhere else**: the topic R1.3 was
holding for it is [retired](../R1.3/README.md#removed-names).

A retired record also survives what a deletion cannot: **newer record wins per
entry** has no representation for a record that is gone
([registry sync](registry.md#registry-sync)), so a deleted name returns
from whichever peer still holds it. A retired one is a record, and syncs like
any other.

## How long a record lives

**A record is `kept` or `ephemeral`, and that is a different axis from its
kind.** Kind says what the thing is ([record kinds](../../docs/03-records.md#record-kinds));
this says whether the registry is meant to hold it after nobody is using it.

| | Registered by | Expires |
|---|---|---|
| **`kept`** | the runner, and anything that asks for it | never on its own |
| **`ephemeral`** | `agent-bus run` and the dashboard, by default | after long inactivity — weeks, not hours |

The default falls where the registrations do: the runner keeps a list of what
is installed and means every entry to persist
([runner § the list of what is installed](../R1.0-Release/runner-implementation.md#the-list-of-what-is-installed)),
while a name that appeared because somebody ran a command is incidental until
somebody says otherwise. A hand-started agent that is meant to stay says so;
nothing is derived from who registered it, because a derived answer and the
runner's list would be two truths about one thing.

**Nothing that is being served ever expires.** `reading` already says whether a
read is outstanding on an inbox right now
([discovery § what a listing answers](../../docs/05-discovery.md#what-a-listing-answers)),
so the clock only ever considers records nobody is serving, and a rarely-called
tool that is sitting there connected is safe. Inactivity is measured from the
last thing that happened on the name — registered, read, or delivered to — all
of which the daemon already counts.

**A person may always delete, served or not.** The clock is restrained;
authority is not. But deleting a served record is narrower than it looks:

- The daemon **cannot stop the process**. No process the daemon starts may exec
  at all, and the runner is a separate program under its own account, not a
  child ([processes](../../docs/08-processes.md#processes-and-privileges)). Deleting forgets the record; the
  process keeps running, blind, and sends to it refuse as *no such name*.
- **It comes back if that process restarts**, because an agent re-registers on
  every start ([identity § ownership](../../docs/01-identity-and-authority.md#ownership)).

So for something running, the honest order is **stop it, then delete it**, and
delete-while-served is the escape hatch rather than the path.

⚠️ **Expiry is single-node until peer sync has a clock.** Deletion has no
representation in *newer record wins per entry* ([registry sync](registry.md#registry-sync)):
a deleted record returns from whichever peer still holds it, and a wrong clock
stops meaning *a stale record won* and starts meaning *a live record was
deleted somewhere else*. The open question there gates this one.

## External services and their secrets

Status: **promoted out of R1.2 on 2026-09-18.** The design is current MVP scope
and lives in [record kinds](../../docs/03-records.md#record-kinds)
and [service secrets](../../docs/03-records-service.md#secrets),
planned in [0.6.0](../done/R0.8-MVP/0.6.0-TODO.md#remaining-work). This section is a
pointer, not a second copy.

What the owner settled changed the vocabulary this section was written in: the
kind is `service`, not `x-service`, because a bus-delivered name is an `agent`
and the word was free; seeing the entry and reading its secret are one
permission, decided by the record's own ACL; and there is no migration, because
nothing before 1.1 carries a compatibility obligation.

**What R1.2 still owns** is narrower: how a secret is stored and rotated, and
whether a read is recorded. That is [Q73](QUESTIONS.md#open-questions). Whether
the daemon parses the stored bytes at all is a separate MVP question,
[Q77](../done/R0.8-MVP/QUESTIONS.md#open-questions).
