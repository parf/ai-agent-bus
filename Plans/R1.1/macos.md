# macOS sandbox

📌 **TL;DR:** MAC.3 moved from R1 to R1.1 on 2026-11-01 (Q299); it remains deferred until the owner asks.
`setup --upgrade` on macOS is designed [below](#mac-setup-upgrade); the owner approved its scope on 2026-12-04.

## MAC.3 sandbox

Moved to [R1.2](../R1.2/macos-sandbox.md#mac3-sandbox) by the owner on 2026-12-05.

## Runner backups on macOS

A runner's `backup` needs `age`, which macOS does not ship; without it the call is refused by name ([future](FUTURE.md#runner-backups-on-macos-need-age)).

## Ask AI Web Face and admin MCP on macOS

See [MACP1 web panel](#macp1-web-panel).

## Mac user install

T-89 is complete and live on the owner's Mac. T-91 verified the logged-out path, launchd handback and 1.0.68 upgrade. [Done](DONE.md#mac-user-install) · [Tagged archive and UI.6 checklist](TODO.md#r11-release-step).

## Mac setup upgrade

A design note for `setup --upgrade` and `--recover` on macOS. The owner approved the scope on 2026-12-04 and settled its one choice. [RD231](DECISIONS.md#recorded-decisions) · [Native acceptance](DONE.md#mac-setup-upgrade)

### Why

- Before this upgrade path, a Mac moved to a newer bundle by remove and reinstall. The regular install still refuses a different bundle while `current` names an installed one.
- A reinstall by hand moves `current` aside first, so for a time there is no `current`. The 2026-12-04 rerun stopped after its snapshot, and the Mac rebooted before the switch.
- Linux already upgrades this way ([update](../../docs/07-setup.md#update-or-configure)). The Mac path reuses release staging, selection and the journal. It uses launchd for service control and its own state copy and atomic restore.

### Order of work

| Step | What happens | Daemon |
|---|---|---|
| 1. Preflight | Every [refusal](#what-it-refuses) is checked. Nothing is changed | old, serving |
| 2. Stage | The new release is copied beside the old one and checked against its manifest. `current` is untouched | old, serving |
| 3. Journal | The interrupted-upgrade marker is written, the one Linux writes today (`upgradeJournal`), bound to the launchd job file as Linux binds it to the unit | old, serving |
| 4. Stop | Each loaded user-account runner job is booted out, then the daemon job; each is waited for ([launchd](#launchd-order)) | stopped |
| 5. Snapshot | The daemon's state is copied and the copy is named in the journal ([snapshot](#state-snapshot)) | stopped |
| 6. Switch | `current` is replaced in one rename ([swap](#the-current-swap)) | stopped |
| 7. Start | The same job file is bootstrapped | new |
| 8. Verify | The daemon answers on its address with the new release's version and build, within a bounded wait. The job file still has the journal's hash | new, serving |
| 9. Finish | The journal is removed. The runner jobs stopped in step 4 are bootstrapped; a failure there is a warning | new, serving |

A failure in steps 1–3 leaves the old release serving and no journal; a staged release stays on disk, unselected, as on Linux. A failure in steps 4–8 runs the [rollback](#rollback).

### The current swap

- `current` is a relative link to one release directory. A new link is made under a temporary name beside it and renamed over `current`, then the directory is synced. `selectBundle` does this today; the upgrade adds no other way to move `current`.
- `current` is never removed or moved aside, so it always names a complete release that passed its manifest check.
- The old release directory and the state snapshot stay after a successful upgrade, as on Linux. Removing old releases is not part of this task.
- A reboot at any step:

| Reboot during | The Mac comes up on | Then |
|---|---|---|
| steps 1–2 | the old release, with its own state | no journal exists; `--upgrade` simply runs again |
| steps 3–5 | the old release, with its own state | `--upgrade` refuses and names `--recover`, which confirms the old release and clears the journal |
| steps 6–8 | the staged new release, with the live state | `--recover` returns to the old release and the snapshot |
| rollback before publishing the old selector | the staged new release, with the live or restored state | `--recover` finishes rollback |

- Limit: after a reboot in steps 6–8 or during rollback while the new release is still selected, the new daemon may fail to start and need `--recover`. If it serves until recovery, `--recover` drops any writes accepted in that time. Linux has the same write-loss limit. A [boot-time journal check](FUTURE.md#mac-upgrade-recovery-at-boot) could finish or recover the upgrade automatically in a later task.

### launchd order

- The job file is not rewritten by an upgrade. It already starts `current/agent-busd`, so the daemon's address, owner and TLS arguments stay byte for byte.
- Stop is `bootout` of the daemon job, then a poll until launchd no longer knows the job, bounded by the same deadline setup uses today (`unloadLaunchdJob`, `src/cmd/agent-bus-setup/launchd_control.go`). The job is kept alive by launchd, so only a bootout stops it.
- Start is `bootstrap` of the same file. launchd can refuse it with error 5 for a moment after it reports the job gone; only that error is retried, a bounded number of times (`bootstrapLaunchdJob`). Any other error goes to rollback.
- The job file stays in place while the job is booted out, so a reboot loads it again.
- A user-account runner is a launch agent in its person's desktop login domain, which exists only while that person is signed in at the desktop. Its job starts the installed command link, which follows `current` (`src/cmd/agent-bus-setup/user_runner_launchd.go`).
- Order, as the 2026-12-04 reinstall on the Mac ran it: runner jobs out, daemon job out, daemon job in, verify, runner jobs in. A runner whose person is signed out has no job loaded and nothing to stop; it starts on the new release at the next login.
- The rollback bootstraps the same runner jobs after the old daemon verifies.
- Upgrade probes each ordinary account's launchd GUI target by UID. It records the loaded runners in the recovery marker and uses the existing per-user launchd commands to stop and start them.

### TLS

- Preflight reads the TLS arguments from the installed job, as setup does on a repeat run (`keepFromJob`), and checks that the directory loads and that the daemon's account can read it. A node whose certificate would stop the new daemon is refused before any downtime.
- `--tls` and the other TLS flags are refused with `--upgrade`, as on Linux: the upgrade keeps the node's TLS as it is.
- The fingerprint a remote client pins is the same before and after; acceptance compares it.

### State snapshot

- Taken after launchd reports the daemon job gone. Snapshot and rollback assume only `agent-busd` runs as the daemon account. Other processes under that account could write to the database or WAL during the copy or modify the home after the exchange.
- Before the stop, setup records the size of the database, its write-ahead log and its shared-memory file, without opening the database. After the stop it records them again. Both sets go into the upgrade's output.
- The copy is the whole daemon home: the database with its log and shared-memory files as they are after the stop, the daemon's credentials and its logs. It is root-only, outside the daemon home, on the same volume, and made under a temporary name and renamed when complete.
- Setup strips inherited ACLs from new private staging and backup roots and verifies empty ACLs before use. Snapshot and restore copy into the private staging directory. Files and directories are opened without following symlinks. Symlinks are copied as links, and a directory takes the original owner and mode after its children are copied.
- Free space for the copy is checked in preflight, and again after the stop with the measured sizes.
- A non-empty write-ahead log after the stop is reported, not refused: with the daemon stopped and no other writer, the copied set is still consistent.

### What it refuses

Each refusal comes before the daemon stops, and names the next step.

| Case | Refusal |
|---|---|
| No `current`, or one that is not a relative link into the releases directory | not an installed bundle; run setup without `--upgrade` |
| `current` names a release that fails its manifest check | the old release is not a valid rollback target |
| The same release | already current; run setup without `--upgrade` to repair |
| An older version | `--upgrade` never moves a node back; the way back is the rollback ([RD231](DECISIONS.md#recorded-decisions)). Linux refuses it the same way |
| A journal is present | an upgrade was interrupted; run `--recover` |
| The job file is missing, is writable by other accounts, or does not start `current/agent-busd` with its managed database (including a node set up with `--exec`) | not a managed archive installation |
| The daemon job is not loaded or not running | start the node first; an upgrade needs a serving daemon to verify against |
| TLS that would not load, or that the daemon's account cannot read | fix it, as setup says today |
| Too little free space for the snapshot | the space needed |
| Any other flag with `--upgrade` or `--recover`; both together; not root | as on Linux |
| A missing Mac prerequisite setup cannot install | fix the prerequisite named by setup |
| A writable or redirected setup path, including ACL grants that permit changes by non-root accounts, or an executable whose owner or mode is unsafe | fix the named path before upgrading. Setup runs the version probe as the daemon account |
| An Intel Homebrew directory along the managed install paths is brew-owned or group-writable, such as `/usr/local/bin`, `/usr/local/lib` or `/usr/local/var` at mode 0775 | install and upgrade both name the directory, its owner and its mode. The Mac administrator must provide root-owned, protected directories for the managed installation |
| During recovery, the job no longer matches the journal digest, or the recorded snapshot is unavailable after selection | preserve the current installation and investigate the recovery marker |

The same version from a different build is another release, and is accepted.

### Rollback

- Runs by itself when steps 4–8 fail, and by `--recover` after an interruption. Both read the journal.
- Order: stop any loaded desktop runners, then boot out the daemon job. If the new release was selected, exchange the live daemon home with a synced copy of the snapshot in one rename. Keep the new release selected until that exchange and its directory sync succeed. A reboot before the old selector is published uses the new release, which can read either state. Once the old selector is published, it opens only the restored state. Verify the old daemon's version and build before clearing the journal and restarting the runners. If selection never moved, keep the old daemon's state.
- `--recover` refuses when the job file no longer has the journal's hash: somebody changed the node's configuration after the upgrade began, and the file is not put back by guesswork.
- The old release is re-checked against its manifest before it is selected.
- A rollback that fails keeps the journal and the snapshot and says to run `--recover`.
- The result line says which release serves and whether the state was restored.

### Tests and mutants

Setup is a ⚠️ area: two readers, and a mutant for every row below.

- The macOS setup code builds on Linux and takes its system commands and launchd calls through recorded fakes, so these tests run in the Linux gate, as the existing macOS setup tests do. The gate's macOS vet and build covers the rest.

| Test | Mutant that must fail it |
|---|---|
| A failed stage or a refusal leaves `current`, the job and the daemon untouched, and no journal | select the new release before staging is checked |
| With the rename made to fail, `current` still names the old release | remove `current`, then make the link |
| The recorded order is journal, runner bootout, daemon bootout, wait until gone, snapshot, switch, daemon bootstrap, verify, runner bootstrap | take the snapshot before the bootout; write the journal after the stop; start the runner before the daemon verifies |
| Bootstrap is retried on error 5 only, and stops at its limit | retry every error; do not wait for the job to go |
| A new daemon that never reports the new version and build ends on the old release with the snapshot restored | skip the state restore in rollback |
| Each refusal in the table, one case each | drop that check |
| The job file is byte-identical after an upgrade, and TLS that does not load is refused before the stop | rewrite the job file; run the TLS check after the stop |
| `--recover` with a changed job file refuses; with the journal from each step it ends on the old release | accept a changed job file |
| A journal left at each step, then a fresh `--upgrade`, refuses and names `--recover` | ignore the journal |

- The native Mac acceptance covers the live journal drill, upgrade, rerun and protected-path checks. [Rev 20 results](DONE.md#mac-setup-upgrade)

## MACP1 web panel

A fresh fixed-release Mac install should let a mapped person sign in to a local
Web Face, select **Start**, and get an Ask AI answer from their own desktop
runner. This is the R1.1.1 follow-on to [S5's CLI-only decision](resolved.md#Q435).

**Done.** The owner used the panel on his Mac on 2026-12-05, before 1.0.67. W2B saw the Ask AI button and gear on 1.0.67. [Done](DONE.md#mac-ask-ai-panel).

### What is in place

| Piece | What MACP1 can reuse |
|---|---|
| Mac setup | A system LaunchDaemon for `_agentbusd` and a same-named mapped person's LaunchAgent in the graphical login. Setup checks the account map before provisioning the runner and prepares its job for the next login if the person is logged out. [Daemon](../../docs/platforms/macos.md#the-daemon), [desktop runner](../../docs/runner/setup.md#macos-desktop-runner), [setup](../../src/cmd/agent-bus-setup/user_runner_launchd.go) |
| T-78 session | The runner chooses the runtime at Start and launches it in private tmux under the person's UID. Claude's channel and the Codex and OpenCode launcher adapters use the existing Ask AI bridge. The Darwin listener checks the peer UID. The browser can reuse the runner inbox and whole-answer jobs. [Session start](../../docs/user/ask-ai.md#how-a-session-is-started), [launcher adapters](../../src/launchers/ask-ai.ts), [Darwin peer check](../../src/cmd/agent-bus-runner/ask_ai_runtime_darwin.go), [jobs](streaming.md#ask-ai-jobs) |
| Two bus paths | The fixed-install shared socket takes the visitor's credential. The person-mode client checks the exact login's fixed-install account socket for type, ownership and mode. S5-mac Rev 20 B3 verified the installed MCP on that socket. [Mac sockets](../../docs/platforms/macos.md#the-daemon), [J186](../issues/done/2026-12/2026-12-03.md#launchers), [J190 and J206](../issues/done/2026-12/2026-12-04.md#mcp), [MCP admission](../../src/mcp/person.ts) |
| Executable trust | Reuse [`execpath.FindTrusted`](../../src/internal/execpath/trusted.go) for backup and restore's `age`, and the runner's existing checked tmux and Claude paths. The Darwin [Homebrew directory exception](../../docs/platforms/macos.md#homebrew-executable-paths) trusts GID 80 only inside a verified prefix under its verified owner. Keep the shared face jobs on the strict root-controlled release chain. [Prerequisites](../../src/INSTALL-macos.md#before-you-install) |

### Setup and remaining gaps

This records the design at the start of MACP1. See [landed slices and native coverage](#slices-and-acceptance).

- Install separate supervised Web Face and admin MCP processes from the archive's compiled `agent-bus-ts` and packaged web assets. Reuse the Linux [face role](../../docs/08-processes.md#the-web-face) as the account model. Use system LaunchDaemons with dedicated non-login service credentials, root-owned jobs and an explicit environment. Both jobs run as one hidden role account, `_agentbusweb`, as Linux runs both faces as one ([Q461](resolved.md#Q461)). [Build](../../src/build.sh), [Mac setup](../../src/cmd/agent-bus-setup/darwin.go), [launchd domains](https://developer.apple.com/library/archive/documentation/MacOSX/Conceptual/BPSystemStartup/Chapters/CreatingLaunchdJobs.html)
- Both listeners bind loopback at their existing ports. Preserve browser sign-in, the Ask AI TLS-or-loopback check and the admin MCP's bearer check. The browser uses plain local HTTP by default; setup offers HTTPS ([Q462](resolved.md#Q462)). Reuse the Web Face health check and the admin MCP's tokenless 401 probe. Run them locally with a deadline, with redirects and ambient proxies disabled. A health reply alone cannot verify which process answered. [Web Face](../../src/web/server.ts), [admin MCP setup](../../src/cmd/agent-bus-setup/admin_mcp.go)
- Point both services at the Mac's **shared** daemon socket and keep the visitor's session or bearer as the caller. Admin MCP currently admits the Linux shared path by name and probes for token demand. Add the canonical Darwin shared path with the same token-demand check. Keep the daemon's and people's account sockets closed to both service jobs. [Web daemon client](../../src/web/daemon.ts), [admin daemon address](../../src/mcp/admin-mcp.ts)
- Clean Mac setup currently leaves the desktop runner to a separate setup command. Reuse that provisioner for the verified installing Owner as part of the clean setup. Keep the explicit runner install for additional logins. The panel's Linux-shaped name check excludes dotted Mac logins that setup accepts. Align discovery with setup's account rules and keep owner and unique-runner checks. Explain an unavailable desktop runner separately from a failed face. [Mac setup](../../src/cmd/agent-bus-setup/darwin.go), [panel dispatch](../../src/web/ask-ai.ts), [Mac account mapping](../../docs/runner/setup.md#macos-desktop-runner)
- Add the two jobs to clean setup and release inventory. Reuse the [Mac upgrade design](#mac-setup-upgrade) for replacement and rollback. Stage and validate the jobs before replacing existing ones. Report which face or runner is unavailable, and leave the CLI usable if either face fails.

### Risks and boundaries

| Risk | Required proof |
|---|---|
| Face access | The faces run with their role account's access and no further confinement. This is not the Linux units' filesystem, execution and network walls, which stay as they are. Owner, 2026-12-04: "Ask AI - 100% user access; this is admin panel; no limitations; already discussed". Keep [MAC.3](../R1.2/macos-sandbox.md#mac3-sandbox), the agent sandbox, separate. |
| Keychain and launchd domain | The [settled desktop runner](resolved.md#Q432) stays in the person's GUI domain. Only it starts runtimes and accesses the person's normal sign-in. Neither face receives the provider login or unlocks, copies or provisions the Keychain. A locked or signed-out runtime gives the existing sign-in guidance. A system job or SSH session is no substitute for the graphical login. [Mac sign-in](../../docs/platforms/macos.md#ask-ai), [Apple Keychain contexts](https://developer.apple.com/documentation/technotes/tn3137-on-mac-keychains) |
| Wrong local listener | Linux's [launcher check](../../src/launchers/ask-ai.ts) reads the effective service user and `/proc/net/tcp`. Ask AI trusts the loopback admin MCP on the Mac as it does on Linux: no pinned TLS identity, no launchd job check and no connection-time verification ([Q463](resolved.md#Q463)). The options are kept in [local listener trust](../R2.0-Future/local-listener-trust.md). |

### Slices and acceptance

- ✅ **Slice 1 — package and jobs.** On a clean Mac without Bun on the job PATH, setup installs both faces from the archive. Each runs as its designated unprivileged UID and listens only on loopback. Dry-run writes nothing. A repeated install leaves one job per label. A foreign listener or a forced bootstrap failure is reported by name. Test restart and removal without touching the daemon or the person's runner.
  - State: `b59098bb` landed. Rev 20 verified both role-account jobs running on loopback after a same-release setup rerun. The clean system-wide archive run without Bun, and the forced listener/bootstrap and isolated removal cases, have fixture coverage only.
- ✅ **Slice 2 — browser and runner authority.** The clean install provisions the verified Owner's desktop runner without a second setup command. An unmapped or differently mapped login gets a named refusal. Sign in as each of two mapped users, including a dotted login. **Start** finds only the visitor's runner. A visitor cannot open, read jobs from or stop the other runner. Both faces refuse an account socket even if it is reachable. When the visitor logs out of macOS, the faces still answer locally and the panel says the runner is unavailable. The CLI still works when the visitor logs back in.
  - State: `e50cfe27` landed with owner-only discovery and dotted-login fixtures. The native two-mapped-user run, including a dotted login, cross-owner refusal and panel status while its runner's login is out, has no recorded result.
- ✅ **Slice 3 — admin identity.** A tokenless admin probe returns 401. A valid caller gets only their own daemon authority. Ask AI trusts the loopback admin MCP with no connection-time check ([Q463](resolved.md#Q463)), so no impostor or replacement test is required. A missing admin MCP leaves the CLI route usable. Ask AI on a Mac attaches the admin MCP only after that probe, which finds the admin MCP but does not authenticate it, and otherwise uses the CLI. Mutants that drop socket admission or accept a non-401 probe fail their assertions. Setup offering HTTPS ([Q462](resolved.md#Q462)) is later work, not part of these slices.
  - State: `306b69bb` landed. Fixtures exercised the tokenless 401, caller authority and CLI fallback. The owner's panel report did not record native admin MCP attachment or the missing-listener fallback.
- 🟡 **Slice 4 — installed Mac panel.** On the fixed archive, check that `_agentbusweb` can connect to the shared socket. In a graphical login, start Claude, Codex and OpenCode from the chooser with fixture runtimes, submit one question and get one complete answer through each bridge. Reopen without a second start, use **Start again** to switch runtimes, and sign out to stop only the visitor's session. Independently check real sign-in from Terminal with the person's existing login. A session started while the admin MCP answers attaches it and logs no "has no admin MCP" reason. Temporary fixtures hold no real provider credentials. Update the [Mac guide](../../docs/platforms/macos.md#ask-ai), [Ask AI guide](../../docs/user/ask-ai.md#start) and [install guide](../../src/INSTALL-linux.md#get-ask-ai-ready) when the corresponding checks pass.
  - State: The owner confirmed the panel worked on 2026-12-05. W2B saw the button and gear on 1.0.67. Rev 20 verified the loopback jobs, installed person-mode MCP, and Claude Terminal sign-in. Codex and OpenCode were absent from that desk run. The planned three-runtime fixture matrix, reopen without restart, runtime switch, and sign-out isolation have no recorded native result.
