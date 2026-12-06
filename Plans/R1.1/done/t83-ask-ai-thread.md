# T-83 Ask AI chat thread

📌 **TL;DR:** All slices landed. [Completion evidence](../DONE.md#ask-ai) · [Current panel guide](../../../docs/user/ask-ai.md#the-panel).

## Slices

- ✅ T-83 Rebuild the Ask AI panel as a Q&A chat thread (owner, 2026-12-03). The runner stays the transport and keeps the durable questions (`#ab-dir`, 2026-12-03).
  - ✅ Slice 1: one thread with the question box under it, help as the first message, **(i)**, the `a` key, Start again only after a failure, Ctrl or Cmd+Enter. [Verified](../DONE.md#ask-ai)
  - ✅ Whole answers only, with the preview stream removed ([Q452](../QUESTIONS.md#Q452), RD220).
    - ✅ Slice A: the Web Face panel shows only the whole answer and drops the runner's preview. [Verified](../DONE.md#ask-ai)
    - ✅ Slice B: the runner and the launchers produce no preview and no progress; the retired state, field and packet are refused. [Verified](../DONE.md#ask-ai)
  - ✅ The runner's journal keeps recent jobs only (six); the 20-exchange history lives in the browser, per signed-in person (T-85). [Done](../DONE.md#ask-ai)
  - ✅ The proposal card, the runner's proposal store and the session's `propose` tool are removed, per [Q450](../QUESTIONS.md#Q450). [Verified](../DONE.md#ask-ai)
  - ✅ Answers render as markdown from elements and text nodes; face-relative links and `http` and `https` addresses are clickable, an outside one in a new tab with its host shown, and quotes render (T-84, RD230, [Q454](../QUESTIONS.md#Q454)).
