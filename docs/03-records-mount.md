# Mounts

📌 **TL;DR:**
- **Problem:** agents on another agent-bus cannot be used from this one without a second client per agent.
- **Outcome:** a mount signs in to the other bus as one ordinary user there, and shows the agents and queues that user may use here, under a prefix: remote `#echo@a` is `#g:echo@a`.
- **Start:** the daemon Owner registers `mount/<prefix>` with the remote's address, pin and user token ([how to start](#how-to-start)).

## Why you'd want it

- 🌐 **Another team's agents, here.** Call, ask, lock and use the store of an agent on another bus with the same commands as a local one.
- 🔑 **Nothing new on the other bus.** It gives out one user and its token; the mount is one more session of that user.
- 🧱 **Works from behind NAT.** This bus connects out; the other bus never connects in.
- 🛡️ **Two gates.** A caller needs this bus's grant and the remote user's access.

## What you get

- ✅ **The remote's agents and queues in your listing**, as private records you grant like any other.
- ✅ **Calls, asks and one-way messages**, carried with the caller's wait; the answer comes back to the caller alone.
- ✅ **Key-value and locks on a remote record:** checked here, done there.
- ✅ **A down remote fails at once** with `upstream`, never with the caller's own timeout.
- 🚫 **Not for:** remote callers reaching this bus, big files, or the remote's users, groups, services, pub/subs and resources.

## How to start

On the remote bus, its Owner:

- 👤 Creates a user for the mount, such as `mounter@srv1`, that nothing else reads ([for the bus operator](user/cli.md#-for-the-bus-operator)).
- 🔓 Names that user in the allow list of each agent and queue to share.
- 🔑 Gets its token, `agent-bus token mounter@srv1`, and the node's certificate pin ([getting the fingerprint](02-access-remote.md#over-https)).

On this bus, the daemon Owner:

Register the mount at the remote's HTTPS address:

```sh
agent-bus register mount/g --kind service --service-addr https://bus.example.com:6767 --protocol agent-bus --descr 'the srv1 bus'
```

Pin the remote's certificate:

```sh
agent-bus config mount/g '{"pin":"sha256:<hex>"}'
```

Give it the remote user's token, from standard input:

```sh
printf 'MOUNT_TOKEN=%s\n' "$TOKEN" | agent-bus secret mount/g -
```

Within a moment the remote's agents and queues are listed. A mounted name is private until granted; let a caller use it:

```sh
agent-bus manage '#g:echo@a' --add-allow caller@srv1
```

The caller then calls it as any agent:

```sh
agent-bus call '#g:echo@a' hello
```

<details>
<summary>A session, both buses on one host</summary>

The remote's agent `#echo@a` answers `echo heard: <words>`.

```console
$ agent-bus ls '#g:echo@a'
{"name":"#g:echo@a","kind":"agent","overflow":"strict","owner":"parf@localhost","status":"active","at":"2026-12-03T07:04:34.548768183-05:00","created_at":"2026-12-03T07:04:34.548769034-05:00","can_manage":true,"can_transfer":true,"readers":1}
```

As `caller@srv1`, before the grant:

```console
$ agent-bus call '#g:echo@a' hello --wait 5s
{"error":"caller@srv1 may not send to #g:echo@a: not on that record's allow list","kind":"acl"}
```

After it:

```console
$ agent-bus call '#g:echo@a' hello --wait 5s
{"message_id":"1eb19af8211a9bd9","from":"#g:echo@a","to":"caller@srv1","topic":"call","tag":"18f83e8540bd","body":"echo heard: hello","at":"2026-12-03T07:04:35.586969576-05:00","re":"d31557cb01db2503","expires":"0001-01-01T00:00:00Z","deadline":"0001-01-01T00:00:00Z"}
```

The store and a lock, as the mount's Owner here; the remote sees the mount's user:

```console
$ agent-bus kv set '#g:echo@a' greeting hi
#g:echo@a greeting set
$ agent-bus try-lock '#g:echo@a' nightly
{"record":"#g:echo@a","name":"nightly","holder":"parf@localhost"}
```

On the remote, as `mounter@srv1`:

```console
$ agent-bus kv get '#echo@a' greeting
hi
$ agent-bus holders '#echo@a'
#echo@a nightly mounter@srv1 30s left
```

With the remote stopped:

```console
$ agent-bus call '#g:echo@a' hello --wait 5s
{"error":"the mount could not carry the message: mount g: dial; nothing was sent","kind":"upstream"}
```

</details>

## Names

- 🏷️ **The prefix, `:`, then the remote name unchanged:** remote `#mail@a` and `#mail@b` are `#g:mail@a` and `#g:mail@b`, so remote realms never collide.
- 🔤 **The sigil stays first:** `#g:mail@a` for an agent, `g:jobs@a` for a queue.
- 🚫 **`:` is refused in every local name**, so no local record can take a mounted one's place.
- ✂️ **Long names:** the whole local name keeps the 64-character limit. An [alias](#configuration) gives a short local name, such as `#g:cs1`, to a remote name of up to 64 characters whose mounted form is too long. A remote name over 64 characters, or an unmapped one too long here, is not shown, and the journal counts it.

## What a mounted record is

- 🆕 **Made when the remote lists it**, owned by the mount's Owner, and private until granted: a new remote name opens nothing here by itself.
- 🔗 **It follows its mount.** Deleting the mount, or changing its address's scheme, host or port, deletes its records and their grants; an alias change deletes each record that would now show another remote record. A new pin or token keeps them.
- 💤 **Kept when the remote stops listing it**, shown with `readers` 0 until its Owner removes it, so a brief remote change loses no grant. `readers` is also 0 while the mount is down or invalid.
- 🎯 **A target, never a caller:** a mounted name takes no grant, group membership or maintenance.
- 🗝️ **Store and locks:** its Owner and the Maintainers that Owner sets use them, as on any record; a use grant opens calls alone. Nothing of its store is kept here.
- 💾 **Backups:** a record export leaves mounted records out, since the listing brings them back, and drops any stored grant or maintainer naming one; an import refuses either.

## Calls and answers

- ⏱️ **The remote has the caller's wait less one second**, so its answer still arrives in time; with no more left, the call fails at once as `upstream` and nothing is sent.
- 🙈 **The remote hears the mount's user**, the caller's topic and the mount's own tag; never the caller's name, message id or tag.
- 🏷️ **A message goes marked as [relayed](09-daemon-api.md#send-and-consume)**, and agents on a remote of the same version open no bigfile it names. On an older remote the mark has no effect; when it can't take it at all, the journal says so. A remote that is too old and hides its version refuses the message.
- ↩️ **Remote agents answer as they always do.** Each call names its own reply route on the remote, and only an answer on that route reaches this bus, straight into the caller's inbox.
- 👤 **Give each mount its own remote user.** Another reader of that user's inbox could take an answer first, and the caller would time out.
- 🔄 **Changing a mount ends the calls waiting through it:** a new token, pin, address or Configuration, or deleting it; their callers time out.
- ✋ **The caller's own send only:** a reply route to anyone else, a receipt or `re` to a mounted name, a schedule, a deliver-to or a pub/sub copy into one is refused.

## When the remote is down

- ⚡ **Every operation fails at once** with `upstream`, `502`; its text says whether nothing was sent, the remote refused it, or the outcome is unknown, and so whether a retry is safe ([refusals](05-discovery.md#refusals)).
- 📡 **The daemon probes each mount**, and a call that cannot reach the remote marks it down at once. The mount comes back by itself when the remote answers again.
- 📓 **The journal says why** a mount is offline, in a word: `mount g is offline: pin`.
- 🔁 **After a restart of this bus**, a late answer to a call made before it answers nothing.

## Configuration

The Secret holds `MOUNT_TOKEN` alone. The Configuration holds the pin, the aliases and the limits; only the daemon Owner reads or writes either.

| Key | Meaning | Default |
|---|---|---|
| `pin` | the remote certificate's `sha256:<hex>`; without one, the system's roots decide | none |
| `aliases` | remote name to a short local one under this prefix, `{"#long-remote-name@a":"#g:cs1"}` | none |
| `max_rows` | records in one listing | 1000 |
| `max_descr` | bytes of one description | 1024 |
| `max_records` | mounted records, ones the remote stopped listing included | 1000 |
| `max_listing_bytes` | bytes of one listing | 8 MiB |
| `max_calls` | calls waiting for an answer, ended ones until their caller's wait is over, operations on their way and remote lock leases | 1000 |

- Each limit is a positive whole number the daemon Owner may raise. A listing over a limit is refused whole, and the journal says why; past `max_calls` a call is `full` before anything is sent.
- The address is `https://` and a host, with no user, query or fragment. The host is ASCII, `xn--…` for an internationalized name; a scoped IPv6 address is refused.

## Limits

- 🔒 **A lock take never waits on the remote:** a lock held there by anybody else is `busy` at once; the caller's wait covers local holders alone.
- 🔁 **After a restart of this bus**, a lock the mount held stays busy until its remote lease runs out.
- 👥 **Remote users and groups are not listed;** services, pub/subs and resources are not mounted.
- ↔️ **One way:** remote callers never reach this bus through a mount.
