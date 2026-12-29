# Testing and the gate

📌 **TL;DR:** How `src/smoke.sh` picks and runs checks, the gate lock, and how a check proves it can fail. The every-session summary is [CLAUDE.md § verification](../../CLAUDE.md#verification); this page holds the detail.

## Gate sets

Owner, 2026-12-04: "we are running light tests ONLY; big test ONLY before release", "ideally minor tests ONLY touching system we are changing". Until a release opens, nobody runs `--normal` or `--slow`; `#ab-gate` runs `src/smoke.sh --fast`.

| Run | Does | When |
|---|---|---|
| `--fast` (also no flag) | fast checks for touched subsystems only | every landing, with the change's focused tests and mutants |
| `--normal` | normal checks for changed subsystems and fast checks for the rest | targeted diagnosis during a release only |
| bare `--slow` | derives the changed subsystems for a huge change, runs those at slow and the rest at fast | before a release only |
| `--slow all` | [one full circle](#release-circle) including normal coverage, then timing alone | the single release or STABLE run |
| `--normal A,F`, `--slow L` | explicit overrides | before a release only |

- Every executable selection and hand-run shard starts with `src/smoke-first.sh`. The driver shares its result and build with its children. A failure stops the command before any shard starts. The gate returns red and keeps the log. Fix intermittent failures before landing. No automatic retry or quarantine.
- On a private bus, smoke checks CLI status, registration and listing, exact message delivery, a script answer through the runner, and a launcher exchange with the MCP fixture. Add a positive check when a main part changes. To measure coverage, inject small faults in a copy one at a time and report how many smoke alone caught and what it missed.
- These are behaviour tests. Use independently verified expected values from the contract, by hand or with an independent tool. Compare the actual values, including bodies. A program's own output cannot set the expectation. Change an expectation only for a planned change and review the difference.
- Mutants still run as focused tests under [the gate lock](#the-gate-lock).

- Release packaging runs only in the release run: the checks in `src/smoke-map.json` `release` (archives, the container image, distro installs, the INSTALL.md checkout install, the npm container acceptance) are selected only by `--slow all`.
- Before a release run:
  - Run it from a named branch, not a detached worktree: `install_md` pushes `HEAD` into its own scratch repository.
  - `install_md` mounts this account's Bun cache for another user. If a file there is not readable by others, point `BUN_INSTALL_CACHE_DIR` at a readable copy for the run; do not change the cache itself.
  - Keep the host quiet. The CPU measurement runs at normal priority after every other shard exits.
  - Do not run across midnight.
  - Use `AB_RELEASE=1 src/smoke.sh --slow all`. It covers the normal checks, including quiet OOM and PID counters before stress and both distro syntax checks.
- The normal Go shard also vets the Darwin Go code and builds the Go commands for Apple silicon. It runs those checks without executing Darwin binaries or creating release archives.
- Fast checks use explicit essential-operation allowlists in that map. When a changed path names a check without a fast allowlist, that check uses its own normal set; reverse dependencies stay at fast. Release-only bodies still require the release run.
- A landing that changes an agent runs that agent's [whole suite](#agent-shards) instead of its fast list.
- A landing that changes a Go package runs all its tests, as the check `go_packages`: beside the fast lists, with 60 s for each package and no gate lock.
  - The packages and tests too slow for it are under `slow_go` in that map, with their seconds. The output names a changed package that did not run whole, and the command for it. `src/check-test-lists.py` fails for an entry whose package or test is gone.
  - Measured 2026-12-25: 59 of the 65 packages with tests take under 15 s, alone and under a gate's load.
- Of a package that did not run whole, the fast lists hold only a few named tests. The author runs it in full on the final commit, and the tests of the packages that import a changed one where that takes seconds.
  - The hand-over and the reader's verdict name the packages and the commit they ran on. A run of whole packages is a hand-run suite: it takes [the gate lock](#the-gate-lock).
- Every `*.test.ts` file of `src/launchers` and `src/mcp` runs whole in a fast list, so a change to either runs them all. A file left out has its reason under `not_fast` in that map. `src/check-test-lists.py` fails for a file that is in neither.
- `src/mcp/face.test.ts` takes 27 s, so it is left out. A landing that changes `src/mcp` runs it as the check `face_tests`, with the whole suites and under the same rules.
- A fast candidate over 15 seconds fails with a report that names each command it had to stop. It must be narrowed, never given a bigger budget.
- A fast command marked `"beside": true` in that map starts with its shard and runs beside the shard's other commands, under the same 15 seconds. Its output comes whole after theirs. Mark a command only when it writes no file, port or lock that another one uses.
- The Rust client runs one call test when Rust client files change. A change limited to the crate version or changelog skips it. The release runs all Rust client tests and the entire npm archive test file regardless of changes. Cargo builds the test executable before the timed window.
- Normal retains its regression and security checks; slow-set moves require proving the same production mutant fails a faster normal check.
- Documentation-only changes run `python3 -B src/smoke-fast.py go_checks --docs`, about 2 s, without a version bump, a lock or a runtime gate. The gate runs the same for a Markdown-only branch.
  - It runs the `go_checks` commands marked `"docs": true` in that map: those that read the pages of this tree. Every `go_checks` command there says `true` or `false`.
  - Four `go_checks` tests open Markdown and are left out, because they read no page of this tree:
    - In the fast list, marked `false`: `check_links_test` and `check_markers_test` read their own fixtures.
    - In the normal set only, so without a mark: `release-verify.test.sh` reads its own fixtures; `git-install-agents.test.sh` builds agent packages, which hold copies of the licence files.
  - Not covered, because their readers are outside `go_checks`: a Markdown-only branch can still turn main red through these files. Run the command by hand after a change to one:
    - `docs/09-daemon-api.md`: `go test ./internal/api ./internal/capabilities` in `src/` (`route_contract_test.go`, `capabilities_test.go`).
    - `docs/06-launchers.md`: `go test -count=1 ./cmd/agent-bus` in `src/` (`session_file_test.go`). Without `-count=1` Go can show the result from before the change, because the page lies outside the module.
    - `docs/runner/configuration.md`: `bun test test/runners.test.ts` in `src/web/`.
    - `src/plugin/skills/*/SKILL.md`: `bun test admin-mcp.test.ts` in `src/mcp/`. The admin MCP serves these files as its prompts, and the test refuses a tool name that does not exist.
    - A skill file added, renamed or removed; `LICENSE.md`, `licenses/NOTICE.md` or `src/clients/LICENSE.md` moved or removed: `go test ./cmd/agent-bus-setup -run 'Build|Package'` in `src/`. The packages hold copies of these files.

### The environment of a run

- `src/smoke.sh` drops every variable of the caller that is not on the list in `smoke_environment` (`src/smoke-options.sh`), in every set, the release run included. No session, credential, proxy or git setting reaches a check, so a person's run and the gate's see the same.
- A check that needs a variable sets it itself. One that no check can set goes on that list, with its reason. A check without a variable it needs must fail and name it, not skip.
- A variable that chooses the code under test (`MUTANT`, `AB_*_CLIENT_PATH`, `AB_FACE_PROGRAM`) stops the run: set it on the check's own script, run directly.
- The list does not cover files under `HOME`, or a check started without `smoke.sh`.
- Never start `smoke.sh` or another long run under `nohup`; use your tool's background run. Every child then ignores SIGHUP, a shell started that way cannot trap it, and the runner's kept-hangup tests fail (`go_unit`, "go race").

### Never this machine's own bus

A launcher, a runner, the CLI or an MCP server without an address looks for this machine's bus by itself. A scratch home or a network namespace does not hide its socket. So every start in a test names its scratch bus, and has a guard where a lost address could go on to the search.

| What the test starts | What keeps it on its bus |
|---|---|
| a launcher, `launcherCommand(…)` in `src/launchers/launcher-under-test.ts` | [the guard](../../src/launchers/bus-guard.ts), with the environment from `onBus` or `noBus`: it refuses, before anything connects, when the start would reach another bus than the one in `AB_TEST_BUS` |
| a launcher or `agent-bus` from a build, or by its name in a test session's shell | the same guard in front of each: `guardedBuild`, `guardedPath` |
| the MCP server or the light client's connector: `faceCommand(…)` in `src/mcp/face-under-test.ts`, or `server.ts` itself | the same check, before the start, `ownBus(env)`; or the start itself names the scratch address |
| the person-mode MCP server that searches by itself | `withInstalled(…)` in `src/mcp/person.test.ts`: a root of its own with a scratch folder at `/run/agent-bus` |
| a Go test binary, and copies of itself | `api.BlockHostSocketsForTests()` in an `init` or `TestMain` of its package |
| a built program in a Go test, an agent, a daemon, a runner or the CLI in `smoke.sh` | no guard: the start itself names the scratch address, or the session file does |
| `--version`, `--help`, `token --fingerprint` | nothing needed: they end before a search |

- This machine's bus on purpose:
  - Only reading, who holds the gate lock: `smoke-options.sh`, `acceptance/guard.sh`, `agents/db/fixtures.py`.
  - By hand only: `check-deploy.sh` sends messages; `clients/examples/run.sh --live` registers records and makes tokens; `web/probe-unit.sh` reads; `acceptance/runtime-installed.ts` belongs in its container, and on a node reads before it stops.
- The guard does not see: a shell that sets `PATH` anew; the current folder through an empty `PATH` entry; `agent-bus-mcp`, `-token`, `-admin` and `-runner` by name; a TCP address of this machine's daemon on another port than 6767 and 6768. It refuses these two everywhere, so no test's daemon takes them. A login's runtime directory below `/tmp` counts as scratch, not as this machine's.
- Guarded commands lie beside the test's scratch state, or in `tmp/guarded-commands`. Don't delete that folder during a run.
- `cmd/agent-bus`'s tests run with a scratch `HOME`. The light client's default directory does not go by `HOME`, so a connector test passes `--dir`.
- The tests of `cmd/agent-bus-setup` and of the packages that run `bun` fill their usual caches in the home (`pip`, `bun`, `agent-bus/db-wheels`). Nothing else of theirs goes there.

**A trial by hand** of a launcher, a runner or the CLI goes through [the wrapper](../../src/launchers/trial.sh), for example `src/launchers/trial.sh ab-claude --model=haiku`. The command gets a scratch bus and home, sees nothing of this machine's `/run`, `/tmp` and `/var/tmp`, and has a network and processes of its own. It needs the built programs of the checkout, or `CLIENT_BIN`.

- `NET=1` leaves the network on for a runtime's provider; this machine's bus then answers on its TCP port.
- The person's files are not protected: `HOME` is only a variable, and the real `~/.claude` and `~/.ssh` can be read by path or through the account database. So no runner named `#runner/<login>-user` in a trial.

## Selection

- Selection uses the worktree diff against main, including staged and untracked files. A Markdown-only diff runs the link check without selecting any shards. An empty diff runs no checks. Explicit shard or subsystem overrides still select their checks.
- It uses the path letters in [the subsystem map](../../Plans/subsystems.md), and reverse dependencies in `src/smoke-map.json`.
- Shared test/build dependencies or unmapped paths promote every subsystem to the requested set.
- Version stamps and the deploy changelogs do not select runtime shards.
- The output names the set and reason for each subsystem.

### Agent shards

The agent shards live in `src/agents/smoke.sh`, and each agent names the shared files it uses:

| Diff | Agent checks |
|---|---|
| Only inside `src/agents/`, with prose at most | The checks that own a changed path, plus `agent_pack`, the pack contract; every other check is skipped. An agent file no check owns runs every agent check |
| Any other | Like every subsystem: an agent shard tagged with a changed letter, or a reverse dependency of one, runs at the requested set, the rest at fast |

At `--fast`, each agent whose folder changed, or whose suite loads a changed file under `src/agents/`, runs its whole suite:

- The whole suites start after the fast checks, one after another. A hand-run `--fast` that selects one needs your own hold on [the gate lock](#the-gate-lock).
- An agent's row in `src/smoke-map.json` names every code file under `src/agents/` that the agent or its tests load, another agent's included. `src/agents/agent_map_test.py`, part of `agent_pack`, fails with the missing path, or with the folder of an agent that has no check.
- `.ai-team/tests/deploy-bump-ship-test.py`, also part of `agent_pack`, builds every agent's package and fails when `.ai-team/deploy-bump.sh` counts a file that the package does not hold, or misses one that it does.
- A landing runs nothing as root. The root parts of #git and #systemd are named in the output as `NOT RUN, needs root`; the author and the readers run them by hand.
- Limit: the whole suites one landing selects must stay under about 8 minutes, because the gate holds its lock for 20 minutes and never extends the hold (`.ai-team/tests/gate-lock-test.sh` checks that it is long enough). The fast checks before them take up to about 100 s. Measured 2026-12-23: all the agents' take 392 s and `face_tests` 27 s, the 22 that load `metadata.py` take 275 s, and the slowest one, #db, takes 57 s.

## Release circle

- Only the full release driver keeps a place. It runs the fixed `SHARDS` order, recording each part by name because each has its own fixtures. The clean Git commit identifies the code, smoke driver, tests and expected results. Every required name must have a passing result on that commit. The driver checks it again at the end.
- On failure, stop starting parts, let running parts finish and record the first failure in traversal order in `tmp/circle`. The report names passes, failures, skips and outstanding parts. After a correction, start there, wrap around and run everything on the new commit. A previous pass earns no credit.
- A failed or interrupted commit cannot pass on retry. For an interruption or a confirmed external cause, record the reason and reset in the release report. With the run stopped, use `sed -i '1s/^[^ ]*/reset/' tmp/circle` from the same checkout to keep the place and start a fresh full circle. A recorded test failure takes precedence over an interruption and requires correction.
- Only after the complete circle do the `alone` checks in `smoke-map.json` run, singly at normal priority. Only the guide's CPU measurement runs there. Every required part must pass, timing included. A skipped or missing part prevents release success.

## Host limits

- Normal and fast runs write nothing to the host journal or syslog; systemd's own one-line scope notice for a `systemd-run --scope` the check starts is not our output and is allowed (Q327).
- The driver runs at most eight shards at once. Builds and ordinary shards run at `nice -n 19`. The driver retains its priority so timing checks can inherit it.
- Smoke caps Go at `GOMAXPROCS=6` and `-p 4` and cargo at 4 jobs, and builds the client fixture once; `SMOKE_CPU_PERCENT=<n>` adds an optional whole-run CPU quota (default off).
- A normal over all subsystems measured 95 s at peak load 21 on 24 cores (2026-11-02).
- Normal and fast fixtures must not provoke kernel OOM kills or PID-controller rejections. Read the configured limits from a live agent’s cgroup in normal; deliberate over-limit enforcement belongs only to slow.
- Core smoke's local discovery checks use Bubblewrap (`bwrap`) and a rootless mount namespace. The namespace sees the fixture's XDG socket directory and an empty `/run/agent-bus`. A missing tool or unavailable namespace prints a counted `SKIP` with the reason.

## Who runs what

- Claude workers run `smoke.sh` from their session shell as-is, keeping `AGENT_BUS_SESSION_FILE`: it checks their identity before clearing the session itself.
- Codex and OpenCode shells have their session's identity too: a lock taken through MCP is the shell's as well. Check `agent-bus status` first: a session started by an older launcher acts there as the account's User, and its worker does all bus work through MCP until it is started again. Hand-run focused test commands keep `env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN`.
- QA roles use the bus only through their tools and run no smoke that needs the lock. The author or a Claude role runs it and hands them the log.

## The gate lock

- On `smoke-gate`, a hand-run suite or isolated mutant in its own worktree takes any one free slot (`slot-1`, `slot-2` or `slot-3`). A focused non-mutant check needs no lock unless it falls under the exclusive rule.
- Full smoke drivers, CPU timing and all Podman runs are exclusive. Take `slow`, then `slot-1`, `slot-2`, `slot-3` in order. Start only after all four grants.
- Keep every check that requires `slow` exclusive. This includes normal and slow smoke shards, `--fast` selecting whole agent suites or `face_tests`, and the Podman checks in `agent_db`, `agent_dbsync`, `agent_rag`, `distro_install`, `install_md` and `npm_container`. Never bypass a check. Only the driver's own children inherit its check.
- Under your own bus name, call MCP `ab_lock` alone for each lock and read its grant before proceeding. Use a 15-minute TTL, renew each hold before expiry and release all you acquired on exit, even after a partial acquisition. Release before deployment. Never reserve locks for later runs.
- This resource record (`lock://smoke-gate`) is owned by `parf`, and its Maintainers include `#ab-w1a..c`, `#ab-w2a..c`, `#ab-qa1`, `#ab-qa2`, `#ab-dir`, `#ab-lead1`, `#ab-lead2`, `#r/cto` and `#claude/ab-main` (owner, 2026-12-17) ([Team v2](../../Plans/Team.v2/README.md#roles)). If absent, its Owner registers it and grants those Maintainers before gates run.

## Mutation first, then belief

**A green check is evidence of nothing until it has been seen to fail**, and a mutant credited by a build failure takes no credit — it must compile and fail on an assertion.

| Change | Proof it can fail |
|---|---|
| A change to [access, secrets or what can lose data](../../Plans/Team.v2/roles/common.md#review-triggers) | a mutant: break the fix, watch the named check fail on an assertion, restore |
| Any other behaviour fix | one normal test: it fails on the code before the fix and passes after; no mutant |
| Docs, text or Configuration only | none |

A mutant runs only the test that owns its check, never a whole gate; the landing's light set on the final tree follows.

### Shapes found here

Every shape below was actually found in this repository:

| Shape | The check that had it |
|---|---|
| taking the sender's word for a delivery | `ab_reply` said it replied; the routing was nonsense |
| counting nothing | a doubled delivery passed a check that only looked at the last one |
| grepping output that is non-empty either way | `$(cmd; echo -n nothing)` contains *nothing* whatever `cmd` did |
| grepping a word the success answer also contains | a refused receipt and an accepted one both say `receipt` |
| exercising a different path than the one it names | a *waiting reader* check whose inbox still held a message never blocked, so it measured the queued path twice |
| leaning on the refusal to end the command | `agent-bus run` exits when refused and runs forever when not, so removing the refusal hung the check instead of failing it — bound anything whose success does not return |
| signalling the wrong process | `f() { ...; } &` backgrounds a subshell, so the service never got the signal |
| asking a dead process what it left behind | an orphan is reparented to init the moment its parent dies, so `pgrep -P <that parent>` is empty however badly it left — take the pids *before* the kill |
| matching a class name in the inline stylesheet | every page carries the stylesheet, so assert the element form |
| asserting an identity is absent from a listing | the signed-in name is in the page header, so assert the listing's own row |
| a refusal aimed at a subject that does not exist | `/subscribe` was refused for the *caller* being unregistered, so the check passed whichever field the daemon read |
| a presence check against a paginated listing | the listing is paginated, so it passed or failed on where the name sorted — narrow it with `?q=<name>` |

**Naming a shape does not remove it.** Sweep for repeats as part of the fix, not as a later tidy. A mutant that survives because its check was skipped or filtered out is the worst kind of green: name the test that failed.
