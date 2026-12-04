# macOS sandbox

📌 **TL;DR:** MAC.3 moved from R1 to R1.1 on 2026-11-01 (Q299); it remains deferred until the owner asks.
`setup --upgrade` on macOS is designed [below](#mac-setup-upgrade) and waits for the owner to approve its scope.

## MAC.3 sandbox

Implementation path: `src/internal/sandbox/`, shared with runner work.

Deferred ([RD166](../R1.0-Release/DECISIONS.md#recorded-decisions)). When the owner asks, the macOS backend (the system's own sandbox profile mechanism) goes behind the existing sandbox port; its acceptance then mirrors the Linux profiles, with a mutant that lets a denied access through.

## Runner backups on macOS

A runner's `backup` needs `age`, which macOS does not ship; without it the call is refused by name ([future](FUTURE.md#runner-backups-on-macos-need-age)).

## Ask AI Web Face and admin MCP on macOS

- Future: install the local Web Face and admin MCP on macOS and verify the service before attaching it to Ask AI.

## Mac setup upgrade

A design note for `setup --upgrade` and `--recover` on macOS. No code until the owner approves the scope ([future](FUTURE.md#mac-setup-upgrade)); one choice is open ([Q464](QUESTIONS.md#Q464)).

### Why

- A Mac moves to a newer bundle only by remove and reinstall: setup refuses another bundle while `current` points at the installed one, and the macOS setup refuses `--upgrade` and `--recover` as Linux-only flags.
- A reinstall by hand moves `current` aside first, so for a time there is no `current`. The 2026-12-04 rerun stopped after its snapshot, and the Mac rebooted before the switch.
- Linux already upgrades this way ([update](../../docs/07-setup.md#update-or-configure)). The Mac path reuses its staging, selection, journal, state copy and rollback (`src/cmd/agent-bus-setup/upgrade.go`, `package_install.go`), and replaces only the service control: launchd for systemd.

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
| steps 6–8 | the new release, staged and checked, on the same state | `--recover` returns to the old release and the snapshot |

- Limit: after a reboot in steps 6–8 the new release may serve for a while before `--recover` runs, and `--recover` drops what was written in that time. Linux has the same limit. Completing the upgrade from the journal instead is a possible later refinement, not part of this task.

### launchd order

- The job file is not rewritten by an upgrade. It already starts `current/agent-busd`, so the daemon's address, owner and TLS arguments stay byte for byte.
- Stop is `bootout` of the daemon job, then a poll until launchd no longer knows the job, bounded by the same deadline setup uses today (`unloadLaunchdJob`, `src/cmd/agent-bus-setup/launchd_control.go`). The job is kept alive by launchd, so only a bootout stops it.
- Start is `bootstrap` of the same file. launchd can refuse it with error 5 for a moment after it reports the job gone; only that error is retried, a bounded number of times (`bootstrapLaunchdJob`). Any other error goes to rollback.
- The job file stays in place while the job is booted out, so a reboot loads it again.
- A user-account runner is a launch agent in its person's desktop login domain, which exists only while that person is signed in at the desktop. Its job starts the installed command link, which follows `current` (`src/cmd/agent-bus-setup/user_runner_launchd.go`).
- Order, as the 2026-12-04 reinstall on the Mac ran it: runner jobs out, daemon job out, daemon job in, verify, runner jobs in. A runner whose person is signed out has no job loaded and nothing to stop; it starts on the new release at the next login.
- The rollback bootstraps the same runner jobs after the old daemon verifies.
- The macOS runner verbs have no refresh today; stopping and starting the loaded runner jobs is new work inside the task.

### TLS

- Preflight reads the TLS arguments from the installed job, as setup does on a repeat run (`keepFromJob`), and checks that the directory loads and that the daemon's account can read it. A node whose certificate would stop the new daemon is refused before any downtime.
- `--tls` and the other TLS flags are refused with `--upgrade`, as on Linux: the upgrade keeps the node's TLS as it is.
- The fingerprint a remote client pins is the same before and after; acceptance compares it.

### State snapshot

- Taken only after launchd reports the daemon job gone, so no process holds the database.
- Before the stop, setup records the size of the database, its write-ahead log and its shared-memory file, without opening the database. After the stop it records them again. Both sets go into the upgrade's output.
- The copy is the whole daemon home: the database with its log and shared-memory files as they are after the stop, the daemon's credentials and its logs. It is root-only, outside the daemon home, on the same volume, and made under a temporary name and renamed when complete.
- Free space for the copy is checked in preflight, and again after the stop with the measured sizes.
- A non-empty write-ahead log after the stop is reported, not refused: with no process on the database the copied set is still consistent.

### What it refuses

Each refusal comes before the daemon stops, and names the next step.

| Case | Refusal |
|---|---|
| No `current`, or one that is not a relative link into the releases directory | not an installed bundle; run setup without `--upgrade` |
| `current` names a release that fails its manifest check | the old release is not a valid rollback target |
| The same release | already current; run setup without `--upgrade` to repair |
| An older version | open: [Q464](QUESTIONS.md#Q464) |
| A journal is present | an upgrade was interrupted; run `--recover` |
| The job file is missing, or does not start `current/agent-busd` (a node set up with `--exec`) | not a managed installation |
| The daemon job is not loaded or not running | start the node first; an upgrade needs a serving daemon to verify against |
| TLS that would not load, or that the daemon's account cannot read | fix it, as setup says today |
| Too little free space for the snapshot | the space needed |
| Any other flag with `--upgrade` or `--recover`; both together; not root | as on Linux |
| A missing Mac prerequisite | as the install says today |

The same version from a different build is another release, and is accepted.

### Rollback

- Runs by itself when steps 4–8 fail, and by `--recover` after an interruption. Both read the journal.
- Order: boot out the daemon job if launchd knows it, select the old release by the same rename, restore the snapshot if the journal names one, bootstrap, verify the old release's version on the daemon's address, remove the journal.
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

- One acceptance on the Mac, under the Mac rules: an upgrade from the installed bundle to the next one. It records `current` before and after, the two size readings, the TLS fingerprint before and after, the daemon's reported build, and a `--recover` drill from a journal left before the stop. No reboot test on the owner's laptop.
