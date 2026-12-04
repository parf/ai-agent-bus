# T-34 and T-73: Web Face AI chat and the Ask AI panel

📌 **TL;DR:** History. T-34 and its T-73 extension closed on 2026-12-04, superseded by the Ask AI line (T-78, T-83, T-85). Results are in [DONE](../DONE.md#ask-ai); current behavior is in the [Ask AI guide](../../../docs/user/ask-ai.md#start).

The plan as it stood when closed:

- ☐ T-34 Web Face AI chat backed by an `ab-*` session; moved from R1 by the owner, 2026-11-03.
  - Home: [Web Face chat](../ai-setup.md#web-face-chat), [the backing session](../ai-setup.md#the-backing-session).
  - Depends: [T-33's Markdown workflow](../../../AI-SETUP.md#how-to-start) and the [MDHouse integration read](../ai-setup.md#mdhouse-pattern).
  - ☐ T-73 Extend T-34 with the Ask AI panel, page context, session confinement and Web Face confirmation. Follow the [authority plan](../ai-setup.md#authority-and-confirmation).
  - [Build slices](../ai-setup.md#build-slices) stage the shared session, confinement, Linux activation, jobs, confirmation and runtime adapters.
  - S2.1 acceptance exercises the [whole-answer job contract](../streaming.md#ask-ai-jobs) with durable owner-only jobs and reconnect without resubmission.
  - S3.1 verifies dedicated panel and terminal proposals, one-click approval, one mutation per proposal and a real daemon refusal under the visitor's credential. The [authority checks](../ai-setup.md#acceptance) include replay, cross-user and stale approval mutants.
  - S3.2 is superseded by RD222 ([Q450](../QUESTIONS.md#Q450)): there are no proposals to draw from the list. The earlier plan: After AM3, [Ask AI uses the admin MCP](../admin-mcp.md#ask-ai-uses-it). AM1a's shared capability list is the sole source of proposal actions. Proposals draw only from capabilities `aiOffered` (Go `Capability.AIOffered`, TS `aiOffered`): a Web-Face-only one, such as reading the host's files, is never proposed, even though the Web Face executes proposals. Use the acceptance and mutants in the [Ask AI (T-73 S3.2) row](../admin-mcp.md#acceptance).
  - S4 qualifies the detected Linux CLI, binds each native delivery to the attached terminal, and runs Codex and OpenCode through the same [whole-answer job contract](../streaming.md#ask-ai-jobs) and [proposal confirmation](../ai-setup.md#authority-and-confirmation). The confined fixtures check native tool policy, session attribution and refusal of an unqualified build.
  - V1 requires the [network egress build part](../ai-setup.md#network-egress).
  - [Acceptance and mutants](../ai-setup.md#acceptance) cover the shared session, actual delivery, setup flow and authority boundary.
  - S5 macOS unconfined Ask AI, CLI only, is superseded by T-78: slice 5 removed the dedicated-profile start this acceptance targets. The [session plan](../ai-setup.md#s5-macos-session) is history.
    - Acceptance on this node: the Darwin cross-build of the runner and CLI succeeds, and the Linux checks are unchanged. With an injected temp directory, the bridge and tmux socket land in the person's private directory. A link there, a directory owned by another login, or one writable by group or others is refused.
    - Acceptance on the owner's Mac, with the person logged in at the desktop:
      - `agent-bus cli` starts one session that runs as the person with the dedicated profile, the updater off and the dedicated working directory.
      - A unique marker crosses the bridge and comes back in the answer.
      - A connection to the bridge from an existing other login, such as `nobody`, is refused.
      - A fixture hook in the person's `~/.claude/settings.json` does not run.
      - Before launch, the runner atomically records trust for the dedicated working directory in the dedicated profile. The session starts with no trust prompt. An unknown `.claude.json` shape is refused before launch and the refusal names the Claude version.
      - Without the dedicated login, or without tmux, the CLI names what is missing and starts no model.
      - Without that person's desktop login, their runner is inactive and Ask AI is unavailable.
    - Mutants: dropping directory admission fails the refusal check. Skipping the peer check fails the other-login check. Starting in the home runs the fixture hook. Skipping the trust record makes the trust prompt appear or the session fail to start.
  - ✅ S5 follow-up: a Mac short name with dots (`john.smith`) owns a user-account runner and gets Ask AI. A dot is legal in a bus name, so the login passes through unmapped; Linux keeps its rule (`be99147bd`).
