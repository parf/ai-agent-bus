# Usage and workload log (#ab-dir, per common.md § Usage and workload control)

| Time (EST) | Window | Left | Resets | Decision |
|---|---|---|---|---|
| 11-05 20:07 | W2C (Codex) | ctx 43%, weekly 38% | — | T-33 writer |
| 11-05 20:07 | W1C (Codex) | ctx 14%, weekly 38% | — | idle; compact before next task |
| 11-05 20:07 | W2B (Claude) | ctx used 50%; 5h/7d not read | — | T-33 reader (confirmed available by W2C) |
| 11-05 20:07 | W1B (Claude) | ctx used 54%; 5h/7d not read | — | idle |
| 11-05 20:07 | leads | not on the bus | — | route directly to workers until back |
| 11-05 20:22 | LEAD1, LEAD2, W1A, W2A (Claude acct 1) | readers 0, queued 5/2/1/1 (lead1 oldest 48h39m) | — | NOT receiving pushes → CEO asked to restart; J95 if still 0 after |
| 11-05 20:24 | W1A (Claude acct 1) | 5h 74%, weekly 96% | — | idle; best Claude capacity now (authority/secret work) |
| 11-05 20:58 | W2C (Codex) | ctx 31%, weekly 36% | — | triage 11-02; may need compact mid-run |
| 11-05 20:58 | W1C (Codex) | ctx 83%, weekly 36% | — | triage 11-01+Oct |
| 11-05 21:14 | W2A \/ W2B \/ W2C | 5h 58% (ctx 36% used) \/ 5h 69% \/ weekly 35% | — | W2C weekly binding: container only if >20% |
| 11-05 21:22 | QA2 (GLM) | 5h LIMIT | 00:49 EST (11-06 13:49 CST) | send nothing; team2 reads → W2C (F1 first), W2B (2c, C3), team1 lends W1C (from ~21:30) for C3 then F6; QA1 stays team1 |
| 11-05 21:39 | QA1 (GLM) | 5h LIMIT | 00:49 EST | send nothing; team1 reads → W1A\/W1B\/W1C |
| 11-05 22:02 | W2B (Claude) | ctx 88% used, 5h 39% (reset 1h47m) | ~23:50 | declined T-39 read; compact after J102 verdict |
| 11-05 22:02 | W1A (Opus) | 5h 31%, 7d 89%, ctx 21% | 5h ~23:10 | review fixes; T-38 S3 after S1 ~23:30 |
| 11-05 23:30 | account 2 (DIR, W1B, W2B, CEO) | 5h 1% | ~23:50 | PAUSED |
| 11-06 01:02 | W2C (Codex) | ctx 25%, weekly 25% | — | F2 rebased e2f37474 → QA2; F1 → W2A ~01:35; compact W2C after checkpoint (lead2 sends path → I forward to CEO) |
| 11-06 01:04 | QA1 (GLM) | reset passed 00:49; idle with 2 stale queued prompts | — | compact QA1 → CEO; team1 reads (T-43, T-39, G3, G-low, G-flags, G4) → W1A/W1C meanwhile |
| 11-06 01:08 | QA1 \/ W2C | QA1 active again (G3 4f364d01 no high), stale prompts in OpenCode session queue, CEO compacts when idle (ctx 58%); W2C compacted, ctx 83% left | — | QA1 back for team1 reads |
| 11-06 01:13 | W1C (Codex) | weekly 24%, ctx 31% | — | finish D1 (2bc65e07, mutant waits lock), then small reads only; G5 → reassign if needed |
| 11-06 01:21 | W1C (Codex) | ctx <30%, weekly 23% | — | compact → CEO; T-43 re-ready 93db87f9; after: D1 mutant, C4 LOWs |
| 11-06 01:27 | QA1/QA2 | now glm-5.3-flash (owner) | — | rule to leads: ⚠️/two-reader changes need ≥1 non-QA reader; W1C + W2B compacted, idle |
| 11-06 02:00 | QA1 (GLM flash) | 5h LIMIT | 06:20 EST (19:20 CST) | send nothing; J111 + T-44 reads → W1B; J116 + RAG-source → W2B (lent from team2); T-45 W1C only, gated after RAG-source |
| 11-06 02:27 | W2A \/ W2B \/ W2C | 5h 25% (7d 73%) \/ 59% \/ weekly 22% | W2A 5h ~04:10 | FS.2 2nd read → W2B; team2 idle |
| 11-06 02:39 | W1C (Codex) | ctx 21%, weekly 21% | weekly 11-10 21:35 | no new tasks; compact only if lead1 asks |
| 11-06 14:01 | W1C (Codex) | ctx 20%, weekly 19% | weekly 11-10 21:35 | compact → CEO; T-50 reader only |
| 11-06 14:02 | W1C (Codex) | ctx 100% (compacted), weekly 19% | weekly 11-10 21:35 | T-50 reader |
| 11-06 14:37 | W2C (Codex) | weekly 18%, ctx 27% | weekly ~11-10 | J123 java/php; compact after; thin for more tasks |
| 11-06 14:41 | W2C (Codex) | ctx 100% (compacted), weekly 18% | ~11-10 | light tasks only |
| 11-06 18:15 | W2C (Codex) | weekly 11% (17% an hour earlier, idle) | ~11-10 | one-off reads only; idle drain noted |
| 11-06 18:15 | W2A \/ W2B | weekly 61% \/ 66%, W2B fresh 5h | — | team2 capacity; J123 restore → W2A if owner says |
| 11-06 19:09 | W2C (Codex) | weekly 7% (idle drain continues) | ~11-10 | no work; short read only if QA2 out |
| 11-06 19:09 | W2A \/ W2B \/ QA2 | 5h 67% 7d 55% \/ 5h 59% 7d 59% \/ up | — | team2 capacity: J126 W2B |
| 11-06 19:30 | QA2 (GLM) | 5h LIMIT | 21:12 EST (10:12 CST) | send nothing; J126 read → W2C (short) |
| 11-06 19:34 | QA1 (GLM) | usable (old limit msg, reset 06:20 passed) | — | lendable to team2 while QA2 out |
| 12-01 20:49 | W1C | Codex weekly 16% left, resets 12-02 15:43 → backup only (lead1). W1A 5h full. |
| 12-01 21:08 | W2C | Codex weekly 16% left (reset ~12-02 15:43?) — T-59 audit only; both Codex (W1C, W2C) near weekly limit → reviews to QA1/QA2 + Claude workers this week. |
| 12-01 21:30 | W2B | Claude 7d 10% left (resets ~12-03 07:30), 5h 54% → reads only (T-57, T-58). W2A 7d 57%. W2C 16% weekly on T-59, stop at ~5% w/ handoff. Three gates ~23:25–23:45 (T-59, T-60, T-58) serialize. |
| 12-02 01:22 | W1B | Fable 7d 7% left (resets ~1d08h), 5h 97%. Leads/W2A 7d 54%. |
| 12-02 01:23 | W2C | Codex weekly RESET to 100% (was 16%). W1C likely too — check. |
| 12-02 01:24 | W1C | weekly 100% (reset). J140 writer → W1C (W1B 7%). T-61 W2A ~01:40, T-62 W2C ~01:40. |
- 16:11 #ab-mac (T-71) will run on Claude account #3: separate usage pool; track it apart in usage.md once live. Mac claude /login done.
| 12-02 17:26 | W1B | Fable 7d 5% (15h37m), 5h 86%, ctx 26% | ~12-03 08:50 | one tiny R1 item max |
| 12-02 17:26 | W2B | Fable 7d 7% (1d04h), ctx 21% | ~12-03 21:30 | one tiny R1 item max |
| 12-02 17:26 | W1C / W2C | Codex weekly 84% / 84%; ctx 63% / 28% | — | W1C owner review then J143; W2C J145 then compact |
| 12-02 17:26 | W2A | Opus 5h 51% 7d 44%, ctx 19% | — | Mac runbooks; watch ctx |
| 12-02 17:26 | QA1 / QA2 | GLM up; ctx 34% / 67% | — | QA1 owner review; QA2 reader team2 |

## Window → account map (2026-12-03 10:42; policy: parf via CEO 10:38 — ai-usage -c hourly, shares claude-2:claude-3:glm:main = 4:4:4:3, main = claude acct 1 + codex)
| Window | Account | State 10:42 |
|---|---|---|
| LEAD1, LEAD2, W1A, W2A (Opus, no 👉N👈) | claude acct 1 (parf@) | weekly 91% used, reset 6h20 (~17:00) → no new work; leads economize |
| DIR, W1B, W2B (👉2👈) | claude-2 | weekly 4% used, 6d21h → take Claude work |
| (none yet) | claude-3 | 12% used, 5d13h → unused capacity |
| W1C, W2C | codex | 7% used, 6d16h → main account share 3 |
| QA1, QA2 | glm | weekly 81% used, reset 14h40 → ahead of pace: lighter |
| GATE | script | — |
| 12-03 10:45 | remap | LEAD1, LEAD2, W1A, W2A restarted on claude-3 (CEO). Now: claude acct1 = none; claude-2 = DIR, CEO, W1B, W2B; claude-3 = LEAD1, LEAD2, W1A, W2A; codex = W1C, W2C; glm = QA1, QA2. W2A hold lifted (claude-3). |
| 12-03 12:13 | ai-usage | acct1 weekly 94% (4h48m; no AB windows — owner use?); claude-2 5h 75% (48m) wk 13%; claude-3 5h 38% wk 18%; codex wk 15%; glm 5h 18% wk 84% (13h) → QA light, prefer claude-3/codex for new work |

## 2026-12-03 12:40
| Account | 5h used | Weekly used | Note |
|---|---|---|---|
| acct1 | 26% | 94% (resets 4h20) | no windows |
| claude-2 | 91% (resets 20m) | 16% | DIR, CEO, W1B, W2B — light until ~13:00 |
| claude-3 | 47% | 19% | room: W2A takes S5a read |
| codex | – | 16% | W1C S5b, W2C AM1b + T-74 read |
| glm | 20% | 84% (resets 12h40) | QA1 T-74 read, QA2 S5a/S5b reads |
- 2026-12-03 13:47: W2B switched to Opus (CEO, after 3 Fable [cyber] stops); quota still claude-2.

## 2026-12-03 13:50
| Account | 5h used | Weekly used | Note |
|---|---|---|---|
| acct1 | 27% | 94% (resets 3h12) | no windows |
| claude-2 | 72% (resets 4h12 ~18:00) | 29% | HOT: DIR, CEO, W1B (T-78 plan), W2B (Opus) — W2B reads only; W1B only T-78; me terse |
| claude-3 | 60% (resets 52m) | 21% | LEAD1/2, W2A (AM2/AM3) |
| codex | – | 20% | room: W1C, W2C take new code (T-74, J172) |
| glm | 25% | 85% (resets 11h31) | QA reads diff-only |

## 2026-12-03 18:01
| Account | 5h used | Weekly used |
|---|---|---|
| acct1 | 13% | 0% (reset) |
| claude-2 | 100% → resetting now | 34% |
| claude-3 | 58% (1h38 left) | 34% |
| codex | – | 38% |
| glm | 17% | 91% (resets 7h17) — QA light |
Owner: dir watches own usage too (claude-2 ran out at 15:00).

## 19:12
| account | 5h | weekly | note |
|---|---|---|---|
| claude (acct1) | 15% (42m) | 1% | room |
| claude-2 (DIR/CEO/W1B/W2B) | 17% (3h52m) | 36% | fine |
| claude-3 | 77% (32m to reset) | 37% | ok, resets soon |
| codex | — | 42% | room |
| glm (QA1/QA2) | 30% | **93%** (6h12m) | weekly nearly out: QA reads only the essentials; overflow reads go to W1C/W2C (Codex) |

## 21:28
| account | 5h | weekly | note |
|---|---|---|---|
| claude (acct1) | 12% (3h21m) | 3% | room |
| claude-2 (DIR/CEO/W1B/W2B) | 61% (1h31m) | 44% | watch |
| claude-3 | 42% (3h11m) | 45% | ok |
| claude-4 | 0% | 0% | new, unmapped |
| codex | — | 55% | ok |
| glm (QA1/QA2) | 16% | **98%** (resets ~01:20) | no QA reads until the reset |
| claude-api | yesterday $117.86 | month $118 | note to CEO |

## 23:24
| account | 5h used | weekly | note |
|---|---|---|---|
| claude (acct1) | 21% (1h36m) | 5% | room |
| claude-2 (DIR/CEO/W1B/W2B) | 10% (4h46m) | 52% | reset 23:00; lead1 misread the statusline (% LEFT) |
| claude-3 | 69% (1h26m) | 49% | ok |
| claude-4 | 0% | 0% | unmapped |

## 2026-12-04 00:21
| account | 5h used | weekly used | note |
|---|---|---|---|
| claude (acct1) | 28% (42m) | 6% | fine |
| claude-2 | 28% (3h52m) | 55% (6d7h) | fine |
| claude-3 | 83% (32m) | 52% | near its cap; resets about 00:53 |
| claude-4 | 10% | 2% | spare |
| codex | — | 67% (6d2h left) | AHEAD of pace: shed Codex writing |
| glm | 24% | 100% until about 01:33 | QA out |
| claude-api | yesterday $117.86 | | |

## 2026-12-04 01:20
- W2B: 14% of 5h left (reset about 04:00), 36% of the week left; pane switched to Opus 4.8. W2A 96% of 5h left.

## 2026-12-04 04:01
| account | 5h used | weekly used | note |
|---|---|---|---|
| claude | 10% | 8% | |
| claude-2 | 3% | 67% | |
| claude-3 | 17% | 57% | |
| claude-4 | 23% | 3% | spare |
| codex | - | 79% (6d left) | far ahead: Codex reads only |
| glm | 0% | 0% | reset: QA usable |

## 2026-12-04 11:57
| Account | 5h | weekly (left) | Note |
|---|---|---|---|
| claude (acct1) | 6% | 12% (6d5h) | room |
| claude-2 (DIR, CEO, W1B, W2B) | 19% | 75% (5d20h) | AHEAD of pace: shift writing off |
| claude-3 | 5% | 61% (4d12h) | slightly ahead |
| claude-4 | 7% | 6% (4d3h) | room |
| codex (W1C, W2C) | - | 91% (5d15h) | NEARLY OUT: Codex windows paused, no new reads |
| glm (QA1, QA2) | 4% | 2% | room: QA takes the reads |
Action (superseded 12:03, owner: Codex unpaused, no rationing): Codex reviews → QA1/QA2; writing away from claude-2 windows (W1B, W2B) where possible.

## 2026-12-04 15:47
| Window(s) | 5h left | weekly left | Note |
|---|---|---|---|
| claude-3 (LEAD1, LEAD2, W1A, W2A) | 7–13% (resets 16:00 / 16:41) | 25–26% (4d08h) | TIGHT for the week: leads + reviews only, no big writing |
| claude-4 (DIR, W1B, W2B) | not shown in panes | — | W1B on G2, W2B reader |
| codex (W1C, W2C) | - | 83% | room: takes writing |
| glm (QA1, QA2) | ctx 36–37% | — | readers |
Action: J202 moves from W2A (claude-3) to W2C (Codex) after its 16:00 Rust fix; W2A stays reviewer.

## 2026-12-05 02:01
| Window(s) | State | Note |
|---|---|---|
| claude-4 (DIR, W1B, W2B) | all three hit the 5h limit ~21:47–22:40; reset 02:00 | DIR missed 22:40–02:00 messages; caught up from git and bus |
| claude-3 (W2A) | 7d 18% | no more reads tonight |
| codex (W1C, W2C) | weekly 52%; W1C ctx 58% (compacted), W2C ctx 17% | W2C compact requested again via CEO |
Action: second reads (UI.5, UI.2b) and UI.3 ready on W1B/W2B now; W1C stands by.

## 2026-12-05 14:49 — account 3 stopped (owner order, via #ab-ceo)
- Down until the owner says otherwise: LEAD1, W1A, LEAD2, W2A (sessions saved). Send them nothing.
- Up: DIR, W1B, W2B (account 4); W1C, W2C (Codex); QA1, QA2, GATE, CEO.
- Routing: team work goes straight to the live workers, with no leads. I take the lead duties (plan talk, close-out reads of docs and status).
- T-89: nothing more until the owner's UI.6 today; W1C drives the Mac (team 1 context).

## 2026-12-05 15:01 — T-90 notes
- LOW (from W2B): src/agents/sms-telnyx sms.py prints its missing-key message to stdout, so the runner's "not configured: <reason>" shows an empty reason. Fix when the file is next touched; include it in the T-90 done report to #ab-ceo.
- 15:03: #ab-ceo moved to Claude account 1 as #ab-ceo2 (owner's choice). Report to #ab-ceo2 from now on.
- 15:05: accounts 2 and 3 are out of usage. #ab-ceo (account 2) is dead: send only to #ab-ceo2. LEAD1, W1A, LEAD2 and W2A stay down. Live: W1B, W2B (account 4); W1C, W2C (Codex); QA1, QA2, GATE.

## 2026-12-05 15:10 — usage policy (owner, via #ab-ceo2); replaces the 4:4:4:3 shares
- Use: Claude account 4 (DIR, W1B, W2B) and GLM (QA1, QA2) for most new tasks; Codex (W1C, W2C) lightly; claude-api only where nothing else fits. Account 1 is the CEO's (#ab-ceo2).
- Not used: accounts 2 and 3. LEAD1, W1A, LEAD2 and W2A stay down until the owner moves them.
- Codex weekly at 15:00: W1C 35%, W2C 35%.
- Decision: T-91 stays with W1C, because only W1C has the Mac route (the owner's 12-04 word: "W1C drives through my ssh") and the T-89 code context. It is kept light: one archive, no extra runs. W1B (account 4) is the fallback if W1C's quota drops. New code or docs work goes to W1B and W2B first.
- LOW (from QA2, T-90 C): voyage.md's 'Installing it' section dropped the true line 'Voyage is included in the installed agent bundle; no build or package copy is needed' (package_install.go:67-70). Restore it when the file is next touched.
- 15:35 (owner via #ab-ceo2): no window moves to account 1. DIR stands in for LEAD1 and LEAD2, and for W1A's AB-expert answers.
- LOW (T-91, W1C): in user mode, setup's admin output prints a generic sudo credential hint, although it never calls sudo. This misleads a standard-account user. Fix when setup's output code is next touched, or batch it into the next setup fix.
- 16:21: W1C (Codex) is at 22% context and 31% weekly. Its T-91 checkpoint has been requested; W1B (account 4) is the Mac fallback.
- 16:50–17:30: DIR itself was at a usage limit (account 4); missed messages were caught up at 17:31.
- 17:31: W1C at 13% context and 27% weekly, told to checkpoint and stop. W2B does the T-95 Mac install. T-91's remainder moves to a fresh worker (W1B after T-96, or W2C) from W1C's checkpoint.
- 17:37 LOW/J (from W2B): 4 runner checkout-sandbox tests fail on main with 'proof must be outside /usr' (the repo lives under /usr/local/src). Needs a J-item and a quarantine or fix; to be given to an idle worker after T-95/T-96/T-97.
- 18:10 pre-existing failures on main (from W2B, to J-items with the 4 runner checkout-sandbox ones): setup TestDarwinManagedTreesUseCheckedFilesystemOperations (an os.OpenFile in darwin_upgrade.go); setup TestDarwinRunnerCommandReadsOnlyAPrivateToken (private state dir); cli TestAskAICLIAttachesOnlyToTheRecordedServer (long TMPDIR).
- 18:16 J-class (from W2B): the repo's tmp/ has the setgid bit, so new dirs come out 02700, not 0700. setup TestDarwinRunnerCommandReadsOnlyAPrivateToken fails under a tmp/ TMPDIR (same class as J210). Add it to the J-items for the env failures.
- 22:30 Account 4 (DIR, W1B, W2B) was at its usage limit 18:21–22:30; wave 2 slipped from 19:15. Reset at 22:30, so the 5h quota is fresh. W2C: weekly 26%, context 69%. W1C: context 13%, stopped. QA1 at 60% context, QA2 at 53%. No claude-api window exists; I asked the CEO for one (Opus max, the final-pass read). Plan: W2B wave-2 rebase and gate, then T-104; W1B T-103 (60–90 min); W2C T-105. Final deploy ~02:00 ET; I told the CEO 23:00 is not reachable.
- 12:41 (12-06) QA1 hygiene: its 'worktree removed' lines for 4 reads were false at send time (T104, T9598b, T9598c, WAVE2). Now removed for real; QA1 runs the removal before sending a verdict. J177 class. Watch for a repeat.
- 12:47 (12-06) Owner: account 4 reset, so use the claude-4 windows more (DIR, W1B, W2B, W2A) and Codex, GLM and API less. Proposed W1A on -4 for the pre-existing test-env failures and the T-91 remainder.
- 12:55 (12-06) FUTURE/LOW from W2A's read: runner --host now defaults to /var/lib/agent-bus/runner with no root refusal, so a hand run as root leaves root-owned files there. File it in the R1.1 FUTURE at the close-out.
- 13:13 (12-06) Pre-existing on main e84e503b5: setup TestBuildShipsAgentRuntimeAndSetupKeepsItRunnable fails with 'db/package.sh: no driver wheels' (AB_DVP AB_DB_WHEELS unset here; T-93's vendored wheels). Give it to W2A's J211 follow-up or file a J-item.
- 13:50 (12-06) Account 4 is at its 5h limit until 17:30 (W1B, W2B wait there). The owner moved DIR and W2A to account 1: keep it lean. W2A (T-91, urgent) is at 79% ctx; its checkpoint is written (13:45). The wave3 tip 907f9727b gets a delta read by QA1 and QA2 and one T-106b mutant by W2C (Codex weekly 25% until 12-11). DIR sends wave3 to the gate in W2B's place.
- 14:00 (12-06) 1.0.68 deployed (c408a7adf); wave3 is live. The new tg window (T-103 TG catcher, Sonnet) runs on account 1, the same account as DIR and W2A, so watch account 1's 5h meter. Account 4 (W1B, W2B) resets at 17:30.
- 14:10 (12-06) Queue for 17:30 (account 4 reset): T-107, setup --upgrade keeps only the new current release → W2B (setup context from T-104/T-106b). Plan first: a failed upgrade restores the old current and removes nothing; delete only after the new current is live and checked; files in data/backups untouched; RD231's way back is uninstall + install of the older archive (no migration between them), else the backup. Two readers (it deletes files). Joins the final pass. W1B is free for the next item. W2A stops after J211.
- 14:10 (12-06) Final-pass queue (batch rule: review, then tests): J211 ab-w2a/test-env 7d3a3cabc (test env fixes; smoke.sh core root, runner proofs, setup Darwin test; 5 mutants red; W2A), T-107 (W2B, ~18:40). Readers for J211: one GLM reader + the final pass. W2A stopped until 17:30.
- 14:12 (12-06) T-108 (owner: downgrade allowed, the daemon guards it) replaces my T-107 way-back ruling. 17:30 split: W2B = T-107 + T-108(2) (setup accepts an older archive; same-release refusal stays) + docs/07-setup update/downgrade section; W1B = T-108(1) the daemon state format version + refusal of newer state (reuse the store's existing version mark if any; owns the constant's home doc). Two readers each. Both ready ~19:00 → final pass with J211. The CEO records the decision replacing RD231/Q464 at landing.
- 14:20 (12-06) J212 filed (own-realm name resolves to the local record; daemon; two readers) → W1B after T-108, final pass. Note for W2A at J211's rebase: main now has Plans/issues/2026-12/2026-12-06.md (J212), add/add with the branch's file: keep both sections in one file, J211 first.
