# Runner extensions

📌 **TL;DR:** M.6b edge runners (`#runner@<host>`, decided 2026-12-09), M.7 named-host filtering and RT19 root-runner proposals moved from R1 to R1.1 on 2026-11-01 (Q299). These are targets, not shipped guarantees.

## Edge runners

An edge box hosts agents and holds no bus state; its daemon is elsewhere. Owner, 2026-12-09 (M.6b).

| Part | Rule |
|---|---|
| Name | `#runner@<host>`: the `@` part names the box it runs on; `/` stays for instances (`#runner/<role>`, `#runner/<login>-user`) |
| Its agents | `#<agent>@<host>`, as the runner already names agents outside the bus's own realm; never paired with the main node's bare names |
| Host | A realm name other than the bus's own. A realm a directory backs admits names only by enrolment, so the daemon refuses the registration. An existing `#runner@<host>` must be the registering person's own Agent, not retired: setup reuses it and issues no second token; `agent-bus token --rotate` replaces one |
| Registration | A runner is an agent: the same registration, ACL and ownership. Any person registers `#runner@<host>` for their own machine, and the Owner may register one for another person; the runner serves only its Owner's agents. Setup on the bus node writes the token once; setup on the edge takes the bus address and that token, the token through standard input only |
| Sandboxed agents | A runner-owned relay socket, mode 0600, bound into each sandboxed child, carries bytes to the remote daemon; each child calls with its own token and the relay adds no identity, so the child's network stays off |

Landings: this decision; setup's remote mode and token handover; the relay; user docs.

## Named hosts

M.7 carries the named-host filtering goal from [RD33 / Q158](../R1.0-Release/DECISIONS.md#recorded-decisions). The proposed filtering proxy is the runner’s, reached through a socket mounted into the sandbox and named in `HTTPS_PROXY`, passing only the hosts in `needs`; it covers what goes through a proxy, so an agent needing raw UDP needs the full network. The mechanism and format still need owner approval ([open choice](QUESTIONS.md#runner-extensions)); today’s behavior is [current isolation](../../docs/runner/security.md#isolation-today).

## Root runner

Owner, 2026-10-19: "root runner; allow to run services under specific user; or under root (optional drop permissions)"

Approach written, for the owner's approval: [root runner](root-runner.md#what-the-starter-is-today). Q336 settled that it replaces the standalone starter; the choices left are in [QUESTIONS](QUESTIONS.md#root-runner). Where this section and that topic differ, the topic is current. Original proposal: today each person runs their own runner as `<person>-ab-runner`, and agents that need host access (systemd, logwatch, git) are standalone units on the shared starter. A root runner could keep all of them in one place, per agent `user: <account>` or `user: root` with `drop` of capabilities (e.g. keep only CAP_DAC_READ_SEARCH for logwatch)

Settled, owner 2026-10-19: an agent's account or root is set by whoever has access to the host (the owner’s words, translated: "whoever has access to the host"): it lives in a root-owned host file the runner reads, never in a bus record or call, so no bus caller, Owner included, can raise an agent's privilege ([process boundary](../../docs/08-processes.md#the-rule))

The [open choices](QUESTIONS.md#runner-extensions) precede design. Execution belongs in [RT19](TODO.md#runner-extensions).

## A macOS sandbox

Owner, 2026-12-05 (T-100): macOS has no managed sandbox today; an agent runs as its runner's account, and a `sandbox` key there is refused ([macOS runner](../../docs/platforms/macos.md#client-and-runner)). A real one is future work, not designed: what confines an agent (`sandbox-exec` profiles are deprecated; an App Sandbox needs a signed helper), how a desktop agent such as `say` keeps the sound server, and whether the key then returns are open. Nothing is built for it in R1.
