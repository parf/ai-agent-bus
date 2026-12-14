# Web face runner pages

📌 **TL;DR:** `/runners` and `/runner` show the runners a visitor may see,
what each answers to `status` and what needs a look; they change nothing.
Each agent's **Manage**, last in its row, opens `/runner-settings` for it:
its controls, and stop, disable and delete in a closed danger-zone expand on the same line, its files and
instances, every result the runner's own answer. With no agent the same page is
the host's settings: `reload` and the inventory. There is no page managing
every agent at once. The face is a client of the runner: it
calls it as the visitor, stores nothing, and edits no record here.
Every page follows the [shell](shell.md#web-face-shell).

## What a runner is here

A record of kind agent named `#runner`, the host runner, or `#runner/<instance>`, bare (this node's) or with one
`@<realm>`, among the records the visitor may see. A bare runner's Host is the node's realm, and its agents are bare. A `runner` tag, or a name such as
`#runner-x@host`, does not make one.

## How the face asks a runner

| | |
|---|---|
| The call | `POST /send` to the runner as the visitor, body one of the runner's [calls](../../../docs/runner/operations.md#controlling-one-agent), topic `web`, a fresh tag, the wait as the message's deadline; then `GET /consume` with that topic and tag, so only the answer is taken from the visitor's inbox ([one reader per inbox](../../../docs/04-messaging.md#one-reader-per-inbox)) |
| Waits | `status` 10 s on a runner's page, 3 s per row of the chooser, `reload`, a control, a save, a create or a delete 30 s, each `read` 10 s |
| No answer | named as no answer, never as a runner with no agents; a `done` receipt with no answer is named too |
| Sent, then lost | a wait that fails after the send was accepted, or a send the daemon never answered, is an unknown outcome: the call may have gone, so it is never shown as refused or as not carried out |
| Known limits | the answer is matched only once the wait is outstanding: a client already reading the visitor's whole inbox may take a very fast answer first, and the face then reports no answer. An answer that comes after the wait stays in the visitor's inbox under its own tag; no later call takes it. A late `read` answer holds non-secret file content or env metadata only, and stays in the visitor's inbox, stored in the daemon's queue, until consumed or expired |
| A refusal | the bus's sentence, as the runner's ACL or visibility decided it; the face adds no access rule of its own |
| A text answer | a runner refusing a verb answers text, shown as it said it |

## `/runners`

| Accessible runners | Answer |
|---|---|
| none | the empty state, linking [the host runner](../../../docs/runner/setup.md#the-host-runner) |
| exactly one | `301` to its `/runner?name=`, decided from this visitor's set on every request; `Cache-Control: no-store` as on every page |
| several | a table: runner, Owner, its answer (`answering · v<version>`, `no answer`, `refused`; `inactive` is not asked), its count of agents the visitor may see; a runner's description in a row of its own under its row |

## `/runner?name=`

`404` for a name the visitor may not see, and for a visible record that is not
a runner.

In **Agents**, search by name or refusal reason and filter by tag or state.
Filter choices and match counts use the visitor’s visible records. The match
count covers all pages.

| Card | Content |
|---|---|
| Head | the runner's name, Owner and description, **Ask again**, which reloads the page and asks `status` once more, and **Host settings**, to [`/runner-settings`](#runner-settingsnamekey) with no agent |
| Alerts | Runner load errors and version warnings. For agents whose records the visitor can see, shows refusals and their reasons, stopped agents, sandbox warnings and the last observed nonzero exit. |
| Runner | answering, version — with a warning when it differs from this node's, older meaning the runner was not restarted after an update — host, the count of visible agents per state, observed process load and queued work for visible agents, when the face received the successful status answer, and the runner’s start time when reported; below them, one compact Agent code · Host settings row with monospace paths and a focusable help tooltip that links to the runner's own record; a whole-load error; or why there is no answer |
| Agents | a paged table drawn as the agents list draws a record: its name, linked to `/agent?name=…&return=/runner?name=…` when the visitor may see it, then its tags, and its description in a row of its own under the agent's; otherwise "its record is not visible to you"; state, with "not enabled" when it is not, and whether it serves itself or runs a script per message; processes running of max (min and max on hover), and since when; protection: sandbox, then its memory and process limits, which its cgroup holds while it runs, and its open files per process, then its disk limit marked *soft: checked at start and after each run*, since the runner measures the work directory only when it starts or reloads the agent and after each run; a warning when the sandbox is off; nothing when the runner does not say; its inbox, queued only when some are, then reading, and last used, both from the visitor's own record listing, so a hidden record shows none; last, **Manage**, using its inventory `key`. The status answer requires an `agents` array. Each row must be an object with nonempty string `key`, `name` and `state` and boolean `enabled`; an unsupported row refuses the whole status answer. Refused rows may retain invalid inventory names for diagnosis. Optional measurements may be absent, including for refused agents. Not answered: "not known", never an empty list |

The first unfiltered page preserves unlinked inventory names for agents whose records the visitor cannot see. The face shows workload and failures only for visible records. Process totals use the runner’s reported running and maximum process counts. Queue totals use the daemon’s observed local inbox counts. Missing observations are omitted.

This page shows status and alerts. Runner operations live under **Manage** and **Host settings**.

## `POST /runner-control`

Fields `name`, `verb` (start, stop, restart, enable, disable) and `agent`, a
key; anything else is `400` and nothing is sent. Sends `<verb> <agent>` and
renders that agent's page with the outcomes of [reload](#post-runner-reload),
the toast naming the verb and agent.

## `/runner-settings?name=&key=`

One agent or instance managed, or with no `key` the host's settings. Each file
is a `read` of the runner
([the host's files](../../../docs/runner/operations.md#the-hosts-files-over-the-bus)).
Its Owner and Maintainers only: when the runner refuses a visitor its files,
the page says "Access denied" once and offers no control, form or file.

| Card | Content |
|---|---|
| Runner, no `key` | Reload, explained as runner-wide, and that it serves again what a stop took down; then the host's inventory `runner/agents.json` below |
| Install a package, no `key` | a package name, and for a repository its address, a full commit and the name typed again ([`POST /runner-install`](#post-runner-install-post-runner-remove)) |
| Package, an agent's, not an instance's | the same form as Update, which replaces the package |
| Head | as the agent's Edit page: back to the runner, the agent kind, its name and, when its record is visible, its Owner; the host's settings name the runner |
| Agent | no heading of its own; from a fresh `status`, the agent the runner names with this `key`: one line, its state, then Start when stopped, Restart when enabled, Enable when not, and Reload, which returns here, then the danger zone; after an action that leaves it starting, short of its kept processes, or still draining after a stop, the page rechecks only its state at 2, 4, 8, 8 and 8 s within one 30 s deadline for waits and reads (`GET /runner-agent-state`, a fresh status read as the visitor, empty for an agent whose record they cannot see) until it settles, never starting in a hidden tab and stopping when the tab is hidden, the page is left or another form is sent; below it the runner's reason and its last exit — code or killed by a signal, when, and its last stderr line — when it says them; a key the runner does not name is reported with no controls |
| Danger zone | at the end of the agent's status line, one closed `<details>`, its summary naming what it holds; opened, its summary stays visible beside the buttons and only clicking that summary toggles it; action round trips return it open, refusals fetch fresh status, and confirmation text is retained — Stop amber, Disable red — each saying on hover what it does and how long it lasts: Stop, unless stopped or disabled; Disable, when enabled; for an instance, Delete, a link to its confirmation; Remove, a link to its confirmation, only where the one removal rule allows it: the visitor manages the runner, the key is a package, its name is not in this node's bundled pack (even for a writable copy), and its code is inside the status's `agent_dir` |
| Recent stderr | for an agent, the runner's [`logs`](../../../docs/runner/operations.md#one-agents-recent-stderr-over-the-bus) answer as plain text: its last 200 lines or 64 KiB, secrets masked; "Nothing written on stderr since the runner started" when empty; a runner without the call is said to offer no logs |
| The author's files | `agent.d/<agent>/agent.json` and `env.dist`, read only, as shown; each headed on one line, the file then what it is, or absent |
| The host's files | for an agent, which of its settings wins, in the runner's [order and precedence](../../../docs/runner/configuration.md#technical-details), naming this agent's files, for an agent that serves itself only the `runner/` env layers; then when a change reaches it: a Save here applies at once, a script run per message using it on its next message and a kept process restarted when its environment or launch changed or else told by SIGHUP, while a hand edit on the host or a change of the record's Secret waits for Reload or Restart; with no `key`, "Reload the runner to apply changes"; `runner/<agent>/env` and `agent.json`, and for an instance its own two, each its own form with a Save, headed on one line by the file, what it is, absent when it is and its sample; an `agent.json` or `agents.json` links its sample of every option on GitHub ([configuration](../../../docs/runner/configuration.md)); a file the runner would not read shows why, with no form |
| Instances | a link to its record, which holds the bus secret and configuration; a Create of `<agent>/<instance>` |

The runner answers the controls and files only to its Owner and Maintainers;
anyone else sees the runner's refusal where the file or the result would be.

## `POST /runner-file`, `POST /runner-instance`

`/runner-file`: `name`, `key`, `file` — only `runner/agents.json` or a
`runner/<agent>[/<instance>]/env` or `agent.json`, else `400` — and `content`,
CRLF made LF. Sends `write <file>` and the content. An answer is the toast
"Saved …"; a refusal is a warning with the runner's reason, and the form keeps
what was typed; an unknown outcome is said as for reload.

`/runner-instance`: `name`, `verb` create or delete, `key` `<agent>/<instance>`.
A created instance opens its page; a delete, and any warning, its agent's
page. A delete needs `confirm` equal to the key: otherwise the confirmation
page again, with a warning, and nothing sent.

`GET /runner-instance-delete?name=&key=`: what deleting the instance takes —
its `agents.json` entry, its env with its secrets, its override — and what
stays — its work, kept token and record — and the key to type again.

## `POST /runner-install`, `POST /runner-remove`

Both are for the runner's Owner and Maintainers: the face answers `403` and
sends nothing when the runner's record does not say the visitor manages it,
and the runner [decides again](../../../docs/runner/operations.md#installing-changing-and-removing-an-agent).

`/runner-install`: `name`, `agent` a package name, `replace` `1` for an
update, and for a repository `url`, `commit` and `confirm`. Sends
`install [--replace] <agent>`, or with a repository
`… git <url> <commit>`, waiting up to 2 minutes. A repository needs an
`https://` or `ssh://` address with no user, password, query or fragment, a
full 40- or 64-hex commit, and `confirm` equal to the name; otherwise a
warning and nothing sent. The address is never shown again, and any runner
text that repeats it shows it cut out. An answer is the toast "Installing …"
or "Updating …"; a refusal is the runner's reason.

`/runner-remove`: `name`, `key` a package, `confirm` and the danger field.
The removal rule above, against a fresh status, decides first (`403` or
`400`, nothing sent). Sends `remove <agent>` only when `confirm` equals it;
otherwise the confirmation page again with a warning. Only the remove's own
answer returns to the host's settings with the toast naming what the runner
kept; an outcome not known shows the agent's page from a fresh status, with
the warning.

`GET /runner-remove?name=&key=`: under the same rule, what removing the package takes — its code,
its inventory entries, its env files with their secrets, its overrides — and
what stays — its work data, tokens and bus records — and the name to type
again.

## `POST /runner-reload`

Form fields `name` and, from an agent's page, `key`. Sends `reload` and renders the page it came from, that agent's or the host's settings:

| Outcome | Shown |
|---|---|
| an answer | the toast "Reloaded: the runner answered" |
| no answer, `done`, or a wait that failed after the send | a warning that the outcome is unknown and may still take effect; nothing is sent again. If the page cannot be drawn around it, the warning is shown alone (502), never the generic "nothing was changed" |
| a refusal | the warning "The reload was not carried out", with the reason |

## Returning

An agent page opened from a runner keeps `return=/runner?name=…`: the record
detail, settings and save paths admit `/runner` beside the record's own list,
under the same local-path check ([shell § return](shell.md#web-face-shell)).

Host env editors always start empty, including after a failed save. Their `read` response supplies only existence, digest, byte size and variable names. The form shows the stored digest and names; saving replaces the entire file. Help links the agent’s bus Secret field, explains host-over-bus precedence, and fills in `sudo cat` with the status-reported host path.
