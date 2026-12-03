# TODO R1.1

## Objective

Prepare the [scope](README.md#scope). Started: items marked ⏳ are in progress; there are no implementation waves committed yet.

## Next step

Proposed work needs scope confirmation and resolution of
[questions](QUESTIONS.md#open-questions). Existing decisions describe targets, not completed code.

## T-74 Desktop and headless setup

- ⛔ T-74 Check prerequisites and install mdhouse according to the [install guide](../../src/INSTALL.md#from-a-release-archive). Depends on [Q436](QUESTIONS.md#Q436) for choosing a layout.
  - With `tmux` missing, both layouts refuse before installation, name `tmux` and give a platform install hint.
  - With `tmux` present and `kitty` missing, desktop setup refuses before installation, names `kitty` and gives a platform install hint. Headless setup succeeds without `kitty` and leaves `mdhouse` absent on a clean host.
  - With both prerequisites present, desktop setup installs mdhouse alongside agent-bus using the supported npm path. On a clean desktop, `mdhouse --help` succeeds after setup.

## Backups

Owner-moved from R1 on 2026-10-30; task IDs and acceptance are preserved.

- ✅ RT13 [Backups](backups.md#backing-it-up): [done](DONE.md#runner-backups)
  - Details: decided: the runner's `backup` verb

## Backup acceptance

- ✅ RBK1 Backup acceptance: [done](DONE.md#runner-backups)
  - Acceptance: The [backup contract](backups.md#backing-it-up) is settled, invoked as the runner's `backup` verb. Implementation must restore an archive with the intended user's key and refuse an unrelated key. Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail. Confirm backup creation works with only the public key available.
  - Mutant: Replace encryption with plaintext output and the format/decryption check must fail; encrypt to the wrong recipient and the intended-user restore must fail.

## macOS sandbox

- ☐ MAC.3 Sandbox: [proposal](macos.md#mac3-sandbox); deferred, built only if the owner asks.
  - Acceptance: mirrors the Linux profiles; a mutant that lets a denied access through fails the owning assertion.

## Batch AI operations

- ☐ BAT1 Batch AI operations: [plan](batch.md#batch-ai-operations), owner 2026-12-02; waits on [Q427–Q431](QUESTIONS.md#batch-ai-operations).
  - Acceptance, against a fixture provider with no paid call:
    - A job over N items gets its name at once and submits exactly one fixture batch. The fixture returns the results shuffled, and the final result still lists every item in the caller's order.
    - Updates follow [Ask AI job progress](streaming.md#ask-ai-job-progress): each names the job with an increasing sequence and carries the whole state. A reconnect gets the latest state without a second submit. A second user cannot read the job.
    - Restarting the agent while the fixture batch runs resumes polling it: the fixture still counts one submit.
    - The fixture expires the batch with part done. The final state lists the done items' results and names the unfinished ones, and nothing is resubmitted.
    - A job over the configured cap is refused before any provider call: the fixture counts none.
    - Bulk RAG, when built: a record whose vectors expired keeps its prior record, and `get` with `check:true` still shows the old head.
  - Mutants: matching by position fails the order check. Dropping the owner check fails the second-user check. Resubmitting on restart or on expiry fails the submit count.

## Services, secrets and configs

- ☐ SSC1 Rename the Web Face Services section to "Services, Secrets and Configs": a company-wide place for shared secrets and configuration, used by people and services as well as agents. Owner, 2026-12-02; discuss before building.
  - Scope: the wording and an agreement on what such a record holds. A [service record](../../docs/03-records-service.md#what-a-service-is) already carries Configuration and Secret.
  - Web Face: the register page accepts Configuration, as the settings page already does.
  - Acceptance: set after the discussion.

## Telegram buttons

- ⏳ TGB1 [Telegram inline buttons](../../docs/agents/telegram.md#buttons), owner 2026-12-02, for memex's note, task, junk and research choices: built, in review.
  - Acceptance, against a fake Bot API with no live send:
    - A `post` with `buttons` sends them as the inline keyboard, and its reply link keeps them. Each limit, and an unknown key in a button, is refused by name with nothing sent.
    - A listed person's tap reaches the posting session with the post's topic, tag and `re`, as `[<who> (TG button)] <data>`; the session's answer is posted as a reply to the post.
    - An unlisted person's tap is refused in a plain chat (recorded in `refused`, no send) and reaches the session in an `anyone: true` chat on a session post there.
    - An expired, evicted or unknown link, and data matching none of the post's buttons, each send nothing.
    - A second tap, two concurrent taps and a resent callback make exactly one send per post. The accepted tap swaps the keyboard for its choice before the answer.
    - Every path, success, each refusal, `drop` and a failed send, answers the tap exactly once, with a notice of at most 200 characters.
    - A send whose outcome is uncertain records the choice and closes the keyboard, and no later tap sends again; a refused or unreachable send records nothing.
    - Every `getUpdates` names `message`, `channel_post` and `callback_query` in `allowed_updates`.
  - Mutants: 65-byte data accepted fails the limit check; no keyboard edit fails the edit check; routing by the chat default, no listed-or-`anyone` check, ignoring expiry, no data check, no recorded choice, no answer on a refusal, an uncertain send treated as a refusal and no `allowed_updates` each fail their check.

## Linear

- ✅ LIN1 Bundle [Linear](../../docs/agents/linear.md#what-it-does) for issue reads and writes, owner 2026-12-02 ([RD199](DECISIONS.md#recorded-decisions)). [Done](DONE.md#linear).
  - Acceptance uses a GraphQL fixture with a fake key. Get and fetch return the same issue and comments. List, search, teams, statuses, labels, projects and users page within configured caps. Search text stays in GraphQL variables. A wrong URL host or mismatched workspace never reaches an issue operation.
  - Help and status name the configured workspace even when the key is absent. A provider echo never puts the key in an answer, log, error or help.
  - A caller with the write role and a listed team can create, update and comment once, with the issue identifier and URL in each answer. A read-only caller, an empty team list or an unlisted target sends zero mutations. Dropping the write response yields an unknown outcome and a mutation count of one.
  - The package works outside the checkout and matches setup's file contract. Mutants break URL host validation, workspace binding, variables, redaction, count and byte caps, role and team checks, one-attempt writes and inclusion of a required runtime file.

## Web Face AI chat

- ☐ T-34 Web Face AI chat backed by an `ab-*` session; moved from R1 by the owner, 2026-11-03.
  - Home: [Web Face chat](ai-setup.md#web-face-chat), [the backing session](ai-setup.md#the-backing-session).
  - Depends: [T-33's Markdown workflow](../../AI-SETUP.md#how-to-start) and the [MDHouse integration read](ai-setup.md#mdhouse-pattern).
  - ☐ T-73 Extend T-34 with the Ask AI panel, page context, session confinement and Web Face confirmation. Follow the [authority plan](ai-setup.md#authority-and-confirmation).
  - [Build slices](ai-setup.md#build-slices) stage the shared session, confinement, Linux activation, job progress, confirmation and runtime adapters.
  - S2.1 acceptance exercises the [whole-preview contract](streaming.md#ask-ai-job-progress) with the Claude transcript reader, durable owner-only jobs and reconnect without resubmission.
  - S3.1 verifies dedicated panel and terminal proposals, one-click approval, one mutation per proposal and a real daemon refusal under the visitor's credential. The [authority checks](ai-setup.md#acceptance) include replay, cross-user and stale approval mutants.
  - S4 qualifies the detected Linux CLI, binds each native delivery to the attached terminal, and runs Codex and OpenCode through the same [whole-preview contract](streaming.md#ask-ai-job-progress) and [proposal confirmation](ai-setup.md#authority-and-confirmation). The confined fixtures check native tool policy, session attribution and refusal of an unqualified build.
  - V1 requires the [network egress build part](ai-setup.md#network-egress).
  - [Acceptance and mutants](ai-setup.md#acceptance) cover the shared session, actual delivery, setup flow and authority boundary.
  - ☐ S5 macOS unconfined Ask AI, after S4: [plan](ai-setup.md#s5-macos-session), following the [macOS decision](ai-setup.md#session-confinement); waits on [Q432, Q434 and Q435](QUESTIONS.md#ask-ai-on-macos).
    - Acceptance on this node: the Darwin cross-build of the runner and CLI succeeds, and the Linux checks are unchanged. With an injected temp directory, the bridge and tmux socket land in the person's private directory. A link there, a directory owned by another login, or one writable by group or others is refused.
    - Acceptance on the owner's Mac, with the person logged in at the desktop:
      - `agent-bus cli` shows the unconfined warning, then starts one session that runs as the person with the dedicated profile, the updater off and the dedicated working directory.
      - A unique marker crosses the bridge and comes back in the answer.
      - A connection to the bridge from an existing other login, such as `nobody`, is refused.
      - A fixture hook in the person's `~/.claude/settings.json` does not run.
      - The runner sends no key to a trust prompt.
      - Without the dedicated login, or without tmux, the CLI names what is missing and starts no model.
    - Mutants: dropping the directory admission fails the refusal check; skipping the peer check fails the other-login check; starting in the home runs the fixture hook; removing the warning fails the warning check.
