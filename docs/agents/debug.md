# Debug: check the bus in a minute

📌 **TL;DR:**
- **Problem:** after an update, "is everything still working?" means poking at several programs by hand, and a quiet failure is easy to miss.
- **Outcome:** one call answers ✅ or ❌ for each part of the bus and for the other helpers on a server, without logging in.
- **Start:** ask it what it can do: `agent-bus help '#debug@node.example'` ([Try this first](#try-this-first)).

## What it does

- ✅ **Bus check in a minute:** six quick checks, each ✅ or ❌, with the failing step named.
- ✅ **Server health overview:** asks the other helpers on the server for their health, and reports a refusal or a missing fact instead of guessing.
- ✅ **Known test messages:** a large answer, a special-character answer, a wait or an error, to compare against what your tool shows.
- ✅ **What the bus delivered:** your roles and the message fields exactly as they arrived.
- ✅ **Its own limits:** the restrictions and settings it runs with, secrets masked.
- 🚫 **Not for:** checking your own permissions (use `agent-bus may-send`), fixing anything, or monitoring over time.

| Call | Does |
|---|---|
| `selftest` | Six quick bus checks, each ✅ or ❌ |
| `doctor` | Asks the other helpers on this server for their health |
| `ping`, `hello` | Answers, to show it is alive |
| `echo`, `roles` | Shows what the bus delivered |
| `sandbox`, `env` | Shows its own restrictions and settings, secrets masked |
| `sleep`, `fail`, `crash` | Waits, answers with an error, or kills itself (the runner restarts it) |
| `big`, `unicode` | Sends a large or special-character answer |

## You'll need

- The [host runner](../runner/setup.md#the-host-runner) with Python 3. Nothing else: the runner gives debug its own credential.

## Try this first

Use the complete name of your [enabled instance](#installing-it) in the commands below.

- Ask it what it can do (read-only):

```sh
agent-bus help '#debug@node.example'
```

## Check the bus in a minute

```sh
agent-bus call '#debug@node.example' selftest
agent-bus call '#debug@node.example' doctor
```

- Any ❌ names a failed check; inspect its diagnostic before changing the bus.
- `doctor full` and `doctor disks` add the raw facts.
- `selftest` exercises ping, echo, a short wait and an error locally, then debug's own KV and lock through the bus; your request and its reply are the external round trip.
- It does not test self-addressed bus calls.
- After a deploy, `src/check-deploy.sh` runs `selftest` on the local `#debug`, by its bare name, or on the target it is given; a ❌ or a missing check fails it.
- With no target it also fails when an enabled agent has no reader: each runner's enabled agents, by that runner's `status`, must be running or idle and read, and so must each standalone agent whose unit systemd has enabled. A record declared down or retired is skipped. A person's user runner that nobody reads is a warning line, not a failure: it runs only while that person's user manager does, and its agents go unchecked. It waits up to 30 s for agents still starting, and lists each one it finds. Only the daemon Owner sees every record, so it refuses any other caller up front, naming the Owner.

## Use examples

| I want to… | Command |
|---|---|
| See raw disk facts | `agent-bus call '#debug@node.example' 'doctor disks'` |
| See delivered roles | `agent-bus call '#debug@node.example' roles` |
| Check I may send to a helper | `agent-bus may-send <name>`, as you |

For a large or non-English test answer, call `big 64` or `unicode`. Debug has no `can` method: it cannot act as you, so use `agent-bus may-send` as your own identity.

## Installing it

- Debug [serves itself](../runner/configuration.md#agents-that-serve-themselves), so the runner never registers it.
- Use the bundled debug package, register it as its Owner, hand the runner its token once, then enable it in the [runner inventory](../runner/configuration.md#inventory) and reload the runner.
- Keep its access list at `@owner`.

<details>
<summary>Step by step</summary>

For the host runner on `node.example`, set `enabled:true` for `debug` in the inventory first, preserving other entries. Then register it, hand over its token and reload:

```sh
agent-bus register '#debug@node.example' --allow=@owner
agent-bus token '#debug@node.example' | sudo install -o agent-bus-runner -m 600 /dev/stdin \
  '/var/lib/agent-bus/runner/tokens/%23debug@node.example'
agent-bus call '#runner@node.example' reload
```

- With explicit arguments `debug.py` runs one method and exits; KV, selftest and doctor need the serving process.

</details>

## Configuration

None.

## Secret keys

None. Its bus credential comes from the runner and stays masked in every answer.

## Who may use it

- Keep the access list at `@owner`: `crash` deliberately kills debug.

| Call | Requires |
|---|---|
| `selftest` and the other probes | The access list only, so a session agent can run the post-deploy check |
| `doctor`, `doctor full`, `doctor disks` | A delivered Owner or Maintainer role for debug itself, even with a wider access list; a role carried from another forwarded record never counts |

## Warnings and alerts

`#debug` [serves itself](README.md#agents-that-serve-themselves), so its web page shows only its starts, stops and exits. **Where** says where to find each of these.

| Where | When | What to do |
|---|---|---|
| answer | A `selftest` step fails (❌) | Read the step's line; the bus function it names is broken |
| page | `crash` was called: the runner records the kill | Expected after a deliberate `crash`; otherwise find who called it |
| journal | `fail` was called: its fixed diagnostic line | Expected after a deliberate `fail` |
| answer | `doctor` could not ask a helper (`not allowed`, `unavailable`) | Allow debug on that helper if the check matters |

## Troubleshooting

| If you see | Do this |
|---|---|
| ❌ on a selftest step | That bus function failed and the post-deploy check fails with it; read the step's line |
| `not allowed: <agent>` from doctor | Debug is not on that helper's access list; grant it there if the check matters |
| `unavailable: <reason>` | Check unsupported or facts missing; nothing was guessed |
| "none installed" | No visible instance of that helper in debug's realm |
| Doctor refused, selftest works | Doctor needs a delivered Owner or Maintainer role for debug itself |

## Technical details

<details>
<summary>Methods</summary>

- Forms: `hello [name]`, `sleep <seconds>` (0–30, also bounded by the message deadline), `fail [code]` (1–255, plus a fixed stderr diagnostic), `crash` (SIGKILL without a core dump, no answer), `big <KB>` (1–64 KiB of ASCII), `unicode` (fixed Cyrillic, emoji, newline, tab and a control byte), `doctor [mode]` with mode `full` or `disks`.
- `env` shows names and masked values: the delivered fields, roles and the bus address visible; the token, the Configuration and every other value masked.
- `sandbox` shows observed uid/gid, restrictions, limits and path writability. `selftest` runs one at a time.
- Input up to 16 KiB. The installed `agent.json` is the method reference (`--help`, `--help-json`); `--help-config` and `--help-secret` describe declarations only.

</details>

<details>
<summary>How doctor decides</summary>

- Doctor finds visible helpers in its own realm by exact template name or template/instance prefix; systemd by its shared capability tag. It never assumes a default name and says "none installed" when none is visible.
- Doctor asks for help first. A helper without declared extras gets only that request.
- Up to 32 targets and 30 seconds in total; two seconds and 4096 characters per remote answer; structured facts capped at 256 KiB and 1000 disk/unit rows. It never forwards caller-chosen commands.
- Verdicts: the fullest filesystem warns at 85% and fails at 95%; any failed unit is a warning, instances counted by template prefix.
- Doctor reports versions when a helper declares `help-json`. [Server-info TLS facts](server-info.md#tls-certificate) flag fewer than 30 days or a pin mismatch. Debug never reads the host certificate.

</details>
