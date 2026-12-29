# Team v2 — shared rules

📌 **TL;DR:** rules every AB-DVP role follows on top of its own role file and [Team v2](../README.md#roles):
the task lifecycle, a review bound to one commit, the hand-off checklist, usage control, doing simple
work directly, area affinity and change-type review triggers. Adopted from the mdhouse team (owner,
2026-11-05).

## On start

Read your role file, this file, `CLAUDE.md` and `CLAUDE.local.md`, then [your checkpoint](#where-notes-live) if you have one.
Confirm your role and current assignment to whoever told you to read it, in one line. If you have no
assignment, wait: a team launch is not a task.

## Starting and leaving

Owner, 2026-12-21: only the CEO and the CTO are started; they watch each other and start workers and everyone else when needed. A role
that has finished may leave by itself, if the CEO or the CTO allows it.

- `#ab-ceo`, `#ab-dir` (CTO) and the `#ab-gate` script stay up. The CEO or DIR starts the rest by name: `.ai-team/start-agents.sh --run w1b`.
  A lead that needs a role asks DIR.
- Finished, and nothing else is assigned to you: commit your work, write your checkpoint, and tell your lead and DIR "done, may I leave?".
- When the CEO or DIR says yes, run `/usr/local/src/ai-agent-bus/.ai-team/start-agents.sh --stop <your role>` (`w1b`, `qa1`) as your last
  action. It closes your own tab; the next `--run` resumes your session.

## Owner questions

Every owner choice is an item in the owning plan's QUESTIONS.md, in [mdhouse's agent markup](http://localhost:7777/mdhouse/doc/agent-markup.md) (owner, 2026-11-05), so the owner answers it in the document: `- ❓ Qnnn title`, details indented, `( )` options with 🌟/⭐, one `> 💡👾` suggestion, IDs mentioned as `№Qnnn`. It reaches the owner through `#ab-ceo`, never as a chat-only question.

## Light on the host

Owner, 2026-11-05: "do not run heavy tests unless really needed". Run focused tests by default. A landing runs the light set through `#ab-gate` ([gate sets](../../../.claude/docs/testing.md#gate-sets)); normal and slow run only before a release. No `--slow`, repeat or load loops, or podman runs unless the task truly needs one and the lead approves it. Run one suite at a time per worker. Kill what you started by pid before you stop.

Owner, 2026-11-06: "do not run tests for minor changes, do not build release bundles - we are not close to release". A minor change (docs, plans, comments, wording, metadata) gets no test runs and no gate of its own: a link check at most, or it rides the next real landing. Whether a small code fix counts as minor is the lead's call; when in doubt, ask #ab-dir. No release bundles, container images, release.sh or podman matrix builds until the owner opens the release.

Owner, 2026-11-06: the live `#ai` runs on a paid production key shared with the realmo.com site. Never call it, or any live paid provider (`#voyage`, SMS, mail), for a test, a check or a demo; tests use their fixture servers. A live call needs the owner's OK each time. `models` is free and allowed.

Owner, 2026-12-02: a runaway paid job (repeated classify, embed or provider calls that fail or repeat) is stopped first and reported after. Any team session runs `stop <agent>` on the agent's runner, as the owner when needed: `env -u AGENT_BUS_SESSION_FILE -u AGENT_BUS_TOKEN agent-bus call '#runner/<name>' --wait 60s --body 'stop <agent>'`. Stop only; delete, unregister and `drop_namespace` still need their own go.

Owner, 2026-11-06: a change to one agent (`src/agents/<name>/`) is tested by that agent's own tests only; it runs no daemon, runner or other subsystem checks. Its deploy replaces `agent.d/<name>` and restarts that one agent (`agent-bus call '#runner/<person>@<node>' restart <name>`), never the runner.

Workers in separate worktrees may run suites or isolated mutants concurrently, one slot each. Follow [the gate lock](../../../.claude/docs/testing.md#the-gate-lock) for exclusive runs and [lock identity](../../../CLAUDE.md#verification).

## Less overhead

- **No hardening** (owner, 2026-12-26): after 1.1.44 only bugs that the owner or a user really hit are fixed. No guards, limits or tests against cases nobody has met.
- **Before giving out or starting any work, ask: does the user or the release need this? If not, it is not started** (owner, 2026-12-26). No plan pages, rehearsals, second readings or tools for small jobs. Independent pieces run at the same time; tests run once, at the end.

Owner, 2026-11-06 ([TD7](../DECISIONS.md#TD7)):

| Rule | Means |
|---|---|
| Findings | A task is a bug the owner or a user really hit, work the owner asked for, or a security hole somebody could really use. Be sceptical: reject a finding with no real impact, saying why. LOW and polish findings go to one list in the plan and are fixed only when their file is touched anyway |
| Reads | Access, secrets and loss of data get two readers and a mutant ([list](#review-triggers)); everything else gets one normal test and one reader, a [simple task](#simple-tasks-go-direct) no reader. QA reads only what is on the list |
| Bookkeeping | The issue and TODO update rides in the landing commit; no separate close-out commit or gate |
| Flaky checks | Fix intermittent failures before landing. The gate stops on failure without a retry or quarantine. See [release circle](../../../.claude/docs/testing.md#release-circle) for interruptions and confirmed external failures. |
| Batches | Small and medium tasks land together in one branch and one gate; one version bump per deploy ([TD6](../DECISIONS.md#TD6)) |

## Task lifecycle

`assigned` → `working` → `ready` → `reviewed` → `landed` → `done`.

| State | Means |
|---|---|
| `ready` | the author committed the scoped change and reported checks and gaps, with the exact commit and `git diff --stat main...<branch>` |
| `reviewed` | the required verdicts name that exact commit. A later fix, rebase or conflict resolution makes it a new commit, which needs a fresh verdict before the gate |
| `landed` | `#ab-gate` put it on main |
| `done` | the close-out names the landed commit and readers, and the plan item is marked done. A WIP or preservation commit is never `ready` or `done` |

A reader answers with the commit it read: `T-n <short sha>: no high` or `T-n <short sha>: HIGH …`.
A lead sends the gate only a branch whose tip is the commit that was reviewed.

## The shared checkout

- Nobody runs `git reset --hard`, `git checkout -- <path>`, `git restore`, `git stash` or `git clean` in the main checkout, not even to undo a mistake of their own: they also discard what others have not committed. Stop, tell your lead, and wait.
- Before any command that changes the main checkout, read the whole `git status`, neither filtered nor cut.
- Try a script that commits only in a clone, and first make sure that it writes there.

## Worktree cleanup

Agreed with #ab-dir, 2026-12-04, after [J177](../../issues/done/2026-12/2026-12-03.md#gate-scratch-cleanup):

- Whoever finishes a task removes their own branch, worktree and tmp folder within the same hour (#ab-dir, 2026-12-28).
- Remove only the exact worktree path you created, confirmed in `git worktree list` in the same command. Never a pattern, never a sweep, never a bare `git worktree prune`.
- Remove your own worktree with `.ai-team/clean.sh <full path>`: it shows what would go, and `--remove` removes it. It does not take a stale "prunable" entry, whose folder is gone; for that, run `git worktree remove <full path>` by hand. A Codex or OpenCode role does the same, because its shell has no bus name and the script refuses.
- A reader never removes a writer's worktree; the writer cleans its own.
- No recursive `rm` on a relative path, by anyone (#ab-ceo, 2026-12-23): on 12-23 an `rm -rf tmp` meant for a worktree ran in the repository root and deleted the shared `tmp/`. Name the full path of your own directory, and list it before you delete it. In a role where it is turned on, [the rm guard](../../../.ai-team/hooks/README.md#what-it-does) refuses the common slips. It is no boundary.
- `tmp/` may vanish. What must survive it lives elsewhere: [what never goes in tmp/](../../../.claude/docs/scratch.md#what-never-goes-in-tmp).
- Log every removal (path, commit, time) in your checkpoint.

## Mac cleanup

Do not access Parf’s Mac in any way, including SSH or port checks, until Parf explicitly authorizes access again. This overrides all earlier permissions.

The cleanup rules below apply only after that authorization (the Mac is short on disk, owner, 2026-12-06).

- Every Mac job removes what it put in `~/agent-bus-dev` before it reports: archives, unpacked bundles, proof files and backups.
- Copy the evidence back to `tmp/` here first.
- The report gives `du -sh ~/agent-bus-dev`: 0, or it names what stays and why.

## Where notes live

- Checkpoints, handoffs, follow-ups and other working notes live in `~/.local/state/ab-dvp-notes/<role>/`, the role without `ab-`, such as `w1b` or `qa2`: folder 700, files 600.
- None of them goes into the repository, whatever the file is called. A finished result goes to its plan or issue.
- An older note under `.ai-team/` stays unstaged until it has moved.

## Hand-off checklist

Before a pause, a compact or restart, a re-assignment, or a usage limit, the worker writes its checkpoint
with every line below, then reports it to the lead:

- task and plan link; owner
- worktree and branch; last commit
- uncommitted changes, if any (commit owned work first when it is at a safe boundary)
- checks run and their result
- what is left; blocker; next step

## A new task starts clean

Owner, 2026-12-17: a task unrelated to what a worker was doing starts in a clean context.

- The coordinator asks for the reset with the order. The worker commits its owned work, replies, then starts
  clean. The order carries everything the new task needs.
- No hand-off for this reset: the old context is what is dropped. Write one only when the old task stays
  unfinished and comes back to the same worker.
- A continuation of the current task never resets.
- How: the worker calls [`ab_reset`](../../../docs/06-launchers.md#reset). An `ab-agy` window cannot: stop and
  start the role.

## Usage and workload control

`#ab-dir` owns it. During active work, about every hour and on resume:

- read every working window's limits: a Claude status line (`5h N%`, `7d N%` = quota **left**), a Codex status
  line (`weekly N% left`), a QA pane's reset time (China time, EST = −13 h);
- record the time, what is left, the resets and the decision in `.ai-team/dir/` notes;
- when a window is low for its planned work: give it smaller tasks, move work elsewhere, or tell it to finish
  its current step, checkpoint and stop. Keep capacity for review and hand-off; keep the Claude windows for
  authority and secret work;
- tell `#ab-ceo` in one line when a limit changes a plan or an ETA.

Workers and readers report low quota to their lead at once, with the reset time. Nobody polls while the team
is idle. This is workload coordination, not purchases or account changes.

## Simple tasks go direct

A simple task, code included, is done by one worker alone, with no planner and no reader (owner, 2026-12-26: "NO
pair programming is needed for simple tasks"). The worker runs the check that fits and sends the branch to the gate.

Simple means all of these: small and clear, easy to undo, a test or one look shows that it works, and nothing in it
is on the [review triggers](#review-triggers) list. Not sure, or it grew on the way: not simple.
An [architectural step](#review-triggers) is never simple.

`#ab-ceo` does small plan and QUESTIONS edits. A lead may write a trivial docs or status change itself (a close-out
note, a TODO flip, a typo, a link) on a branch and send it to the gate, without a worker. Code goes to a worker.

## Area affinity

A worker keeps one area while it has work there: consecutive tasks from the same plan or subsystem go to the
worker that already holds that context. Before accepting unrelated work, a worker says which area it knows.

## Review triggers

Two independent readers and a [mutant](../../../.claude/docs/testing.md#mutation-first-then-belief) are only for a change
to one of these, wherever its files are (owner, 2026-12-26):

- access: who may do what, sign-in, ACL, authority;
- secrets: tokens, keys, passwords;
- loss of data: deletions, overwrites, store migrations.

Storage, parsers, the runner and install are not on the list by themselves; the ⚠️ in [the map](../../subsystems.md)
only says where a reader looks hardest.

Every architectural step gets a review before it is built, however small it looks (owner, 2026-12-26): a new component,
service, table or dependency, a changed contract between parts, a choice that is hard to undo.

Anything else that is not [simple](#simple-tasks-go-direct) needs one reader. An author never counts as a reader.

A reader is a fresh session, reports and does not edit. The author checks each finding and may reject it with a reason.

Simplicity comes first in every review, of a plan or of code (owner, 2026-12-26). The reader asks:

- Was this asked for? A feature, option, setting or fallback that nobody asked for is a finding: remove it.
- Is there a simpler way: less code, fewer parts, something that already exists?
- Is it built for a need that does not exist yet: an extra layer, a general solution for one case?

Overengineering and unasked features are real findings and can block the change. A reader does not ask for extras,
extra tests or protection against cases that cannot happen either.

| Step | Worker | Reader |
|---|---|---|
| Plan of a large task | Opus 5.6 or Fable 5.2, high | GPT-6.3 Astra, medium or high |
| Code | Opus 5.6, medium | GPT-6.2 Sol, medium or high |
| Code written by GPT | GPT-6.2 Sol, medium | Opus 5.6, medium |
| Two readers required | Opus 5.6, high | Opus 5.6 medium and Astra high |

Without quota in the other model family, a fresh session of the same model reads. No review runs at `xhigh` or `max`.

The author runs a changed agent's whole suite once before asking for readers; a reader runs what they need for their
own doubts. When a shared file changed, the author does this for each agent whose behaviour the change can alter. Run
one suite at a time. The author's request and each reader's verdict name the suites they ran, or say none. The landing
[runs a changed agent's suite again](../../../.claude/docs/testing.md#agent-shards).
